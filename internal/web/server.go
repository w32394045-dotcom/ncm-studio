// Package web serves the single-page UI and its JSON API.
package web

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ncm-studio/internal/ai"
	"ncm-studio/internal/backfill"
	"ncm-studio/internal/cover"
	"ncm-studio/internal/ippool"
	"ncm-studio/internal/job"
	"ncm-studio/internal/store"
)

//go:embed static
var staticFS embed.FS

// Server wires the store, the job pools and the HTTP surface together.
type Server struct {
	store *store.Store
	// The four pools are separate because starting one cancels whatever it is
	// running (see job.Pool.Start), and a user who starts a backfill has not
	// asked to stop their conversion, their .lrc export or their translation.
	// Each page drives its own and streams its own progress.
	pool    *job.Pool
	lyrics  *job.Pool
	lrc     *job.Pool
	ai      *job.Pool
	credit  *job.Pool
	version string

	// searcher is the candidate pools the lyrics batch resolved. The manual
	// search shares it so that asking about a song the batch already found
	// costs no request — which matters, because the search endpoint refuses a
	// client after a handful of them.
	searcher *backfill.Searcher
	// clients hands out the lyric client for a workspace.
	clients backfill.ClientFor
	// ipPool is the app-local proxy pool (embedded sing-box). Nil in tests
	// that do not set it, and nil until main wires it, which simply means no
	// IP rotation; every other path behaves as before.
	ipPool *ippool.Manager
	// writeSem bounds how many files are rewritten at once.
	writeSem chan struct{}

	// mu serialises the small mutable bits that are not the store's.
	mu sync.Mutex
	// sseCount guards against an unbounded number of idle SSE clients.
	sseCount int

	// covers is the library for the workspace in coversRoot. It is built on
	// first use and rebuilt when the workspace changes, so the setup screen can
	// point the workspace somewhere new and have it be true immediately rather
	// than after a restart.
	covers     *cover.Store
	coversRoot string

	// coverMu serialises rewriting an audio file. A rewrite copies the whole
	// track, so two of them racing on one file would interleave into garbage.
	coverMu sync.Mutex
}

// Pools are the job pools a server drives, one per page that runs a batch.
type Pools struct {
	// Convert decrypts .ncm files.
	Convert *job.Pool
	// Lyrics backfills lyrics for files already on disk.
	Lyrics *job.Pool
	// LRC moves lyrics between a file's tags and a .lrc beside it.
	LRC *job.Pool
	// AI translates a file's lyrics with a language model.
	AI *job.Pool
	// Credit fills in the identity tags a file is missing — id, title, artists,
	// album — without fetching lyrics.
	Credit *job.Pool
}

// New builds a server around an existing store and its pools. The version is
// shown in the UI's about panel.
func New(st *store.Store, pools Pools, searcher *backfill.Searcher, clients backfill.ClientFor, version string) *Server {
	return &Server{
		store:    st,
		pool:     pools.Convert,
		lyrics:   pools.Lyrics,
		lrc:      pools.LRC,
		ai:       pools.AI,
		credit:   pools.Credit,
		searcher: searcher,
		clients:  clients,
		version:  version,
		// Two at a time: one rewrite already saturates the storage on a phone,
		// and the second keeps a batch moving while the first is syncing.
		writeSem: make(chan struct{}, 2),
	}
}

// SetIPPool attaches the process-wide IP pool so the IP-pool page and the
// NetEase cover downloads can reach it. main calls it once, before serving.
func (s *Server) SetIPPool(p *ippool.Manager) { s.ipPool = p }

// coverStore returns the cover library for the configured workspace.
//
// The library belongs to the workspace because that is the directory the user
// chose to keep their data in, so a change there has to move the library, not
// merely be recorded for the next start.
func (s *Server) coverStore() (*cover.Store, error) {
	root := filepath.Join(s.store.Config().Workspace, "covers")

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.covers != nil && s.coversRoot == root {
		return s.covers, nil
	}
	st, err := cover.NewStore(root)
	if err != nil {
		return nil, err
	}
	s.covers, s.coversRoot = st, root
	return st, nil
}

// Handler returns the fully routed HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Static assets, served from the embedded copy so the binary is
	// self-contained.
	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	mux.Handle("GET /", noStore(http.FileServer(http.FS(static))))

	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("POST /api/config", s.handleConfig)
	mux.HandleFunc("GET /api/files", s.handleFiles)
	// One entry for conversions: the settings decide the mode, the server works
	// out which files a scope covers, and the page sends paths and, when asked,
	// an answer. The two older names below it are the same handler.
	mux.HandleFunc("POST /api/convert", s.handleConvert)
	mux.HandleFunc("POST /api/start", s.handleStart)
	// The settings page's "decrypt again into this folder" action: the same
	// endpoint with scope=elsewhere and no body to speak of.
	mux.HandleFunc("POST /api/redecrypt", s.handleRedecrypt)
	mux.HandleFunc("POST /api/cancel", s.handleCancel)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	// The one stream the page actually keeps open; the per-pool streams above
	// and below stay for anything that already asked for them.
	mux.HandleFunc("GET /api/stream", s.handleStream)

	// The lyrics page and the cover page both list audio files, and the lyrics
	// batch drives its own pool and its own stream.
	mux.HandleFunc("GET /api/audio", s.handleAudio)
	mux.HandleFunc("GET /api/lyrics/state", s.handleLyricsState)
	mux.HandleFunc("GET /api/lyrics/events", s.handleLyricsEvents)
	mux.HandleFunc("POST /api/lyrics/start", s.handleLyricsStart)
	mux.HandleFunc("POST /api/lyrics/cancel", s.handleLyricsCancel)
	mux.HandleFunc("POST /api/lyrics/match", s.handleLyricsMatch)
	mux.HandleFunc("POST /api/lyrics/apply", s.handleLyricsApply)
	// "asked, no lyrics": a row the matcher could not settle and the user knows
	// the catalogue has nothing for. Scanning then leaves the file alone.
	mux.HandleFunc("POST /api/lyrics/none", s.handleLyricsNone)
	mux.HandleFunc("POST /api/lyrics/none/clear", s.handleLyricsNoneClear)
	// Reading one file's lyrics back, for the viewer the .lrc, AI and info
	// pages all open.
	mux.HandleFunc("GET /api/lyrics/view", s.handleLyricsView)

	// The .lrc page: one pool, two directions, chosen per batch.
	mux.HandleFunc("GET /api/lrc/state", s.handleLRCState)
	mux.HandleFunc("GET /api/lrc/events", s.handleLRCEvents)
	mux.HandleFunc("POST /api/lrc/start", s.handleLRCStart)
	mux.HandleFunc("POST /api/lrc/cancel", s.handleLRCCancel)

	// The translation page and the keys it needs.
	mux.HandleFunc("GET /api/ai/state", s.handleAIState)
	mux.HandleFunc("GET /api/ai/events", s.handleAIEvents)
	mux.HandleFunc("POST /api/ai/start", s.handleAIStart)
	mux.HandleFunc("POST /api/ai/cancel", s.handleAICancel)
	mux.HandleFunc("GET /api/ai/providers", s.handleAIProviders)
	mux.HandleFunc("POST /api/ai/key", s.handleAIKey)
	mux.HandleFunc("POST /api/ai/models", s.handleAIModels)
	mux.HandleFunc("POST /api/ai/preview", s.handleAIPreview)

	// The "fill in the tags" page: the identity a file is missing, written
	// without fetching any lyrics.
	mux.HandleFunc("GET /api/credit/state", s.handleCreditState)
	mux.HandleFunc("GET /api/credit/events", s.handleCreditEvents)
	mux.HandleFunc("POST /api/credit/start", s.handleCreditStart)
	mux.HandleFunc("POST /api/credit/cancel", s.handleCreditCancel)

	// The page's own half of a batch it could not settle: search again, write
	// the candidate a person picked, and write a whole selection onto one
	// album. See internal/web/credit.go.
	mux.HandleFunc("POST /api/credit/search", s.handleCreditSearch)
	mux.HandleFunc("POST /api/credit/apply", s.handleCreditApply)
	mux.HandleFunc("POST /api/credit/album", s.handleCreditAlbum)

	// The optional NetEase login, from the settings page: a session cookie that
	// raises the search allowance. Never sent back to the page, only whether it
	// is set.
	mux.HandleFunc("GET /api/login/state", s.handleLoginState)
	mux.HandleFunc("POST /api/login/save", s.handleLoginSave)
	mux.HandleFunc("POST /api/login/clear", s.handleLoginClear)

	mux.HandleFunc("GET /api/browse", s.handleBrowse)
	mux.HandleFunc("POST /api/mkdir", s.handleMkdir)
	mux.HandleFunc("POST /api/rename", s.handleRename)
	mux.HandleFunc("POST /api/delete", s.handleDelete)
	mux.HandleFunc("GET /api/download", s.handleDownload)
	mux.HandleFunc("POST /api/upload", s.handleUpload)

	mux.HandleFunc("GET /api/cover", s.handleCoverManifest)
	mux.HandleFunc("GET /api/cover/image", s.handleCoverImage)
	mux.HandleFunc("POST /api/cover/apply", s.handleCoverApply)
	mux.HandleFunc("POST /api/cover/remove", s.handleCoverRemove)
	mux.HandleFunc("POST /api/cover/fetch", s.handleCoverFetch)
	// The search a file with no song id needs before there is anything to
	// fetch: the same matcher the lyrics page uses, answered with its ranking.
	mux.HandleFunc("POST /api/cover/search", s.handleCoverSearch)
	mux.HandleFunc("POST /api/cover/forget", s.handleCoverForget)
	// The cover page's backfill: one file, one request, driven by the page so
	// that stopping between two files needs no cancel of its own.
	mux.HandleFunc("POST /api/cover/fill", s.handleCoverFill)
	// One image into many files: the cover page's batch write. The editor's
	// own single-file apply is above; this is the same write repeated.
	mux.HandleFunc("POST /api/cover/batch", s.handleCoverBatch)

	// The manual tag editor: every field a file carries, readable and writable
	// as typed. It is the one place the program does not check a value against
	// the catalogue, because a person typed it.
	mux.HandleFunc("GET /api/tags", s.handleTagEntries)
	mux.HandleFunc("POST /api/tags", s.handleTagSet)
	// Album-level repair: group files by the album id they carry and put the
	// release's own artist credit into ALBUMARTIST on every track, so players
	// stop splitting one album into several cards.
	mux.HandleFunc("GET /api/albums", s.handleAlbums)
	mux.HandleFunc("POST /api/albums/unify", s.handleAlbumUnify)
	// Cover-based alignment: user-selected album ids that share a name are
	// merged onto the majority id once their recorded original covers agree —
	// or after the page has confirmed that the user wants to force it.
	mux.HandleFunc("POST /api/albums/cover-align", s.handleAlbumCoverAlign)
	// App-local IP pool: embedded sing-box routes all NetEase traffic through
	// subscription nodes and rotates on the search rate limit. No system proxy.
	mux.HandleFunc("GET /api/ip/state", s.handleIPState)
	mux.HandleFunc("POST /api/ip/import", s.handleIPImport)
	mux.HandleFunc("POST /api/ip/test", s.handleIPTest)
	mux.HandleFunc("POST /api/ip/refetch", s.handleIPRefetch)
	mux.HandleFunc("POST /api/ip/settings", s.handleIPSettings)
	mux.HandleFunc("POST /api/ip/clear", s.handleIPClear)

	return logRequests(sameOrigin(mux))
}

// sameOrigin refuses a state-changing request that a browser made from a page
// this program does not serve.
//
// Every endpoint here answers the page in static/, and that page is same-origin
// with all of them, so a request carrying another site's Origin is not the UI.
// It matters because the endpoints behind this guard delete files, rewrite the
// settings and replace API keys — and because this guard is not the browser's
// CORS check: a POST whose body is JSON but whose Content-Type says text/plain
// is a "simple" request, sent without a preflight, and it reaches the handler,
// which parses the body without ever looking at that header. The label below is
// what is left to tell the two apart.
//
// A request carrying neither header is not a page load at all — curl, a script,
// a WebView fetch from the user's own code — and is left alone. The program may
// be bound to 0.0.0.0, but the person at the keyboard is not the threat here.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		// "none" is a navigation the user typed, which is still not another page.
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			writeError(w, http.StatusForbidden, "cross-site request refused")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !sameHost(origin, r.Host) {
			writeError(w, http.StatusForbidden, "cross-site request refused")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameHost reports whether an Origin header names the host the request was sent
// to. The scheme is deliberately not compared: the same page opened over the
// LAN address is the same page, and comparing schemes would refuse exactly the
// case a phone on the same network uses.
func sameHost(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return u.Host != "" && strings.EqualFold(u.Host, host)
}

// logRequests logs only failures; a local tool does not need a line per asset.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if rec.status >= 400 {
			log.Printf("%s %s -> %d", r.Method, r.URL.Path, rec.status)
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Flush forwards to the underlying writer so the event stream can push each
// event out as it happens.
//
// This has to be spelled out: embedding the http.ResponseWriter interface does
// not promote Flush, because the interface does not declare it. Without this,
// the Flusher assertion in handleEvents fails and every SSE client is refused.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write response: %v", err)
	}
}

func writeError(w http.ResponseWriter, code int, format string, args ...any) {
	writeJSON(w, code, map[string]string{"error": fmt.Sprintf(format, args...)})
}

// decodeJSON reads a small JSON request body.
func decodeJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}

// BuildCommit is the source revision this build came from, stamped at link time
// and shown beside the version. It is a package variable rather than a
// parameter so that a test does not have to name a commit it does not have.
var BuildCommit string

// stateResponse is everything the UI needs to render itself on load.
type stateResponse struct {
	Config  store.Config `json:"config"`
	Running bool         `json:"running"`
	Items   []*job.Item  `json:"items"`
	Workers int          `json:"workers"`
	Home    string       `json:"home"`
	Version string       `json:"version"`
	// Commit is the revision the binary was built from, or "" for a build made
	// by hand.
	Commit string `json:"commit,omitempty"`
	// ConfigDir is where the settings file lives, which is worth showing but is
	// not the workspace: that is the user's, and holds the covers and caches.
	ConfigDir string `json:"configDir"`
	// DefaultWorkspace lets the setup screen pre-fill the directory this
	// install would pick on its own.
	DefaultWorkspace string `json:"defaultWorkspace"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	home, _ := os.UserHomeDir()
	writeJSON(w, http.StatusOK, stateResponse{
		Config:           s.store.Config(),
		Running:          s.pool.Running(),
		Items:            s.pool.Snapshot(),
		Workers:          s.pool.Workers(),
		Home:             home,
		Version:          s.version,
		Commit:           BuildCommit,
		ConfigDir:        s.store.Dir(),
		DefaultWorkspace: store.DefaultWorkspace(home),
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	// The body is read whole rather than decoded into a struct of pointers: the
	// store has to see which keys arrived, not only their values, because a key
	// that is absent means "leave this setting alone" and one that is present
	// with an empty value sometimes means "clear it".
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read settings: %v", err)
		return
	}

	// The AI panel's fields stay here: choosing a provider rewrites the model
	// beside it and remembers the pair, which is a decision about the shape of
	// the settings rather than a value being written into one of them. Workers
	// is read here only to clamp it; Language and the directories are the
	// store's to write.
	var patch struct {
		Workspace   *string         `json:"workspace"`
		Workers     *int            `json:"workers"`
		LCROutput   *string         `json:"lrcOutput"`
		LRCConflict *store.Conflict `json:"lrcConflict"`
		AITarget    *string         `json:"aiTarget"`
		AIProvider  *string         `json:"aiProvider"`
		AIModel     *string         `json:"aiModel"`
		AIThinking  *string         `json:"aiThinking"`
	}
	if err := decodeJSONBytes(body, &patch); err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}

	// A workspace is where the cover library and caches live, so it has to be
	// usable before it is adopted; failing later would strand the user with a
	// settings file pointing somewhere unwritable.
	if patch.Workspace != nil && *patch.Workspace != "" {
		if err := os.MkdirAll(*patch.Workspace, 0o755); err != nil {
			writeError(w, http.StatusBadRequest, "cannot use that workspace: %v", err)
			return
		}
	}

	// Everything with a plain value on it goes through the store, which is what
	// decides which keys were sent and which of them this build understands.
	if err := s.store.Patch(body); err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}

	err = s.store.Update(func(c *store.Config) {
		if patch.Workers != nil {
			// Clamped here rather than only in the pool, so the number written
			// to the settings file is the one that will actually run. Storing
			// an out-of-range value would leave the UI showing a setting it
			// cannot represent.
			c.Workers = job.ClampWorkers(*patch.Workers)
		}
		if patch.LCROutput != nil {
			// Cleared on purpose: an empty value means "beside the audio", and
			// refusing it would leave a user unable to undo the choice.
			c.LCROutput = strings.TrimSpace(*patch.LCROutput)
		}
		if patch.LRCConflict != nil && patch.LRCConflict.Valid() {
			c.LRCConflict = *patch.LRCConflict
		}
		if patch.AITarget != nil {
			c.AITarget = strings.TrimSpace(*patch.AITarget)
		}
		if patch.AIProvider != nil {
			if _, ok := ai.ProviderByID(*patch.AIProvider); ok {
				c.AIProvider = *patch.AIProvider
				// The model follows the provider: what the panel shows after a
				// switch is what the next batch would call, and the two cannot
				// be allowed to disagree. A provider never used before has no
				// remembered model, and empty means its documented default.
				c.AIModel = c.AIModels[strings.ToLower(strings.TrimSpace(c.AIProvider))]
			}
		}
		if patch.AIModel != nil {
			c.AIModel = strings.TrimSpace(*patch.AIModel)
			// Remembered against the provider it was chosen for, so switching
			// away and back does not lose it.
			provider := strings.ToLower(strings.TrimSpace(c.AIProvider))
			if provider == "" {
				provider = "deepseek"
			}
			if c.AIModels == nil {
				c.AIModels = map[string]string{}
			}
			if c.AIModel == "" {
				delete(c.AIModels, provider)
			} else {
				c.AIModels[provider] = c.AIModel
			}
		}
		if patch.AIThinking != nil && ai.ValidThinking(*patch.AIThinking) {
			c.AIThinking = *patch.AIThinking
		}
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "save settings: %v", err)
		return
	}
	if patch.Workers != nil {
		s.pool.SetWorkers(job.ClampWorkers(*patch.Workers))
	}
	writeJSON(w, http.StatusOK, s.store.Config())
}

// decodeJSONBytes reads a small JSON request body that has already been read
// into memory, so that one body can answer several questions about itself.
func decodeJSONBytes(body []byte, v any) error {
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}

// fileEntry is one .ncm file found during a scan.
type fileEntry struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	State  string `json:"state"` // "new" or "done"
	Output string `json:"output,omitempty"`
	// Elsewhere says this source was decrypted, but into a different output
	// folder than the one set now: the row is done, it just is not here. The
	// page turns that into the offer to decrypt it again in this folder, which
	// is a decision the user makes rather than one a scan makes for them.
	Elsewhere bool `json:"elsewhere,omitempty"`
	// Skipped is why this file is here but will not be converted: today only
	// "too small", which the settings decide. The row is listed rather than
	// dropped so that a file the user is looking for cannot simply disappear —
	// the reason is on it, and the way to get it back is one setting away.
	Skipped string `json:"skipped,omitempty"`
}

func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	if dir == "" {
		dir = s.store.Config().Dir
	}
	entries, err := scanNCM(dir, r.URL.Query().Get("recursive") == "1")
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	minFilter := s.store.ScanFilter()
	// "Done" is a fact about the source, not about this folder: the record names
	// where that run wrote. Where it differs from the output folder set now, the
	// row says so (Elsewhere) and the page offers to decrypt it again here —
	// that re-run is a decision, not something a scan should assume.
	outDir := s.store.Config().Output

	out := make([]fileEntry, 0, len(entries))
	for _, e := range entries {
		fi, err := os.Stat(e)
		if err != nil {
			continue
		}
		fe := fileEntry{Path: e, Name: filepath.Base(e), Size: fi.Size(), State: "new"}
		if ok, reason := minFilter(e, fi.Size()); !ok {
			fe.Skipped = reason
		}
		// The record is found by the path this scan already has. It used to be
		// found by hashing the whole .ncm first, which made listing a folder of
		// sixteen 176 MB tracks read 2.8 GB and hold one of the browser's six
		// connections for minutes — the other five are the page's streams; see
		// handleStream.
		if rec, ok := s.store.LookupSource(e); ok && store.Done(rec) {
			fe.Output = rec.OutputPath
			fe.State = "done"
			fe.Elsewhere = !store.SameDir(filepath.Dir(rec.OutputPath), outDir)
		}
		out = append(out, fe)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, out)
}

// scanNCM lists .ncm files under dir. Unreadable subdirectories are skipped
// rather than failing the whole scan, which is what browsing a phone's storage
// with its permission-restricted corners requires.
func scanNCM(dir string, recursive bool) ([]string, error) {
	fi, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}

	var out []string
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if e.IsDir() {
			if recursive {
				if sub, err := scanNCM(full, true); err == nil {
					out = append(out, sub...)
				}
			}
			continue
		}
		if strings.EqualFold(filepath.Ext(e.Name()), ".ncm") {
			out = append(out, full)
		}
	}
	return out, nil
}

// scopeElsewhere is what the settings page's one-off action asks for: not the
// files the page ticked, but every source whose recorded output is not in the
// output folder set now.
const scopeElsewhere = "elsewhere"

// convertRequest is the whole of what a page may say about a batch.
//
// It used to be more: the page read its own radio button, looked up which rows
// the file list had marked "done", and sent the mode, the force flag and the
// answer to the question all at once — while the server also read the settings
// and decided again. Two answers to one question is how "覆盖" once ran as
// "跳过". Now the settings are the only answer, and the page sends the paths it
// ticked and, when the server asks a question, the reply.
type convertRequest struct {
	// Paths are the files the page ticked. Empty when Scope or All picks them.
	Paths []string `json:"paths"`
	// All converts everything the scan would list under Dir (config.Dir when
	// empty), with the size filter applied.
	All bool   `json:"all"`
	Dir string `json:"dir"`
	// Scope is "elsewhere" for the settings page's one-off action: every source
	// whose record says its output went to some other folder.
	Scope string `json:"scope"`
	// Modes overrides the lyrics landing for individual files, as the integer
	// the settings use; see applyModes. It is a per-file choice the page made on
	// the user's behalf, not a judgement about this batch.
	Modes map[string]int `json:"modes"`
	// Force decrypts whatever is in the batch even if the destination file is
	// already there. Nothing in the page sends it any more; it stays for scripts
	// that want a deliberate rewrite.
	Force bool `json:"force"`
	// Answer is the user's reply to the ExistingAsk question: 0 skip, 1
	// overwrite, 2 keep. Absent means "the setting decides", which is also what
	// a cancelled question leaves behind. Existing is what this field was called
	// before the endpoint was unified; both are read so an old page keeps
	// working.
	Answer   *int `json:"answer"`
	Existing *int `json:"existing"`
}

// handleConvert is the one place a conversion batch is asked for: settings in,
// progress on /api/stream, nothing else.
func (s *Server) handleConvert(w http.ResponseWriter, r *http.Request) {
	var req convertRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return
	}
	s.startConvert(w, req)
}

// handleStart is the name the conversion page's button used before
// /api/convert existed. It is the same handler, kept so that a page served
// before the upgrade and any script written against it keep working.
func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	s.handleConvert(w, r)
}

// handleRedecrypt is the settings page's one-off action. The body is ignored: it
// means "every source whose output is not in this folder", which is a scope the
// server works out on its own.
func (s *Server) handleRedecrypt(w http.ResponseWriter, r *http.Request) {
	s.startConvert(w, convertRequest{Scope: scopeElsewhere})
}

// startConvert runs one batch. It decides the mode, asks the question when the
// setting says to, and queues the items.
func (s *Server) startConvert(w http.ResponseWriter, req convertRequest) {
	cfg := s.store.Config()
	outDir := cfg.Output

	paths, err := s.convertSources(cfg, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	if len(paths) == 0 {
		if req.Scope == scopeElsewhere {
			// Nothing to move is an answer, not an error: the settings page
			// shows what came back.
			writeJSON(w, http.StatusOK, map[string]int{"queued": 0})
			return
		}
		writeError(w, http.StatusBadRequest, "no files selected")
		return
	}

	// The setting is the answer. "ask" is not an answer but a question, and this
	// is where the server asks it: the batch does not start until the page comes
	// back with the reply.
	answer := req.Answer
	if answer == nil {
		answer = req.Existing
	}
	var answered *store.ExistingMode
	if answer != nil {
		// A number this build does not know is dropped rather than obeyed, and
		// "ask" itself is not an answer.
		if m := store.ExistingMode(*answer); m.Valid() && m != store.ExistingAsk {
			answered = &m
		}
	}
	mode := store.ExistingMode(cfg.Existing)
	if answered != nil {
		mode = *answered
	}
	if mode == store.ExistingAsk {
		if n := s.alreadyDecrypted(paths, outDir); n > 0 && answered == nil {
			writeJSON(w, http.StatusOK, map[string]any{"needsAnswer": true, "files": n})
			return
		}
		mode = store.ExistingSkip
	}
	modeInt := int(mode)

	items := make([]*job.Item, 0, len(paths))
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		items = append(items, &job.Item{
			ID: abs, Path: abs, Name: filepath.Base(abs), Force: req.Force, ExistingMode: &modeInt,
		})
	}
	applyModes(items, req.Modes)
	if len(items) == 0 {
		writeError(w, http.StatusBadRequest, "no usable paths")
		return
	}

	s.pool.Start(items)
	log.Printf("started a batch of %d file(s)", len(items))
	writeJSON(w, http.StatusOK, map[string]int{"queued": len(items)})
}

// convertSources works out which sources a request is about: the paths it named,
// everything a scan would list, or the sources a record places in another folder.
func (s *Server) convertSources(cfg store.Config, req convertRequest) ([]string, error) {
	switch {
	case req.Scope == scopeElsewhere:
		return s.sourcesRecordedElsewhere(cfg), nil
	case !req.All:
		return req.Paths, nil
	}
	dir := req.Dir
	if dir == "" {
		dir = cfg.Dir
	}
	found, err := scanNCM(dir, true)
	if err != nil {
		return nil, err
	}
	// The size filter applies here too, and not only to the listing: a file the
	// scan deliberately left out must not be converted by "everything" either.
	minFilter := s.store.ScanFilter()
	out := make([]string, 0, len(found))
	for _, p := range found {
		if fi, err := os.Stat(p); err == nil {
			if ok, _ := minFilter(p, fi.Size()); !ok {
				continue
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// sourcesRecordedElsewhere is every .ncm under the scan folder that a past run
// decrypted into some other folder. The record names where it went; whether that
// file can be reached now does not matter — the output folder set now is what the
// user is asking about, and the batch decides by the destination file like any
// other.
func (s *Server) sourcesRecordedElsewhere(cfg store.Config) []string {
	found, err := scanNCM(cfg.Dir, true)
	if err != nil {
		return nil
	}
	minFilter := s.store.ScanFilter()
	out := make([]string, 0, len(found))
	for _, p := range found {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if ok, _ := minFilter(p, fi.Size()); !ok {
			continue
		}
		rec, ok := s.store.LookupSource(p)
		if !ok || !store.Done(rec) {
			continue
		}
		if store.SameDir(filepath.Dir(rec.OutputPath), cfg.Output) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// alreadyDecrypted counts the sources in a batch whose destination file is
// already in the output folder. It answers the "ask every time" question from
// the records, which is the same source the file list's "done" rows come from,
// so the number in the dialog matches the rows on screen.
func (s *Server) alreadyDecrypted(paths []string, outDir string) int {
	n := 0
	for _, p := range paths {
		rec, ok := s.store.LookupSource(p)
		if !ok || !store.Done(rec) {
			continue
		}
		if store.SameDir(filepath.Dir(rec.OutputPath), outDir) {
			n++
		}
	}
	return n
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	s.pool.Cancel()
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": true})
}

// handleEvents streams conversion updates as server-sent events.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	s.streamPool(w, r, s.pool)
}

// handleLyricsEvents streams backfill updates on their own stream.
//
// It is a second stream rather than a second kind of event on the first one
// because the two pages are open at different times and neither should have to
// filter the other's traffic — and because a page that has just opened the
// lyrics tab has no use for a running conversion's progress. The page itself no
// longer uses this one; see handleStream.
func (s *Server) handleLyricsEvents(w http.ResponseWriter, r *http.Request) {
	s.streamPool(w, r, s.lyrics)
}

// moduleEvent is one pool's event, tagged with the page it belongs to. The page
// keeps a single stream and hands each event to the view that owns it.
type moduleEvent struct {
	Module string    `json:"m"`
	Event  job.Event `json:"evt"`
}

// handleStream is the one event stream the page keeps open.
//
// Each page used to open its own: conversions, lyrics, .lrc and translation
// subscribed on four separate URLs and the page held all four for its whole
// life. A browser opens at most six connections to one origin over HTTP/1.1, so
// four streams plus the occasional ordinary request left no room for the next
// one — pressing 开始解密 handed the request to a browser that queued it behind
// the streams and never sent it, which looks exactly like a dead button, and a
// reload hung the same way. One stream carrying every pool's events, tagged
// with the module it came from, keeps the page to a single connection.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}

	s.mu.Lock()
	if s.sseCount >= 16 {
		s.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "too many open event streams")
		return
	}
	s.sseCount++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.sseCount--
		s.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// Every pool feeds one channel, so the writer below has a single select and
	// the page sees the four kinds of event in the order they happened.
	out := make(chan moduleEvent, 64)
	for _, m := range []struct {
		name string
		pool *job.Pool
	}{
		{"job", s.pool},
		{"lyrics", s.lyrics},
		{"lrc", s.lrc},
		{"ai", s.ai},
		{"credit", s.credit},
	} {
		if m.pool == nil {
			continue
		}
		src, unsubscribe := m.pool.Subscribe()
		defer unsubscribe()
		go func(name string, events <-chan job.Event) {
			for {
				select {
				case <-r.Context().Done():
					return
				case evt, ok := <-events:
					if !ok {
						return
					}
					select {
					case out <- moduleEvent{Module: name, Event: evt}:
					case <-r.Context().Done():
						return
					}
				}
			}
		}(m.name, src)
	}

	// A periodic comment keeps intermediaries from closing an idle stream.
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	enc := json.NewEncoder(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case evt := <-out:
			fmt.Fprint(w, "data: ")
			if err := enc.Encode(evt); err != nil {
				return
			}
			fmt.Fprint(w, "\n")
			flusher.Flush()
		}
	}
}

// streamPool forwards one pool's events over SSE until the client goes away.
func (s *Server) streamPool(w http.ResponseWriter, r *http.Request, pool *job.Pool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}

	s.mu.Lock()
	if s.sseCount >= 16 {
		s.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "too many open event streams")
		return
	}
	s.sseCount++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.sseCount--
		s.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	events, unsubscribe := pool.Subscribe()
	defer unsubscribe()

	// A periodic comment keeps intermediaries from closing an idle stream.
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	enc := json.NewEncoder(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case evt, ok := <-events:
			if !ok {
				return
			}
			fmt.Fprint(w, "data: ")
			if err := enc.Encode(evt); err != nil {
				return
			}
			fmt.Fprint(w, "\n")
			flusher.Flush()
		}
	}
}

// dirEntry is one row in the file browser.
type dirEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
}

func (s *Server) handleBrowse(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if path == "" {
		path = s.store.Config().Dir
	}
	path = filepath.Clean(path)

	entries, err := os.ReadDir(path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}

	out := make([]dirEntry, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, dirEntry{
			Name:    e.Name(),
			Path:    filepath.Join(path, e.Name()),
			IsDir:   e.IsDir(),
			Size:    info.Size(),
			ModTime: info.ModTime().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})

	parent := filepath.Dir(path)
	if parent == path {
		parent = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    path,
		"parent":  parent,
		"entries": out,
		"roots":   browseRoots(),
	})
}

// rootCandidate is one shortcut in the folder browser, before it has been
// proved to exist.
type rootCandidate struct{ name, path string }

// browseRoots lists the places worth offering as shortcuts. Missing ones are
// simply omitted, so the same list works on a phone and a desktop.
func browseRoots() []map[string]string {
	candidates := make([]rootCandidate, 0, 8)
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, rootCandidate{"home", home})
	}
	candidates = append(candidates, platformRoots()...)
	out := make([]map[string]string, 0, len(candidates))
	seen := map[string]bool{}
	for _, c := range candidates {
		if c.path == "" || seen[c.path] {
			continue
		}
		if fi, err := os.Stat(c.path); err != nil || !fi.IsDir() {
			continue
		}
		seen[c.path] = true
		out = append(out, map[string]string{"name": c.name, "path": c.path})
	}
	return out
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct{ Path string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return
	}
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	if err := os.MkdirAll(req.Path, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": req.Path})
}

func (s *Server) handleRename(w http.ResponseWriter, r *http.Request) {
	var req struct{ From, To string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return
	}
	if req.From == "" || req.To == "" {
		writeError(w, http.StatusBadRequest, "from and to are required")
		return
	}
	// Refuse to clobber: a rename onto an existing file is far more likely to
	// be a mistake than an intent.
	if _, err := os.Stat(req.To); err == nil {
		writeError(w, http.StatusConflict, "%s already exists", filepath.Base(req.To))
		return
	}
	if err := os.Rename(req.From, req.To); err != nil {
		writeError(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": req.To})
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return
	}
	if len(req.Paths) == 0 {
		writeError(w, http.StatusBadRequest, "no paths given")
		return
	}

	var failed []string
	for _, p := range req.Paths {
		if err := os.RemoveAll(p); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", filepath.Base(p), err))
		}
	}
	if len(failed) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"deleted": len(req.Paths) - len(failed), "errors": failed})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": len(req.Paths)})
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "no such file")
			return
		}
		writeError(w, http.StatusInternalServerError, "%v", err)
		return
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		writeError(w, http.StatusBadRequest, "not a file")
		return
	}
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+urlEscape(filepath.Base(path)))
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

// handleUpload accepts dragged-in .ncm files and stores them in the configured
// source directory.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	// Long uploads of large files need a generous ceiling; the limit here is
	// per-request memory, not total size, because the body streams to disk.
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "parse upload: %v", err)
		return
	}
	defer r.MultipartForm.RemoveAll()

	dir := s.store.Config().Dir
	if dir == "" {
		writeError(w, http.StatusBadRequest, "no destination directory configured")
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "%v", err)
		return
	}

	var saved []string
	for _, headers := range r.MultipartForm.File {
		for _, h := range headers {
			name := filepath.Base(h.Filename)
			if !strings.EqualFold(filepath.Ext(name), ".ncm") {
				continue
			}
			dst, err := uniquePath(filepath.Join(dir, name))
			if err != nil {
				writeError(w, http.StatusInternalServerError, "%v", err)
				return
			}
			if err := saveUploadedFile(h, dst); err != nil {
				writeError(w, http.StatusInternalServerError, "save %s: %v", name, err)
				return
			}
			saved = append(saved, dst)
		}
	}
	if len(saved) == 0 {
		writeError(w, http.StatusBadRequest, "no .ncm files in the upload")
		return
	}
	log.Printf("uploaded %d file(s) to %s", len(saved), dir)
	writeJSON(w, http.StatusOK, map[string]any{"saved": saved})
}

func uniquePath(path string) (string, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return path, nil
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for i := 1; ; i++ {
		candidate := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
}

// noStore marks the embedded UI as uncacheable.
//
// The page and the binary are one artifact: an upgraded program with a browser
// still holding yesterday's index.html would run last version's JavaScript
// against this version's API, and the symptom is a panel that draws nothing —
// which reads as a broken feature rather than a stale tab. The page is a few
// hundred kilobytes over loopback, so re-reading it costs nothing worth
// caching for.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
