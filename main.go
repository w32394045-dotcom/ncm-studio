// Command ncm-studio decrypts NetEase Cloud Music .ncm files into tagged
// MP3/FLAC, fetching and embedding lyrics along the way.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ncm-studio/internal/backfill"
	"ncm-studio/internal/ippool"
	"ncm-studio/internal/job"
	"ncm-studio/internal/lyric"
	"ncm-studio/internal/pipeline"
	"ncm-studio/internal/store"
	"ncm-studio/internal/web"
)

func main() {
	var (
		host      = flag.String("host", "127.0.0.1", "address to bind; use 0.0.0.0 to serve the local network")
		port      = flag.Int("port", 8080, "port to listen on; if it is taken the next nine ports are tried")
		noBrowser = flag.Bool("no-browser", false, "do not open the UI in a browser on startup")
		dir       = flag.String("dir", "", "directory to scan for .ncm files (default: home)")
		output    = flag.String("output", "", "directory for decrypted files (default: <dir>/ncm-output)")
		workers   = flag.Int("workers", 3, "number of files to process at once")
		lyrics    = flag.String("lyrics", "both", "lyrics handling: off, embed, both (embed + .lrc), or file (.lrc only)")
		workspace = flag.String("workspace", "", "directory for the cover library and caches (default: beside the program)")
		configDir = flag.String("config", "", "directory for the settings file")
		version   = flag.Bool("version", false, "print the version and exit")
	)
	flag.Parse()

	if *version {
		if buildCommit != "" {
			fmt.Printf("ncm-studio %s (%s)\n", buildVersion, buildCommit)
			return
		}
		fmt.Println("ncm-studio", buildVersion)
		return
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	if *dir == "" {
		*dir = home
	}
	if *output == "" {
		*output = filepath.Join(*dir, "ncm-output")
	}
	if *configDir == "" {
		*configDir = defaultConfigDir(home)
	}

	// Everything the program is about to touch, gathered up front because a
	// failure before the UI exists has to name all of it: on Windows the console
	// window goes away with the process and takes the message with it.
	dirs := startupDirs{
		Scan:      *dir,
		Output:    *output,
		Workspace: *workspace,
		Settings:  *configDir,
	}
	if dirs.Workspace == "" {
		dirs.Workspace = store.DefaultWorkspace(home)
	}

	mode, err := parseLyricsMode(*lyrics)
	if err != nil {
		startupFatal(dirs, "lyrics: %v", err)
	}

	// The settings directory is the one piece of state a freshly unzipped copy
	// may not be able to create: a managed profile, a read-only folder, a home
	// directory that policy hides. Refusing to start over that is not worth it,
	// so openStore moves somewhere writable and says where.
	st, settingsDir, err := openStore(*configDir, store.DefaultConfig(home), flagPassed("config"))
	if err != nil {
		startupFatal(dirs, "%v", err)
	}
	dirs.Settings = settingsDir
	// Flags win over saved settings on every start, so the config file cannot
	// silently pin a directory the user has since changed on the command line.
	if err := st.Update(func(c *store.Config) {
		if flagPassed("dir") {
			c.Dir = *dir
		} else if c.Dir == "" {
			c.Dir = *dir
		}
		if flagPassed("output") {
			c.Output = *output
		} else if c.Output == "" {
			c.Output = *output
		}
		// The flag is clamped like the web API's copy of the setting, so the
		// file on disk never claims a concurrency the pool will not run.
		if flagPassed("workers") {
			c.Workers = job.ClampWorkers(*workers)
		} else if c.Workers <= 0 {
			c.Workers = job.ClampWorkers(*workers)
		}
		if flagPassed("lyrics") {
			c.Lyrics = mode
		}
		if flagPassed("workspace") {
			c.Workspace = *workspace
			c.Initialized = true
		} else if c.Workspace == "" {
			c.Workspace = store.DefaultWorkspace(home)
		}
	}); err != nil {
		// Not fatal: Update has already merged the change in memory, and the
		// settings page still works. An unwritable directory is worth a line in
		// the log, not the exit the user reported as a crash.
		log.Printf("save settings: %v", err)
	}
	cfg := st.Config()
	dirs.Scan, dirs.Output, dirs.Workspace = cfg.Dir, cfg.Output, cfg.Workspace

	// The IP pool is the app's own way around NetEase's per-IP search refusal:
	// an embedded sing-box dials every NetEase request through one of the
	// subscription's nodes, and the account login is not sent through it. It
	// is a no-op until the user imports a subscription on its own page.
	ipPool := ippool.New(filepath.Join(cfg.Workspace, "ippool.json"))
	defer ipPool.Close()
	if err := ipPool.Start(); err != nil {
		log.Printf("ip pool: %v", err)
	}
	caches := &lyricCaches{store: st, pool: ipPool}
	pool := job.New(cfg.Workers, makeProcessor(st, caches))

	// The lyrics backfill gets its own pool: starting a batch cancels whatever
	// that pool is already running, and a user who queues a backfill has not
	// asked to stop the conversion they started a moment ago. It also gets its
	// own concurrency, because a backfill of already-decoded files is mostly
	// waiting on the network while a conversion is mostly waiting on the disk.
	//
	// The searcher is shared with the web layer so that a manual search for a
	// song the batch has already looked up costs no request against an endpoint
	// that refuses a client after a handful of them.
	searcher := backfill.NewSearcher()
	lyricPool := job.New(cfg.Workers, backfill.Processor(backfill.Options{
		Store:    st,
		Clients:  caches.forWorkspace,
		Searcher: searcher,
		Log:      log.Printf,
	}))

	// The .lrc page and the translation page get pools of their own, for the
	// same reason once more: neither is a reason to stop the other.
	//
	// Both run at a lower concurrency than the conversion. The .lrc import
	// rewrites whole files, and a translation sends one request per song to a
	// paid endpoint — a phone firing sixteen of those at once is how a key gets
	// rate limited and a folder ends up half translated.
	slowWorkers := job.ClampWorkers((cfg.Workers + 1) / 2)
	lrcPool := job.New(slowWorkers, backfill.LRCProcessor(backfill.LRCOptions{Store: st}))
	aiPool := job.New(slowWorkers, backfill.AIProcessor(backfill.AIOptions{Store: st}))

	// The "fill in the tags" page gets a pool of its own too: it rewrites whole
	// files for an id or an album, which is neither a conversion nor a lyrics
	// fetch, and starting it must not stop either of those. It shares the
	// searcher so that a file already looked up costs no second request.
	creditPool := job.New(slowWorkers, backfill.Processor(backfill.Options{
		Store:      st,
		Clients:    caches.forWorkspace,
		Searcher:   searcher,
		Log:        log.Printf,
		CreditOnly: true,
	}))

	// Records are held for a couple of seconds rather than rewriting the file
	// once per track, so the end of a batch is when the last of them has to go
	// out. Shutdown below covers the rest.
	pool.OnIdle(func() {
		if err := st.Flush(); err != nil {
			log.Printf("save records: %v", err)
		}
	})

	srv := web.New(st, web.Pools{
		Convert: pool,
		Lyrics:  lyricPool,
		LRC:     lrcPool,
		AI:      aiPool,
		Credit:  creditPool,
	}, searcher, caches.forWorkspace, buildVersion)
	srv.SetIPPool(ipPool)
	// The revision is shown in the about panel beside the version; both are
	// stamped at link time by the release build.
	web.BuildCommit = buildCommit
	// The port is not a choice the user made so much as where the UI happens to
	// be reachable. If something else owns it, walking forward is the difference
	// between the program starting and the user double-clicking an exe that
	// closes before it shows anything.
	// With no -port given, the UI lands somewhere in one documented range rather
	// than on 8080: two copies of the program, or anything else that owns 8080,
	// turned the old default into a walk forward through ports the user then had
	// to remember. With -port given, the flag is obeyed to the letter.
	var ln net.Listener
	var actualPort int
	var listenErr error
	if flagPassed("port") {
		ln, actualPort, listenErr = pickListener(*host, *port)
	} else {
		ln, actualPort, listenErr = pickRandomListener(*host, portRangeLo, portRangeHi)
	}
	if listenErr != nil {
		startupFatal(dirs, "server: %v", listenErr)
	}
	httpSrv := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", *host, actualPort),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		// No write timeout: the event stream and large downloads are both
		// long-lived by design.
	}

	log.Printf("ncm-studio %s", buildVersion)
	log.Printf("  scanning : %s", cfg.Dir)
	log.Printf("  output   : %s", cfg.Output)
	log.Printf("  workspace: %s", cfg.Workspace)
	log.Printf("  settings : %s", settingsDir)
	log.Printf("  lyrics   : %s", lyricsModeName(cfg.Lyrics))
	if *host != "127.0.0.1" && *host != "localhost" {
		log.Printf("  note: bound to %s — anyone on this network can reach the UI", *host)
	}
	if flagPassed("port") && actualPort != *port && *port != 0 {
		log.Printf("  note: port %d is in use; using %d instead", *port, actualPort)
	}
	log.Printf("open http://%s", displayAddr(*host, actualPort))

	// Opening the browser is for the person who double-clicked the program. A
	// process started by a service manager or writing to a pipe has nobody to
	// show a page to, and an unexpected tab is a side effect nobody asked for.
	if browserWanted(*noBrowser, interactiveConsole()) {
		if err := openBrowser(browserURL(*host, actualPort)); err != nil {
			log.Printf("open browser: %v", err)
		}
	}

	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-errCh:
		startupFatal(dirs, "server: %v", err)
	case <-stop:
		log.Println("shutting down")
	}

	pool.Cancel()
	lyricPool.Cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	// Whatever the write budget was still holding: a stopped batch never fires
	// the idle hook, and a settings change made seconds before Ctrl-C would
	// otherwise be the one thing lost.
	if err := st.Flush(); err != nil {
		log.Printf("save settings: %v", err)
	}
}

// buildVersion is stamped at build time with -ldflags "-X main.buildVersion=...".
var buildVersion = "dev"

// buildCommit is stamped the same way, and shown beside the version in the
// about panel: a release name says which build this is, and the commit says
// exactly which source it came from.
var buildCommit = ""

func defaultConfigDir(home string) string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "ncm-studio")
	}
	return filepath.Join(home, ".config", "ncm-studio")
}

// flagPassed reports whether a flag was given on the command line, which is
// how the tool tells "left at the default" from "deliberately set".
func flagPassed(name string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func parseLyricsMode(s string) (store.LyricsMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off", "none", "no":
		return store.LyricsOff, nil
	case "embed", "tag", "tags":
		return store.LyricsEmbed, nil
	case "both", "all", "":
		return store.LyricsEmbedAndFile, nil
	case "file", "lrc", "sidecar", "file-only":
		return store.LyricsFileOnly, nil
	default:
		return store.LyricsOff, fmt.Errorf("lyrics: unknown mode %q (want off, embed, both or file)", s)
	}
}

func lyricsModeName(m store.LyricsMode) string {
	switch m {
	case store.LyricsOff:
		return "off"
	case store.LyricsEmbed:
		return "embed in tags"
	case store.LyricsFileOnly:
		return ".lrc sidecar only"
	default:
		return "embed in tags + .lrc sidecar"
	}
}

func displayAddr(host string, port int) string {
	switch host {
	case "0.0.0.0", "::", "":
		return fmt.Sprintf("<this-device-ip>:%d", port)
	case "127.0.0.1", "localhost":
		return fmt.Sprintf("localhost:%d", port)
	default:
		return fmt.Sprintf("%s:%d", host, port)
	}
}

// startupDirs is the set of directories the program is about to use. It exists
// so that a failure before the UI exists can say what was involved: the user
// whose program disappeared has no other way to learn which directory to fix.
type startupDirs struct {
	Scan      string
	Output    string
	Workspace string
	Settings  string
}

// startupFatal reports a failure that stops the program before it has a UI, and
// exits non-zero. It replaces log.Fatalf at startup because on Windows a
// double-clicked program's console closes with the process, so a plain fatal
// message is a flash and then nothing; holdOnStartupFailure keeps that window
// open long enough to be read, and is a no-op on the platforms where the
// terminal survives.
func startupFatal(dirs startupDirs, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Printf("%s", msg)
	holdOnStartupFailure(msg, dirs)
	os.Exit(1)
}

// openStore opens the settings store, moving to a writable directory when the
// requested one cannot be created.
//
// The directory a double-clicked program derives from the user's home is not
// always writable, and there is nobody to tell the user to fix it. Falling back
// beside the executable (where the workspace already defaults to, so a copied
// program folder stays self-contained) and then to the temp directory keeps the
// program usable. An explicit -config is honored as given: the user picked it.
//
// The directory actually used is returned so that the startup log and every
// later message name it rather than the one that was requested.
func openStore(dir string, defaults store.Config, explicit bool) (*store.Store, string, error) {
	candidates := []string{dir}
	if !explicit {
		if exe, err := os.Executable(); err == nil {
			candidates = append(candidates, filepath.Join(filepath.Dir(exe), "ncm-studio-data", "config"))
		}
		candidates = append(candidates, filepath.Join(os.TempDir(), "ncm-studio-config"))
	}
	var firstErr error
	for i, candidate := range candidates {
		st, err := store.Open(candidate, defaults)
		if err == nil {
			// Opening only proves the directory could be created. A directory
			// that exists but refuses new files — a managed profile, a folder
			// left owned by another account, a read-only mount — is the same
			// failure one step later: every setting the user changes quietly
			// fails to save. Probing here is what makes the fallback reach the
			// case that actually happens, rather than only the missing folder.
			err = writableDir(candidate)
			if err != nil && explicit {
				// The user named this directory, so it is honored even when it
				// cannot be written: refusing to start would be the flash this
				// whole path exists to avoid.
				log.Printf("settings: %s is not writable (%v); changes will not be saved", candidate, err)
				err = nil
			}
		}
		if err == nil {
			if i > 0 {
				log.Printf("settings: %s cannot be used (%v); falling back to %s", dir, firstErr, candidate)
			}
			return st, candidate, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, dir, fmt.Errorf("open settings in %s: %w", dir, firstErr)
}

// writableDir reports whether a new file can be created in dir, and removes it
// again. It is the cheap half of "can this directory hold the settings": the
// store's writes are create-write-rename, so a directory that will not take a
// new file will not take a setting either.
func writableDir(dir string) error {
	f, err := os.CreateTemp(dir, ".ncm-studio-write-test*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return nil
}

// A run without -port picks its port from this range. A fixed default is what
// made a second copy of this program (or anything else that already owned 8080)
// walk forward through ports the user then had to read off a log line. The
// browser the program opens carries the URL either way.
const (
	portRangeLo = 8000
	portRangeHi = 9000
)

// pickRandomListener binds a free port in [lo, hi], starting at a random point so
// that two runs started together do not walk the same path through the range.
// When every port in it is taken the OS is asked instead: a port outside the
// documented range is still better than refusing to start.
func pickRandomListener(host string, lo, hi int) (net.Listener, int, error) {
	span := hi - lo + 1
	if span <= 0 {
		return pickListener(host, 0)
	}
	start := lo + rand.IntN(span)
	for i := 0; i < span; i++ {
		p := lo + (start-lo+i)%span
		ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(p)))
		if err != nil {
			continue
		}
		actual, err := listenerPort(ln)
		if err != nil {
			ln.Close()
			continue
		}
		return ln, actual, nil
	}
	return pickListener(host, 0)
}

// pickListener binds host:port, walking up to nine ports further when the one
// asked for is taken, and letting the OS assign one when none of those are free.
//
// A busy port is the most common reason a second copy fails to start and, in a
// double-clicked program, the least readable: the window is already gone before
// anyone sees which port it wanted. The port is not a setting the user
// deliberately pinned, so moving is the right answer rather than exiting.
func pickListener(host string, port int) (net.Listener, int, error) {
	var firstErr error
	for p := port; p <= port+9 && p <= 65535; p++ {
		if p < 0 {
			continue
		}
		ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(p)))
		if err == nil {
			// p may be 0 (the OS was asked to choose), so the port that is
			// reported back comes from the socket rather than the loop.
			actual, err := listenerPort(ln)
			if err != nil {
				ln.Close()
				return nil, 0, err
			}
			return ln, actual, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		if firstErr != nil {
			return nil, 0, fmt.Errorf("%w (no port could be assigned either: %v)", firstErr, err)
		}
		return nil, 0, err
	}
	actual, err := listenerPort(ln)
	if err != nil {
		ln.Close()
		return nil, 0, err
	}
	return ln, actual, nil
}

// listenerPort reads the port a listener actually bound. It is split out
// because both the walk-forward path and the OS-assigned path need it, and the
// number the caller logs has to be the socket's, not the requested one.
func listenerPort(ln net.Listener) (int, error) {
	_, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(portStr)
}

// browserURL is what the browser is pointed at. A wildcard bind is reachable on
// loopback, which is what a browser on the same machine should open; 0.0.0.0
// and :: are addresses to listen on, not pages to visit.
func browserURL(host string, port int) string {
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/"
}

// browserWanted is the decision to open the UI in a browser, kept apart from
// the act so that the rules can be tested without a desktop.
func browserWanted(noBrowser, interactive bool) bool {
	return !noBrowser && interactive
}

// interactiveConsole reports whether the program was started from a console
// window rather than by a service manager, a pipe or a CI job. os.Stdout being
// a character device is the portable way to ask that.
func interactiveConsole() bool {
	info, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// lyricCaches hands out one lyric client per cache directory.
//
// The cache lives in the workspace, and the workspace can be changed from the
// settings page while the program runs, so the client cannot be built once at
// startup. Caching by directory keeps a change from leaking a client per file.
type lyricCaches struct {
	mu     sync.Mutex
	dir    string
	client *lyric.Client
	// store is where the NetEase login cookie lives; a signed-in client gets a
	// much larger search allowance, see store.Cookie.
	store *store.Store
	// pool is the app-local sing-box pool. Every lyric client handed out gets
	// the pool's stable RoundTripper; when the pool is off it passes requests
	// straight through to the normal transport.
	pool *ippool.Manager
}

func (c *lyricCaches) forWorkspace(workspace string) *lyric.Client {
	dir := filepath.Join(workspace, "lyrics")
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil || c.dir != dir {
		c.client, c.dir = lyric.NewClient(dir), dir
	}
	// Applied on every handout, so a cookie saved in the settings takes effect
	// for the next file rather than at the next restart.
	if c.store != nil {
		c.client.SetCookie(c.store.Cookie())
	}
	if c.pool != nil && c.client.HTTP != nil {
		c.client.HTTP.Transport = c.pool.Transport()
	}
	return c.client
}

// lyricResultState maps a conversion result to the row's lyric state and to
// whether the catalogue explicitly answered "no lyrics for this track".
//
// "No lyrics" is an answer, not a failure: the row reads 无歌词, the file is
// marked confirmed-none so later lyric batches leave it alone, and nothing is
// queued for a rate-limit retry. Only a real lookup failure is "failed"; a
// conversion that never asked (lyrics off, no client) or never found an id is
// "none" without a mark. This is the same distinction the fill-info and lyric
// pages already make; the conversion path used to derive "failed" from any
// warning, which turned every instrumental into 歌词获取失败.
func lyricResultState(res *pipeline.Result) (state string, confirmedNone bool) {
	if res == nil {
		return "none", false
	}
	switch {
	case res.Lyrics != nil:
		return "ok", false
	case res.LyricsNone:
		return "none", true
	case res.LyricsFailed, len(res.Warnings) > 0:
		return "failed", false
	default:
		return "none", false
	}
}

// makeProcessor adapts the pipeline to the job pool, adding the decisions the
// pool itself has no business making: whether to skip a file that is already
// decrypted, and recording the result afterwards.
func makeProcessor(st *store.Store, caches *lyricCaches) job.Processor {
	return func(ctx context.Context, it *job.Item, report job.Reporter) (job.Result, error) {
		cfg := st.Config()

		// What happens when the file this run would write is already there: the
		// setting, or the answer the page collected for this batch. "Ask" is not
		// something a processor can do — a run that got no answer does nothing,
		// rather than picking one on the user's behalf. The decision itself
		// belongs to the pipeline, which knows the destination; see
		// pipeline.resolveOutput.
		existing := cfg.Existing
		if it.ExistingMode != nil {
			if m := store.ExistingMode(*it.ExistingMode); m.Valid() {
				existing = m
			}
		}
		if existing == store.ExistingAsk {
			existing = store.ExistingSkip
		}
		if it.Force {
			// The explicit "do it anyway" the settings page's re-decrypt action
			// sends: replace what is there rather than skipping it.
			existing = store.ExistingOverwrite
		}

		// A file may carry its own landing for the lyrics, chosen in the list
		// without moving the setting that governs the rest of the batch.
		mode := store.LyricsMode(cfg.Lyrics)
		if it.LyricsMode != nil {
			if m := store.LyricsMode(*it.LyricsMode); m.Valid() {
				mode = m
			}
		}

		// The source of a lyric is one setting for every path that reads one, so
		// a .ncm decrypted again is answered from the catalogue or from the
		// cache exactly as a backfill would be. A nil client is left alone:
		// pipeline.Process knows what to do without one.
		client := caches.forWorkspace(cfg.Workspace)
		if client != nil {
			client.SetRefresh(cfg.LyricsSource == store.LyricsSourceFetch)
		}

		res, err := pipeline.Process(ctx, it.Path, pipeline.Options{
			OutputDir: cfg.Output,
			Lyrics:    pipeline.LyricsMode(mode),
			Client:    client,
			Existing:  pipeline.ExistingMode(existing),
		}, func(p pipeline.Progress) {
			report(p.Stage, p.Done, p.Total)
		})
		if err != nil {
			return job.Result{}, err
		}
		if res.Cached {
			// The destination is already there: nothing was written this run,
			// which is what keeps the source out of the offer to delete it.
			return job.Result{Output: res.OutputPath, Lyrics: "ok", Cached: true}, nil
		}

		// The digest is what the record is keyed by, and it is only needed when
		// something was actually written: hashing a file the run skipped is the
		// most expensive part of doing nothing.
		hash, err := st.FingerprintCached(it.Path)
		if err != nil {
			return job.Result{}, fmt.Errorf("read file: %w", err)
		}

		lyricState, confirmedNone := lyricResultState(res)

		// The pipeline reports the name and the id it settled on, which are not
		// always the container's own: a file with an empty metadata block gets
		// its name from the source file and its id from a confirmed search.
		// Recording the raw "xxx.ncm" name and a zero id is what left the cover
		// and info pages with nothing to look up.
		title := res.DisplayName
		if title == "" {
			title = it.Name
		}
		if err := st.Record(store.Record{
			SourceHash: hash,
			SourcePath: it.Path,
			OutputPath: res.OutputPath,
			Title:      title,
			MusicID:    res.MusicID,
			Lyrics:     res.Lyrics != nil,
			At:         time.Now(),
		}); err != nil {
			log.Printf("record %s: %v", it.Name, err)
		}

		// Only an explicit "the catalogue has no lyrics for this track" is
		// remembered. A conversion that did not ask for lyrics, found no id,
		// or hit a request failure must not mark the file as confirmed none.
		switch {
		case confirmedNone:
			if err := st.MarkNoLyrics(res.OutputPath); err != nil {
				log.Printf("mark no lyrics %s: %v", filepath.Base(res.OutputPath), err)
			}
		case lyricState == "ok":
			st.ClearNoLyrics(res.OutputPath)
		}

		// The source is deleted only when it was actually decrypted just now,
		// never on the path above that short-circuits a file already done —
		// that branch runs before anything has been read, and removing a file
		// on the strength of a record rather than of an output written in this
		// run is not what "delete after decrypting" says. A failure to remove
		// is a warning on the row rather than a failed job: the audio is on
		// disk and correct, and that is the part that matters.
		removed := false
		var warnings []string
		warnings = append(warnings, res.Warnings...)
		if cfg.DeleteSource == store.DeleteAuto {
			if err := os.Remove(it.Path); err != nil {
				log.Printf("delete source %s: %v", it.Name, err)
				warnings = append(warnings, "the source file could not be deleted: "+err.Error())
			} else {
				removed = true
			}
		}

		return job.Result{
			Output:        res.OutputPath,
			LRC:           res.LRCPath,
			Lyrics:        lyricState,
			Warnings:      warnings,
			Removed:       removed,
			SearchLimited: res.SearchLimited,
		}, nil
	}
}
