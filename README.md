# NCM Studio

[English](README.md) | [中文](README.zh.md)

A single Go binary with a built-in web UI for the music you own: decrypt your NetEase Cloud Music
`.ncm` files into FLAC / MP3 with their metadata and artwork, then keep the library tidy and
playable — all from your own machine.

**What it does**

- **Decrypt `.ncm` → FLAC / MP3** — audio is copied and the tags are written in one pass: title,
  artist, album, year, track/disc number, label, cover, and the lyrics fetched by song id. A
  matching `.lrc` can be written beside the file.
- **Fill in the tags** — look up missing ID / title / artist / album / year / track / disc / label
  from NetEase. *Fill in only what is missing* never replaces a value the file already has; quick
  mode writes the first candidate instead of stopping on a tie, while ties otherwise wait for your
  choice.
- **Lyrics & translation** — fill in lyrics after the fact, import/export `.lrc`, and translate with
  an OpenAI-compatible model (loose or literal style). A track the catalogue has no words for is
  recorded as *no lyrics*, not as a failed lookup; conversion marks it the same way.
- **Covers** — per file: view, upload, pull the official artwork, remove. Batch: upload one image
  to many files, pull each file's own official cover, restore each file's own original; the
  original is remembered before any batch write.
- **Albums** — group by the album id the files carry and unify `ALBUMARTIST` to the release's own
  credit, so a player stops drawing one album as several cards. Track-level `ARTIST` is left alone.
  When one album name carries several NetEase ids, an independent **original-cover** switch groups
  same-cover ids in random-colour frames, lets you pick a batch and merge the minority into the
  majority — opt-in separately because a cover match can be wrong — and an optional sub-switch also
  aligns the target album's song ID, title and artists.
- **Advanced edit** — every tag of a file as an editable key/value list, saved exactly as typed
  (its own tab, also reachable from the cover editor).
- **IP pool** — import your own proxy subscription; the embedded sing-box carries this app's
  NetEase requests (and only this app's) and rotates the egress IP when NetEase answers 405/406,
  with an opt-in subscription refetch when the pool runs dry. No system proxy, no TUN.
- **Sensible on slow disks** — one write stream at a time saturates a USB stick; leftover `.part`
  files are cleaned up and retried.
- **Runs out of the box** — Windows installer and portable zip, Linux / macOS / FreeBSD binaries,
  `.deb` and AppImage; the UI speaks Simplified / Traditional Chinese, English, Japanese and Korean.
  Nothing leaves the machine except the NetEase lookups and the optional translation service.

## Build

```bash
go build -tags "with_quic with_utls" -ldflags "-X main.buildVersion=1.0.0" -o ncmstudio .
```

Those two tags matter to the embedded sing-box used by the IP pool: `with_quic` registers
hysteria2 / tuic, and `with_utls` registers the uTLS fingerprints that most vless / vmess / trojan
nodes need. Every release artifact is built with both. Apart from that, nothing needs cgo or a
toolkit.

Cross-compiling for a phone (run this on a computer):

```bash
GOOS=android GOARCH=arm64 CGO_ENABLED=0 \
  go build -tags "with_quic with_utls" -ldflags "-X main.buildVersion=1.0.0" -o ncmstudio .
```

## Run

```bash
./ncmstudio                       # scan home, write to ~/ncm-output
./ncmstudio -dir /sdcard/Music -output /sdcard/Music/mp3
./ncmstudio -workers 4 -lyrics both
./ncmstudio -version
```

Then open the address the program prints (`open http://…`), or the port you passed with `-port`.

Without `-port`, the UI port is picked at random from **8000–9000** (the program still opens the
browser itself; the address is the `open http://…` line in the startup log), so it never moves
somewhere you cannot find just because 8080 happened to be taken. When you do pass `-port` it is
honoured exactly; if that port is taken it tries the next ones (up to nine), and after that the
system picks one — a port conflict never makes it exit.

On Windows you can double-click `ncm-studio.exe` and the browser opens by itself, no need to dig the
address out of a log first; `-no-browser` turns that off (it is off already when the program is
started by a service manager, a script or a pipe).

There are two ways to get the Windows build; pick whichever you prefer:

- `ncm-studio-<version>-windows-amd64-setup.exe` — the **installer**. Installs into the current
  user's own directory (`%LOCALAPPDATA%\Programs\ncm-studio`), raises no UAC prompt, adds start-menu
  and desktop shortcuts, and can be removed from "Apps & features" (the uninstaller asks whether to
  delete the cover library and settings along with it).
- `ncm-studio-<version>-windows-amd64.zip` — **portable**. Unzip it and double-click
  `start-ncm-studio.bat`; the whole program is that one `.exe`, so you can copy it anywhere.

| Flag | Default | Meaning |
| --- | --- | --- |
| `-host` | `127.0.0.1` | Listen address; only `0.0.0.0` opens it to the LAN |
| `-port` | random 8000–9000 | Listen port; random free port in that range when omitted, the given port otherwise (shifted forward when taken) |
| `-dir` | home | Directory scanned for `.ncm` files |
| `-output` | `<dir>/ncm-output` | Where decrypted files are written |
| `-workers` | `3` | How many `.ncm` files are decoded at once: 1 decodes one at a time, 2 decodes two, and so on; only 1–16 are accepted |
| `-lyrics` | `both` | `off` / `embed` / `both` |
| `-workspace` | program directory | Where the cover library and lyric cache live |
| `-config` | system config directory | Where settings are stored |
| `-no-browser` | off | Do not open the browser on startup |

When the settings directory is not writable (a managed environment, a read-only directory, a home
hidden by policy), the program falls back to `ncm-studio-data\config` next to the executable, then to
the system temp directory, and prints whichever one it actually used in the startup log — an
unwritable settings file never stops it from starting.

Settings persist: once changed in the web UI's Settings page, the next start reuses them. But
**flags given explicitly on the command line always win** over the saved settings — only the ones you
did not pass are read from the file, so a stale config can never silently override the command line.

## The four directories

The first launch asks for three directories; afterwards each one is managed separately and can be
changed at any time on the home page or in Settings:

| | Purpose | Default |
| --- | --- | --- |
| Scan directory | Where `.ncm` files are | home |
| Output directory | Where decrypted music is written | `<scan directory>/ncm-output` |
| Audio directory | Where files are looked for by 補歌詞 / lyrics-file / AI translation / covers / info | follows the output directory |
| Workspace directory | Where the cover library and lyric cache live | program directory |

**The scan directory only does "find `.ncm` files to decrypt"; the audio directory only does "work on
audio that is already decoded".** The two do not overlap by default, so you never have to switch the
directory back and forth between "decrypt" and "fill in lyrics": decryption looks for `.ncm` files in
the scan directory and writes the music to the output directory, and the audio directory follows the
output directory by default. The directory box at the top of the audio pages changes the **audio
directory**, not the scan directory; fill it in to pin it somewhere else (another disk's music
library, say), and clear it to go back to following the output directory. The Settings page can
change and clear it too.

A change to the workspace directory takes effect immediately, no restart — the cover library and the
lyric cache both move with it.

**"Already decrypted" now means "is that file in the output directory", not "is there a record".** The
decryption records only keep "what is this track's ID / name / lyrics" (used by the info page, the
cover editor and lyrics filling) and no longer decide whether to skip — a record's path may point at a
disk that has since been unplugged or a directory that has since been changed, while whether the file
is in the current output directory is something you can see right now.

So after changing the output directory you just press "Start" and the files are decrypted into the
new one; the old ones stay where they are and are not deleted. **"Files already decrypted"** in
Settings decides what happens when the destination file exists: **skip** (default), **overwrite**
(rewrite in place), **keep both** (number past it as `(1)`, `(2)`…), **ask each time** (asked once when
decryption starts, affecting only this run). The **"re-decrypt into the current output directory"**
button in Settings is a one-shot shortcut: it converts in one pass the ones the records say were
decrypted somewhere else.

At the bottom of the Settings page there is also **"Sign in to NetEase (optional)"**: NetEase's search
endpoint is tightly rate limited for clients that are not signed in (especially obvious when filling
in album information, where a whole album has to be looked up). Sign in to `music.163.com` in your
browser, paste the value of `MUSIC_U` (or the whole Cookie) and save it — **it takes effect
immediately, no restart**. The credential is stored separately in `netease-cookie.json`, never in the
settings file, and it is never read back into the UI.

**All of these decisions live on the server.** The page only sends "which files you ticked"; which
mode to use, which rows are already decrypted, whether that "ask each time" dialog should appear — the
server reads the settings and decides. The page only asks the questions and sends the answers back.
That way the same question never gets two answers (previously the page decided once and the server
decided again, and when the two disagreed you got "chose overwrite but it ran as skip").

## Web interface

Twelve tabs:

- **Convert** — three directory cards at the top, one click to change any of them. Choose a directory,
  scan, tick, start; progress is pushed per row over SSE and can be stopped at any time. `.ncm` files
  can also be dropped straight onto the page to upload. The stepper in the run bar adjusts how many
  files are decoded at once and takes effect immediately. Besides title/artist/album and lyrics, a
  conversion also fetches **year, track number, disc number and label** from NetEase's album endpoint
  and writes them into the tags (see "Album information").
- **Fill in info** — identity only, no lyrics: looks files up on NetEase by file name and tags and
  writes the missing **ID / title / artist / album / year / track number / disc number / label** into
  them. Eight checkboxes plus an "All"; ticking one writes only that field. The list marks what each
  file is missing, and "only files that need it" picks them out in one click. Only empty fields are
  written, existing tags are never overwritten, and files that are complete are skipped.
  - **When the same recording is on several albums it does not choose for you** (original release,
    reissue, compilation — the durations are often identical): the row stops at "needs review" and
    lists the candidates (title · artist · album · duration); "Use this" writes that one file only.
    If none of them is right, type another keyword in the row's box and search again (results are
    cached the same way, so later picking costs no requests).
  - **Batch**: tick several rows and press "Write the N selected tracks to the same album" — pick one
    album from those rows' candidates and each track **finds its own place on that album** (by title +
    duration); it is written only when found, with its own track number. A track that is not found
    there is not touched at all.
  - With "Overwrite tags already written" ticked (on by default), files that already have an
    ID/album are identified again — that is the only way to fix tags a previous tool wrote wrongly.
    Files whose identity did not change are not rewritten.
  - **Fill in only what is missing** (the checkbox in the toolbar): this batch
    **works out per file what is missing and fills exactly that**, so you do not have to pick
    among the eight field boxes. A file that carries a song id is looked up **by that id**
    (one song call plus one album call per file, and one album request serves a whole folder),
    which spends **no search request**; a file without an id is searched by name exactly as usual.
    It writes only empty fields and **touches not one value already in the file** — so
    "overwrite tags already written" and the eight field boxes take no part in this mode (the
    page greys them out), and an overwrite box left ticked cannot turn a fill into a replace.
    To correct what an older tool wrote wrongly, turn it off and use the field boxes + overwrite.
  - **A file that carries its song id spends no search request at all**: the album name, release
    year, label, track and disc numbers are asked for **by that id** (the per-song call plus the
    album call — a different API from search, so it keeps answering while search is rate limiting
    you). Only a file with no id, or one whose id-based lookups name no release, falls back to a
    single search by name.
  - **The row's marker never contradicts the row.** A gap says "missing …"; "complete" appears only
    when nothing is missing; a file that is missing something NetEase simply does not have (some
    tracks are listed without any release information) says "nothing on NetEase to fill this in";
    and a file left alone because you only ticked a few field boxes says "the fields you asked for
    are all there".
  - **Quick mode** (the "quick mode" checkbox in the toolbar, off by default): with it ticked, the
    rows this batch **cannot settle no longer stop for a choice** — the **first candidate** is
    written instead, the entry a chooser would have listed on top, together with its release, year,
    track number, disc number and label. It is for "flush the whole library once, deal with the odd
    wrong one later": one pass, no rows left waiting for review.
    The trade, stated plainly: it may pick the wrong release, and on a row it was not sure about it
    may even pick the wrong song — running the batch again with "Overwrite tags already written"
    corrects that. **A row with no candidate at all still stops** (a search with no title-sharing
    result, or a name with nothing searchable in it): there is nothing to write there, and stopping
    is the right answer.
    The switch is remembered in the browser, so the next visit starts where this one left off;
    turning it off restores the ask-and-choose behaviour described above exactly.
- **Fill in lyrics** — adds lyrics to audio that is already decrypted: searches NetEase using the tags
  and file name and writes them once the match is certain. A track that matched but has no lyrics is
  not a wasted run: the ID and the album are written all the same (see "Lyrics"). The directory box at
  the top of this page is the **audio directory** (following the output directory by default), and it
  has nothing to do with the scan directory. When NetEase rate limits you, tick "retry automatically
  when rate limited" and it re-runs just the files that failed once the cooldown passes (same as the
  convert and fill-in-info pages).
- **Lyrics file** — imports and exports between the lyrics in the tags and a matching `.lrc`.
- **AI translation** — translates lyrics with a model and writes them back into the file. Two prompt
  sets, switchable at any time: **free translation** (the default: follows meaning and mood, reads
  like lyrics in the target language) and **word-for-word** (sticks to the original word order and
  structure, good for reading against the source). Under both styles the line count and the timeline
  correspond one-to-one exactly.
- **Covers** — look at and replace covers file by file, or complete the missing ones by name (see
  below).
- **Albums** — groups the files by the NetEase album id they carry and shows why a player draws
  several cards for one release: the distinct `ALBUMARTIST` values on its files. "Unify this
  album" / "Unify all" writes the catalogue's album-level artist to every track of the release
  (see "One album shown as several cards"). An independent **original-cover** switch also frames
  batches of same-name ids whose recorded original covers match, lets you tick a batch and merge
  the minority into the majority (see "Force-aligning same-name albums by the original cover").
- **Advanced edit** — every tag of a file as editable "key — value" rows (see "Advanced edit
  mode"); the same editor is also reachable from inside the cover editor.
- **IP pool** — import a proxy subscription and let the embedded sing-box carry all of this
  app's NetEase requests through its nodes; a rate-limited egress IP is swapped for the next
  one automatically (see "IP pool: rotating egress IPs inside the app").
- **Files** — browse the disk, rename, delete, download, or make a directory the scan source. On
  Windows every partition is its own entry (a row of drive letters at the top, and the first crumb is
  the drive letter itself), so D:, E:, external hard disks and phone USB sticks can all be entered
  directly instead of being locked to C:.
- **Info** — each file's platform ID, format, bitrate, duration, and whether it has lyrics and a cover.
- **Settings** — the four directories, how many files are decoded at once, the lyrics mode, what to do
  with files already decrypted, the UI language (Simplified Chinese / Traditional Chinese / English /
  Japanese / Korean), and the scan size filter (see below).

Files already decrypted are skipped automatically when the destination file is in the output directory
(not by content fingerprint); delete the output file and it queues up again. After changing the output
directory, press "Start" to re-decrypt the recorded ones into the new directory, or use the
"re-decrypt into the current output directory" button in Settings; you can also set "files already
decrypted" to overwrite / keep both / ask each time.

## Scan size filter

Settings has a "scan size filter (smaller than)" item: a number plus a unit dropdown (KB / MB / GB),
defaulting to **500 KB**.

- Files smaller than that never enter the conversion queue and cannot be ticked; leave it empty or
  put `0` for no filtering.
- The filter **does not hide files**: the row is still in the list, it is just marked "smaller than
  500 KB" and cannot be ticked. Hiding it would be easier, but then nobody could tell what went
  missing from a folder.
- Changing it rescans the current page immediately, no manual rescan.
- What is stored is always a byte count and the unit is only how it is displayed; switching the
  dropdown from KB to MB therefore never moves the threshold behind your back — what the page says is
  what it is.
- The filter applies to the convert list, fill-in-lyrics, covers, lyrics file and the info page alike
  — they all use the same setting.

## Covers

Every audio file in the list has an image button next to it, and opening it gives you the cover
editor. Three parts:

- **True original cover** — the cover the file carried when it was first opened; kept forever, cannot
  be deleted.
- **NetEase official cover** — the full-size image fetched with the file's `musicId`, usually sharper
  than the one the file carried.
- **Cover history** — replaced covers are kept automatically and can be restored with one click, or
  deleted.

Replacing a cover rewrites only the tag block and not one byte of audio data, so even a hundred-megabyte
file switches instantly. The cover library is indexed by **audio fingerprint** (the sha256 of the first
256 KiB of audio) rather than by path, so renaming and moving lose nothing; delete the file and the
cover is still in the library.

After a cover is changed:

- **That row's thumbnail in the list updates immediately**, with no rescan and no page refresh. What
  happens underneath is that the image URL gets a version number belonging to this file alone (the
  other rows' URLs do not change by a single character, so nothing is re-downloaded), and the server
  sends an ETag for "the current cover", so a page refresh is a 304 rather than re-downloading a few
  hundred images.
- If the editor is open and the page is redrawn while a request is still in flight (a language switch,
  say), it no longer crashes on empty data.
- **An in-place rewrite is used whenever possible instead of rewriting the whole file**: FLAC's
  metadata chain is usually followed by a PADDING block, and when the new cover fits, only those few
  kilobytes of metadata are rewritten while the audio is untouched. Measured on a 40.3 MB track,
  replacing the cover wrote 0.08 MB; when it does not fit (a much larger image, say) it falls back to
  rewriting the whole file, and the audio was verified byte for byte in both cases.

### Completing covers by name

"Complete covers by name" in the cover page's toolbar is the cover counterpart of lyrics completion:
for files in the list **without a cover**, it searches NetEase with their tags — or, when the tags say
nothing, with the "artist - title" parsed from the **file name** — and writes the official cover (the
1024×1024 one) into the file once the match is certain.

- One file at a time, and it can be stopped at any time; only the tag block of each file is rewritten.
- Files that already have a cover are left alone — that image was chosen by someone, and silently
  replacing it is the one irreversible operation here.
- Files whose match is uncertain are not written; they are marked "needs review" with the reason on
  the row (the same decision procedure as lyrics filling).
- Files that are too small (below the scan size filter above) are refused outright and nothing is
  written to them.

**A single file can be looked up by name too.** In the editor's "NetEase official cover" part, the
button says "Fetch from NetEase" when the file has a `musicId`, and becomes "Look up by name" when it
does not (decrypted by an early version, or came from somewhere else): it searches using the tags and
the file name, and if it is confident enough it takes the image, stores it in the cover library and
records the ID it found so the next time needs no search; if it is not confident, it lists the
candidates (title · artist · album) for you to pick one, and only "Use this" fetches its image. The
criteria are the same set used by batch cover completion and lyrics filling: when in doubt, nothing is
written.

### Batch cover changes

Every row on the covers page has a checkbox, and once rows are ticked the toolbar offers three batch
actions:

- **Set one cover on many** — pick an image and write it into every ticked file.
- **Pull NetEase covers** — fetch the official artwork **per file**, by that file's own song id (a file
  with no id is matched by name; a match that is not certain leaves the file alone).
- **Restore original covers** — put back **each file's own** original artwork.

All three work file by file and report file by file: which one was written, which was not, and why.

**A whole folder is never given one image by accident.** Restore reads each file's own cover library;
the NetEase pull asks about each file's own song; and if two different files in one batch would be
matched to the same song (both without a title, say), the second is left alone and reported instead of
making the folder share a cover. Copies of the same audio (same audio fingerprint) really are two
copies of one track, and sharing their original is correct.

**A batch cover change cannot lose an original.** Before it writes anything, the batch files each
file's **current** artwork as that file's original — even a file that has never been opened in the
editor. So after writing one image over a selection, "Restore original covers" still brings back each
track's own artwork.

**The catalogue's image is used only when the original is really gone.** A file with no original left
(an older library, a cleared cover store) falls back to its NetEase cover during a restore, and the
result says how many files that happened to.

### Advanced edit mode (every tag by hand)

**Advanced edit** is a tab of its own: choose a folder, scan, and press **"Edit every tag"** on
any writable file. The same button is also inside the cover editor. The dialog lists **every tag**
the file carries as "tag name — value" rows, all of them editable.

- Change a value, rename a key, **empty a value to delete that tag**, or add a row for any custom tag.
- Saving writes the block back **exactly as written**: nothing is checked against NetEase, no other
  field is filled in, and a tag that is not listed is deleted (the page asks first and says so).
- On FLAC that is the whole Vorbis comment block (composer, genre, replay gain, the encoder line and
  all); on MP3 it is the text frames and the user-text (TXXX) frames — the cover and the lyrics
  timeline are not text and are neither shown nor touched.
- Not one byte of audio data is changed.

## Lyrics

`.ncm` files contain **no lyrics**, only a song ID (`musicId`). So decryption uses that ID to call
NetEase's public endpoint:

```
https://music.163.com/api/song/lyric?id=<musicId>&lv=-1&kv=-1&tv=-1&rv=-1
```

No sign-in needed. It takes `lrc.lyric` (the original) and `tlyric.lyric` (the translation) and writes
them as in the table below.

**What about `.ncm` files with no ID in the container?** Some `.ncm` files have an empty metadata block
(stored by third-party tools, or simply never written by the client) with no `musicId`, no title, no
artist and no album — such a file used to decrypt into nothing but a cover, looking like "nothing was
fetched at all". Now:

1. The title and artist are split out of the **source file name** and written into the tags
   (`artist - title.ncm` is the naming convention in these libraries; the album has no source and is
   left empty rather than guessed);
2. With no ID, NetEase is **searched once by name** (using the tags just filled in from the file name
   and the file name itself, the same matching as lyrics filling and cover completion): only when it
   is certain that this is the track are the found `musicId`, title, artist and album written into the
   file and the lyrics fetched; when it is not certain, not a single guessed value is written and the
   reason is shown on that row so you can pick on the "Fill in lyrics" page yourself.

So the rule has not changed: **write only what can be confirmed, only hint what cannot**. And the
evidence is not the name alone — duration and version suffixes are weighed too, so two different songs
sharing a name never overwrite each other. The one exception is **two search results that are exactly
tied**: title, artist, version and duration all identical, which means the original album and a
reissue/compilation of the same recording, where neither the recording nor the lyrics can differ and
the only difference is which release owns the album name and the ID — in that case the first result in
search order is written and noted on the row; you can pick again on the "Fill in lyrics" page.

**Copy numbers at the end of the file name are stripped before searching** (`(1)`, `(2)`, `（1）`…):
they are the suffix the file system adds for duplicate files, not part of the song's name; searching
with it matches nothing, which is why copies produced by "keep both" used to have no ID and no album.

**Long titles get one more attempt.** Classical movements and soundtrack cues often stuff a whole work
into the title (a hundred-plus characters), and searching with the whole string returns a pile of
unrelated pieces; when none of the earlier attempts finds a result with the same title, the last
sentence of the title (the part after `. `, e.g. `Largo e pianissimo sempre`) is searched once more —
measured, that sentence finds the same recording directly, duration and all. Ordinary songs match on
the first attempt and cost no extra requests.

| `-lyrics` | Behaviour |
| --- | --- |
| `off` | No lyrics, decrypt only |
| `embed` | Write into the audio tags only |
| `both` | Tags + a matching `.lrc` file (default) |

Fields written into the file:

- `LYRICS` — bilingual merge (original and translation interleaved), the one players display
- `UNSYNCEDLYRICS` / `USLT` — the same, for players that only know this field
- `LYRICS_ORIGINAL` — original only
- `LYRICS_TRANSLATION` — translation only

When the endpoint answers "no lyrics" or `uncollected`, the file is skipped and marked `none` in the
UI, which is not a failure; a network error is marked `failed`, and the audio is produced as usual,
just without lyrics.

**When a track matched but has no lyrics of its own** (common for classical and instrumental music),
the `musicId`, title, artist and album are written into the file all the same. This used to write
nothing, with the result that within one album **the tracks with lyrics carried the album name and the
ones without were blank**, which looks in a player like they belong to several different albums. The
lyrics mode still governs this: `off` and the `.lrc`-only modes do not touch the audio file.

## Album information (year / track number / disc number / label)

NetEase's song search endpoint already carries the album id and release time, and the song detail
endpoint carries the track number; while an album's **release year, label, release type and each
track's disc/track number** all come back in a single request:

```
https://music.163.com/api/v1/album/<albumId>     # ask this first
https://music.163.com/api/album/<albumId>        # an alternative form, the fallback when the first is refused
```

So both paths write these four fields (only where they are empty; existing tags are never overwritten):

- **During conversion**: the container already records the album id, so it is looked up along the way
  (once per album, cached in memory in the client) and written into the tags together with the lyrics.
- **On the fill-in-info page**: when the file lacks these, or even lacks the album id, the matched
  result is used to get the album id and then the album is looked up. Ticking only these four fields
  does not search for the song again — one request per album is enough.

**What if the file has no album id?** (Every version of this program before 1.7.4 never wrote that
field, so every old library is in this state.) Then the song detail endpoint
`api/song/detail?ids=[<musicId>]` is asked once: it also carries the release year, the label and this
track's own disc/track number, and the album id it finds is written into the file as well — so the
next time, the same album needs only the album request.

**The label is optional.** Many releases (user uploads, independent singles) simply have no label at
NetEase, so "missing label" does not count as "missing information": the row never stays flagged
because of it, and "only files that need it" does not keep picking it out; run it with that box ticked
and it writes the label when it finds one, skips when it does not.

Tags written:

| Meaning | FLAC (Vorbis comment) | MP3 (ID3v2.3) |
| --- | --- | --- |
| Year | `DATE` | `TYER` |
| Track number | `TRACKNUMBER` | `TRCK` |
| Disc number | `DISCNUMBER` | `TPOS` |
| Label | `LABEL` | `TPUB` |

Reading back is more tolerant than writing: a `DATE` of `2003-07-31` is accepted (the year is taken),
a `TRACKNUMBER` of `3/11` is accepted (the number before the `/` is taken), as are the old spellings
`YEAR` / `TRACK` / `ORGANIZATION` and ID3v2.4's `TDRC`. The year must be 1900–this year + 1 and the
track/disc numbers 1–999 — NetEase's metadata is filled in by users, with negative timestamps for 1965
and release dates written as next year or later, and anything out of range is treated as "unknown"
rather than written into the file.

**Genre/style**: NetEase's public endpoints have no such field (an album's `tags` is empty in
practice), so none is written. The only thing that comes close, `equalizers`, is a coarse
classification for EQ presets with sparse coverage (pop/rock/dance/live) and cannot stand in for genre.

## One album shown as several cards: the album artist

A player groups its album cards by **(album, album artist)** — `ALBUM` plus `ALBUMARTIST`
(ID3 `TPE2` on MP3). On a soundtrack or a collection the tracks' own `ARTIST` lists legitimately
differ from track to track (the soloist, the composer, the orchestra), but the album-level credit
must be one value for the whole release. When `ALBUMARTIST` was filled from each track's own
artist list, `ALBUM` and the album id stayed identical while the album broke into as many cards as
there were different lists. That is a tagging problem, not a player problem.

Two things now keep the album artist consistent:

- **New conversions** write `ALBUMARTIST` / `TPE2` from the catalogue's own release-level credit
  (`album.artists` on `api/v1/album/<id>`, not any track's `ar`). Every track of the same album
  gets the same string.
- **The Albums tab** repairs an existing library. It scans the folder, groups the files by the
  NetEase album id they already carry, and shows each release with the distinct `ALBUMARTIST`
  values found on its files. "Unify this album" / "Unify all" then writes the catalogue's
  release-level artist into `ALBUMARTIST` of every file sharing that album id.

What the repair does and does not touch:

- It **replaces `ALBUMARTIST` / `TPE2`** with the catalogue's album-level artist (for example
  `马友友`, which is what `album.artists` says for *Yo-Yo Ma Plays Ennio Morricone* — not the 16
  tracks that list `马友友,Ennio Morricone,Roma Sinfonietta`).
- **`ARTIST` stays exactly as it is**: those per-track performer lists are correct.
- A missing **album name, year or disc number** is filled from the same album answer; a value the
  file already has is never overwritten.
- **Audio is not touched** (the audio fingerprint before and after is the same). The tag block is
  rewritten, so each changed track is copied in full — on a slow USB stick allow minutes, and the
  page rewrites files one at a time.
- Nothing is guessed from folder names or file names. A file with no NetEase album id is counted
  separately and left alone. If the catalogue has no entry, or names no album-level artist, that
  album is left unchanged and the page says why. A second run rewrites nothing and reports the
  files as already consistent.

Because this is a change to tags the user owns, the page asks once before writing and shows, per
album, how many files were rewritten, how many already matched, and any file that failed.

## Force-aligning same-name albums by the original cover

NetEase sometimes files one release under several album ids that all carry the same name — and
even the title can differ by a space or punctuation ("Nos. 5 & 7" vs "Nos.5 & 7"). Names are
compared with case, spacing, punctuation and full-width forms folded. "Unify" works inside one id
and cannot see that two ids are the same release. The Albums tab has a separate, off-by-default
switch for that: **Force-align same-name albums by original cover**.

- **Original means the first-time cover.** The comparison uses the artwork saved the first time
  this tool saw each file (`cover.KindOriginal`, the "true original" in the cover editor), never
  the picture the audio currently carries. A file with no recorded original contributes no
  evidence; nothing is guessed from its current cover.
- **Coloured batches.** With the switch on, the scan also reports each same-name album id's
  recorded original-cover digest. Albums sharing a name and a non-empty digest with at least one
  other id are drawn in one randomly chosen frame colour per batch. Different batches get
  different colours; albums with no usable record, or whose files' originals disagree, get no
  colour. Only ids whose name occurs more than once are selectable.
- **Pick the first: only its batch stays.** Once one album is ticked, every other colour
  disappears and the chosen batch (same name, same original cover, the ticked one included) is
  framed in red. Tick the rest of that batch and press "Merge selected". Ticking an album without
  a red frame first asks: the original cover is not the same picture, or no record exists to
  confirm it. Cancel keeps it unselected; "Merge anyway" accepts it, and the final merge
  confirmation repeats the warning.
- **Minority moves into majority.** The selected album with the most files keeps its id; ties
  keep the album picked first. Each file of the other ids is rewritten once: album id, album
  artist, album name, year, disc, track number and label come from the target release's NetEase
  entry. Track/disc come from the target's listing of the same `musicID`; duplicate album entries
  may use other song ids, so a unique match on the folded track title is the fallback. Audio,
  lyrics and the current cover are untouched. Ids with different folded names are refused;
  without the page's confirmation a differing or unknown original cover also gets HTTP 409 from
  the server and nothing is written. Reading originals never creates a cover record for a track
  that has none.
- **Optional: also align the song identity.** A second checkbox, off by default under the cover
  switch: **Also align song ID, title and artists when merging**. When on, every source file
  that matched a target track also has `NETEASE_MUSIC_ID`, `TITLE`, `ARTIST` and
  `NETEASE_ARTIST_IDS` rewritten from that track in the same single rewrite. If no track matches
  uniquely, those four fields stay as they were and the result says how many were not aligned.
  With the box off only the release-level fields above change.

## IP pool: rotating egress IPs inside the app

NetEase refuses the search endpoint after a handful of anonymous requests from one IP:
HTTP 200 with `{"code":405,"msg":"操作频繁，请稍候再试"}`. The **IP pool** tab is the alternative to
waiting: import a proxy subscription you already have and the app dials its NetEase requests
(search, lyrics, song detail, album, artwork) through one of its nodes.

- **Everything is inside ncm-studio.** sing-box 1.14.11 is compiled into the binary and used as a
  library; the app's own HTTP transports dial through its outbounds directly. There is no listening
  port, no TUN, no system proxy setting and no admin right. Other programs are unaffected, and
  closing ncm-studio closes the pool with it.
- **Subscriptions**: a v2rayN-style link list (base64 or plain) with `vmess://`, `vless://`,
  `trojan://`, `ss://`, `hysteria2://` / `hy2://`, `tuic://`, or a sing-box JSON subscription
  (`outbounds`). Clash YAML is not parsed — ask that provider for a v2rayN link list instead.
  Unsupported lines are skipped and counted. The subscription URL is a credential: it is stored
  only in `<workspace>/ippool.json` and never sent back to the page.
- **Test latency / find live nodes** (also run automatically after an import): each node is probed
  through its own outbound — a real HTTPS request to NetEase for latency and reachability, plus an
  IP-echo service through the same node for the **egress IP**. A node that answers TCP but cannot
  carry traffic is dead. Several nodes behind one egress IP count as one IP: the history, the
  cooling state and the rotation key off the measured egress IP, not the node name.
- **All NetEase requests go through the pool while it is on**, and the login cookie (`MUSIC_U`) is
  stripped before anything is sent through a node. Without a session the 405 is a statement about
  the egress IP, which is exactly what can be rotated.
- **On a rate-limit answer** (`{"code":405}` / `406`, or HTTP 429) the egress IP is marked cooling
  for five minutes (every node sharing that IP too), and the same request is retried on the next
  alive IP, lowest latency first. A node that is alive and not refused is kept until it is refused.
  Every attempt is visible in **Egress IPs used**: requests served, how many times it was refused,
  and the cooldown while one is active.
- **When the pool is exhausted** (every IP cooling or dead): with **Refetch the subscription when
  used up** ticked, the subscription is pulled again, new nodes are probed and the request
  continues on a new IP. **Max refetches per batch** limits this to 3 / 5 / 10, or choose
  **Unlimited**. With the box unticked nothing is fetched. Unlimited stops by itself after three
  consecutive pulls that bring no new egress IP, and pauses for a minute — pulling a fixed
  subscription more cannot conjure new IPs.
- Settings, nodes and IP history live in `<workspace>/ippool.json` (0600; it holds credentials —
  do not share the file). **Delete subscription** removes the link, nodes and history and turns
  the pool off. The checkbox turns the pool off without deleting anything: NetEase requests then
  go direct again under the normal login setting.

Limits, stated plainly: this rotates **egress IPs**. It does nothing for limits tied to an account,
and a provider whose nodes all share one IP (or whose IPs are already refused) cannot help. Those
cases show up in the list as dead / cooling IPs, never as a silent fallback to direct.

## Slow storage: USB drives / external disks / memory cards

Decryption itself is fast (a three-hundred-megabyte track costs a second or two of CPU); when it is
slow, it is almost always slow at **writing to disk**. USB sticks and memory cards share one property:
**streaming one contiguous run of data is fast, but making them serve several at once is hopeless** —
a flash controller can only pick one free erase block to modify at a time, so when several streams are
interleaved it has to keep moving the same block around (read it out, modify it, erase it, write it
back), and throughput drops to a few percent of normal.

That makes "files decoded at once" a **counterproductive** setting on slow storage. On the same 58 GB
FAT32 USB stick, with the same program and the same batch of roughly three-hundred-megabyte tracks,
measured (2026-12):

| Scenario | Speed | Time for one 300 MB track |
| --- | --- | --- |
| One at a time (`-workers 1`) | **12–14.5 MB/s** | 20–25 s |
| Three at once (`-workers 3`, the default) | **0.3 MB/s** each, 1.4 MB/s combined | fifteen minutes or more, and often stalls |

In the three-at-once case, 6 min 20 s wrote only 526 MB, while the process used almost no CPU (4
seconds of CPU time in 14 minutes) — it was all spent waiting for `write` to return. Worse, **while a
single `write` is blocked, "Stop" waits for it to return before it takes effect**, so it looks like a
freeze.

**What to do**: when the output directory is on a USB stick / external disk / memory card, set "files
decoded at once" to **1**. For 11.7 GB of output that is about fifteen minutes one at a time, against
over two hours with three streams. Writing to a built-in NVMe/SATA disk or a solid-state USB drive
needs no such care — there the three streams keep the CPU busy rather than the disk.

Two more notes about slow disks and interrupted runs:

- A `<name>.part` left behind by an interruption (a stop, closing the program, a power cut) is a
  temporary file and the next run of the same track takes it over directly; and if that name cannot be
  freed because the system still holds it (the handle was not released at interruption time, and
  Explorer or an antivirus may be holding it too), from v1.7.4 on it writes under a timestamped
  temporary name instead, so a leftover file that cannot be deleted never makes a track fail forever.
- To find out in advance whether some disk is slow: copy a few-hundred-megabyte file onto it once and
  look at the real speed. A USB stick writing at around 10 MB/s is normal; writing at 1 MB/s or below
  is usually the concurrent-flash thrash described above (or a failing drive).

## Notes

- It binds `127.0.0.1` by default, has no login and no multi-user support — it is a local tool for
  personal use.
- The core only decrypts and uploads nothing; apart from the lyrics and cover endpoints it makes no
  network requests.
- Output files are written as `.part` and then renamed, so an interruption never leaves a
  seemingly complete but broken file behind.
- Replacing a cover also writes `.part` first and then renames, so a power cut cannot destroy the
  original file either.
- A higher "files decoded at once" is faster, but each stream costs a decryption buffer, a file
  handle and a share of the CPU; 2–4 is plenty on a phone, and beyond that it mostly heats the phone
  up rather than going faster. Changes take effect immediately, no restart needed.
  **Exception: on slow storage such as a USB stick or memory card, set it to 1** — several streams
  writing to the same flash at once drags throughput down to less than a tenth; see "Slow storage"
  above.
