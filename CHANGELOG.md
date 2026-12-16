# Changelog

All notable changes to TideFTP. The format follows
[Keep a Changelog](https://keepachangelog.com/); versions follow
[Semantic Versioning](https://semver.org/). Pre-1.0, minor bumps carry
feature batches and may change behaviour.

## Unreleased

### Changed

- **A new connection manager.** `c` now opens one searchable list instead of a
  picker plus a form. On a terminal at least 96 columns wide it is two panes:
  the list on the left and, on the right, a card for the highlighted server or
  the editor while you change it (narrower terminals keep a single column).
  The panel keeps one height throughout. The most recently used server comes
  first, with a marker on the one you are connected to. `/` starts a search
  that narrows the list; while searching no letter is a command. Paste
  `sftp://user@host:22/path` (or `user@host`) to connect without saving; a
  paste starts the search by itself. `enter` connects, `→` (or `ctrl+e`) moves
  to the right pane and edits, `ctrl+←` (or `esc`) comes back to the list,
  `ctrl+n` makes a new connection, `ctrl+d` duplicates, and `ctrl+x` deletes
  after asking.
- **A calmer editor.** New connections start blank instead of copying the
  server you are on. Enter walks the fields and a "Save & connect" row (or
  `ctrl+g`) ends the form; `ctrl+s` saves and `ctrl+t` tests the connection
  without saving or touching your session. Host keys and certificate options
  sit behind an Advanced row, and a bad field is focused for you. Pickers
  change with the arrow keys and space; `h`/`j`/`k`/`l` no longer do anything
  there.
- **Import from `~/.ssh/config`.** `alt+i` in the list (shown as `⌥I` in the
  footer; `ctrl+i` can't be used because a terminal sends it as `tab`) reads
  your SSH config (honoring `Include`, `Host *` defaults and `IdentityFile`)
  and saves the hosts you tick.
- **A pill footer.** The manager's key hints are key pills with the action
  beside them, as in TideMail's compose footer: connect is tinted green, and
  esc and delete are tinted red. They are padded blocks by default, which need
  no special font; Settings → Pill ends switches to rounded Powerline caps
  (they need a Nerd Font or a Powerline-patched one). With icons off you get
  `[brackets]`.
- **Test connection, in color.** A "Test connection" row (or `ctrl+t`) tries
  the connection without saving it or touching your session, and reports in a
  green pill (`✓ Connected`, with how long it took) or a red one (`✗ Failed`,
  with the reason). A yellow pill covers a pending test or a host key that
  still needs your approval.
- **Profiles have an identity of their own.** Editing a server's host, port
  or user now edits that profile instead of creating a second one. Known
  Hosts, the FTPS verify setting and the CA file are saved with the profile
  (and honoured by `--profile` on the command line), and each profile
  remembers when it was last used. Existing profiles are upgraded the first
  time the config is saved.

### Fixed

- **Security updates.** TideFTP is now built with Go 1.26.12, which fixes known
  vulnerabilities in Go's standard library, including its TLS and certificate
  code. The SFTP library is updated too. Every change is now scanned for known
  vulnerabilities before release.
- **SFTP with an ssh agent and a passphrase-protected key (#13).** A locked
  key in `~/.ssh` stopped the connection with "is passphrase-protected" even
  when the agent held that key unlocked. The locked file is now skipped when
  an agent is running and no passphrase was typed. Key files are also offered
  along with the agent's keys; before, a running agent meant a key file was
  never tried, typed passphrase or not.
- **Typing `q` closed the connection form (#11).** Every printable key now
  goes into the field you are typing in.
- **Pasted line breaks stay out of fields.** A pasted password or host with a
  trailing newline kept that newline, which made the login fail. Pasting into
  the connection editor, rename/new-folder prompts, filter, command palette and
  help search now drops control characters.
- **A stored password could land in the wrong profile's form.** A slow keyring
  reply for one profile could fill in the form opened next. Replies are now
  matched to the form that asked.
- **Deleting a profile no longer forgets a shared password.** Two profiles for
  the same account share one keyring entry; it is kept until the last one goes.

- **SFTP password auth is remembered (#6).** A saved SFTP profile set to
  password auth no longer reopens as agent/key. Connecting to it from the
  server list uses the password stored in the keyring, or asks for one.
  Thanks to @partrita for the report.

- **SSH security updates.** Updated `golang.org/x/crypto` to v0.56.0 to
  fix two SSH channel deadlocks that could cause denial of service
  (GO-2026-6354 and GO-2026-6355).

- **Saved SFTP identity files (#10).** Profiles now retain the private-key
  path when saved, reopened, or connected from the server list or CLI.

- **Large directory trees (#4).** Queuing a big folder no longer dies with
  `scan …: context deadline exceeded`. The whole-scan 60s limit is gone; each
  directory listing gets its own timeout and three tries, and a folder that
  still will not list is skipped and reported instead of aborting the scan.
  The silent 5000-file cap is now 100000. Transfers that fail before any data
  moves (stale connection, `421`/`425`) are retried automatically.

- **No silent overwrites when a destination folder won't list.** A folder
  that exists but could not be listed (a timeout, a dropped connection) was
  treated as empty, so every file headed there was queued as new and
  overwrote what was already there, ignoring "If file exists". Those files are
  now held back and reported. Mirror fails its scan instead of planning the
  overwrite. Folders that simply do not exist yet still count as empty.

- **Mirror handles large trees.** The mirror scan and prune no longer share
  one 60s budget (the same limit #4 removed from folder transfers); each
  listing and each deletion gets its own timeout.

- **Interrupted transfers stay with their server.** After a dropped
  connection, connecting to a *different* server no longer offers to resume
  or restart the interrupted transfers there, and `R` refuses to retry a
  transfer queued on another server. They resume when you reconnect to their
  own server.

- **FTP edits cannot truncate a file.** If an FTP download for `e` (edit)
  broke partway, the partial file opened as if complete, and saving it
  wrote the shortened copy back over the original. The server's abort reply
  is now checked.

- **`sync -L --delete` never deletes through a destination link.** With
  `--dereference`, a symlinked directory at the destination that the source
  did not have had its target's contents deleted, outside the tree being
  synced. The link itself is now removed instead, as rsync does.

- **Self-update on slow connections.** The release download no longer shares
  the update check's 15s timeout, which failed any connection slower than
  about 3 Mbit/s, and a failed download no longer leaves a temp folder behind.

### Added

- **Fuzzy filter.** `/` now matches fuzzily: `qrf` finds
  `quarterly_report_final.xlsx`, and `app css` (several words, any order)
  needs every word to match. Results are ranked best first (prefix and
  word-start hits ahead of scattered ones), the cursor lands on the top
  match so `enter` opens it, and the matched letters are underlined. A query
  with `*`, `?` or `[` is still a glob and keeps the listing's sort order.
- **Scrolling in the panes.** The mouse wheel or trackpad scrolls the pane
  under the pointer (and the Log or transfer rows in the bottom pane), moving
  the cursor only when it would leave the screen. `home`/`g` and `end`/`G`
  jump to the first and last row, `ctrl+u`/`ctrl+d` move half a page, and
  `pgup`/`pgdown` now move a full page instead of 10 rows. Right and middle
  clicks no longer move the cursor.
- **Desktop notification when the queue finishes.** Settings → *Notify when
  done* (off by default; `notify_on_complete` in `config.toml`) pops a
  notification once the last transfer ends, with the file count, the total
  size and how many failed. It waits for a folder scan and for checksum
  verification to finish, and stays quiet for a batch you canceled. It uses
  `osascript` on macOS and `notify-send` on Linux; if the tool is missing the
  row says so and the reason is written to the Log tab.
- **Settings redesigned, TideMail style.** Settings (`,`) is now two panes: the
  sections (Display, Transfers, Connection, General, Updates) on the left and
  the rows of the highlighted one on the right. The focused row gets a rail
  and a brighter label instead of a filled bar, toggles read `● on` / `○ off`,
  and a quiet line under each row says what it does. `↑↓` pick a section,
  `→` or `enter` steps in, `→`/`space` change a row (and `-` changes it back),
  `←` or `esc` steps back out to the sections (and `esc` closes from there). Rows still apply and save as you change them, and the
  panes scroll on short terminals instead of running off the screen.

- **Changelog in Settings.** Settings → Updates → Changelog (also in the
  command palette) shows these release notes inside the app, bundled with
  the build so they match the version you are running and work offline.

- **"If file exists" setting** (`conflict_policy`). Pick a default conflict
  policy once; with one set, a folder download starts immediately and files
  are queued as the scan discovers them, FileZilla-style. Default is `ask`.

- **Non-interactive CLI.** The `tideftp` binary now runs one command and
  exits — `ls`, `get`, `put`, `rm`, `mkdir`, `mv` — for shell scripts, CI and
  cron, in addition to the interactive app. A command takes the usual
  connection flags or `--profile NAME`, prints results to stdout and progress
  to stderr, and exits `0`/`1`/`2` (success / operation failed / usage or
  connection error). Recursive `get -r`/`put -r` and `rm -r` walk a tree;
  `--force` overwrites and `--resume` continues a partial download. Host keys
  are strict by default (`--host-key-policy off` opts out), and passwords stay
  out of argv — `TIDEFTP_SFTP_PASSWORD`/`TIDEFTP_FTP_PASSWORD` or a profile's
  keyring entry. The connection plumbing is shared with the TUI through new
  `internal/connect`, and `vfs.FS` gained `Stat` for existence and size.

- **Scripting basics for the CLI.** `ls --json`, plus new `stat` and `exists`
  (`-f`/`-d`; silent, exit `0` or `5`) commands. Remote wildcards in the last
  path component for `ls`, `stat`, `get` and `rm` (a pattern that matches
  nothing is a not-found error, not a silent success), and several sources for
  `get`/`put` with the last operand as the destination directory. Exit codes
  now distinguish usage (`2`), connection (`3`), authentication (`4`) and not
  found (`5`) from a generic failure (`1`). New `--password-stdin`,
  `--retries N` (connect only, 1s/2s/4s backoff) and `--timeout`. `put`
  uploads to `NAME.part` and renames on success (`--no-part` opts out).

- **`tideftp sync SRC DST`.** One-way mirror between a local directory and a
  server, or between two servers, using `PROFILE:/path` / `:/path` locations.
  Size/mtime comparison (or `--checksum` / `--size-only`), `--dry-run`,
  opt-in `--delete` (run only after all copies succeed, and guarded against an
  empty source), include/exclude globs, size and age limits, `--transfers N`
  parallel workers, atomic `.part` files, mtime stamping on download and
  `--resume`. `fakefs.Rename` now carries file bodies with it.

- **Batch scripts and an interactive shell.** `tideftp script [-c CMDS|FILE]`
  runs many commands over one connection (with `cd`/`lcd`/`pwd`/`exit`,
  quoting, comments, `-k` keep-going and `-x` echo), and `tideftp shell` is
  the same interactively. New commands: `cat`, `du`, `find`, `tree`, `chmod`
  (octal or symbolic, `-R`), and `mirror` as an alias for `sync`.

- **lftp-parity scripting.** The CLI now covers what lftp does for
  FTP/FTPS/SFTP automation:
  - `--bwlimit` (new `transfer.Limiter`, shared across parallel files; also
    `set net:limit-rate`).
  - Auto-reconnect with resume: `--retries N` redials with backoff and
    continues a half-moved file from where it stopped, for uploads and
    downloads; `get -c`/`reget`, `put -c`/`reput` and `sync --resume` continue
    a partial file from an earlier run.
  - `mirror` with lftp's arguments and short options (`-R`, `-x`/`-X`, `-n`,
    `-e`, `-c`, `-P`, `-L`, `-p`, `-r`) on the same engine as `sync`, plus
    `--only-newer`, `--only-missing`, regex filters, `--newer-than`,
    `--no-empty-dirs`, `--verify`, `--max-errors`, `--delete-first`,
    `--on-change`, `--log`; uploads preserve mtime and permissions
    (`vfs.MtimeSetter`; MFMT over FTP when the server has it).
  - Script language: `set`, `alias`, `source`, `echo`, `!cmd`, `help CMD`,
    `open`/`close` (switch servers mid-script), an rc file, and background
    jobs (`cmd &`, `queue`, `jobs`, `wait`, `kill`, `exit kill`); `mirror` and
    `sync` run on the script's connection.
  - `pget -n N` and `sync --use-pget-n N` (ranged downloads: `Request.Length`
    and `NoTruncate`), `mget`/`mput`/`mrm`, `-O DIR`, `rmdir`, `ln -s`,
    `readlink` (`vfs.Symlinker`; SFTP only).
  - New `internal/testserver` runs real in-process SFTP and FTP servers, and
    `internal/cli/e2e_test.go` drives every feature over both — including
    dropping the connection mid-transfer.
  - `--progress` on `get`/`put`: percent, size, speed and ETA (opt-in).
  - A detailed scripting guide, `docs/scripting.md` (recipes, cron/CI,
    exit codes, JSON, troubleshooting), linked from the README.
  - Fixed in the same pass: `ln -s -f TARGET LINK` where LINK is an existing
    symlink to a directory created the new link *inside* the old target instead
    of replacing it, so repointing a `current` release link did nothing.
  - `sync` no longer accepts `-r` (it meant "don't recurse", the opposite of
    `get`/`put`/`rm -r`); that short form remains only on lftp-style `mirror`,
    and `--no-recursion` works on both.
  - Behaviour change: `sync` with filters now creates empty source directories
    (lftp parity); pass `--no-empty-dirs` for the old behaviour.

- **About screen.** Press `A` (or pick *About TideFTP* in the command palette)
  for an animated modal: the terminal-window mark with rolling waves, a
  shimmering TIDEFTP wordmark, the version, commit and build date, a note from
  the author, and the source link. It takes the active theme's colours, shrinks
  to a mini logo in short terminals, stops animating on its own after about 40
  seconds (any key resumes), and shows a still image when
  `TIDEFTP_REDUCE_MOTION` is set. Lives in `internal/about`; preview it alone
  with `go run ./cmd/about-preview`.

- **Live transfer visibility.** Queue is now the one operational transfer
  view: it contains both waiting and in-flight rows, with a pinned aggregate
  bytes-and-percent meter whenever files are moving. The redundant Active tab
  is gone, so the transfer shortcuts are `1` Queue, `2` Failed, `3` History,
  `4` Log, and `5` Stats. Per-transfer meters use compact segmented cells
  instead of the old bracketed ASCII bars, with an ASCII fallback for limited
  terminals. Recursive transfer and delete scans now open a live preparation
  modal with file, folder, byte, and current-path counts while the confirmation
  is being built; `Esc` cancels safely before anything is queued or removed.

- **Flaky-connection recovery.** The connection summary now says when
  TideFTP is reconnecting and which retry is next. Automatic reconnect now
  tries for roughly nine minutes rather than giving up after one. Interrupted
  transfers are checked after reconnecting: a missing destination, or a
  partial destination that matches its source byte-for-byte (up to 16 MB), is
  safe to resume, while larger, mismatched, full, or unreachable destinations
  stay in Failed. A review panel then groups the batch into verified partials,
  missing destinations, mismatched/full, and unreachable, so `enter` resumes
  the safe ones, `r` restarts the mismatched from zero, `s` skips them, and
  `↓` inspects the individual Failed rows. Recovery is a setting of its own —
  `recover_interrupted_transfers = false` reconnects without restarting work.

- **Connectivity checks.** When transfers fail back to back, TideFTP now
  spends one cheap reachability probe — a short TCP dial plus a local-network
  check — before firing the rest of the queue at the link. If the machine has
  no network or the server cannot be reached, the queue is paused with a
  banner naming the problem and re-checks on a backoff, resuming the queue when
  the link returns. A new **Connectivity check** setting (on by default) turns
  it off. SFTP connections also send keepalives now, so a silently dead TCP
  path is noticed instead of lingering as a live session.

- **Transfer Lab.** `tideftp --transfer-lab` uses only the demo adapter and
  exposes deterministic tiny-file, large-file, mixed-batch, and injected-drop
  scenarios from the Command Palette. It is a developer tool for exercising
  Queue, reconnect, recovery, and failure UI without contacting a server or
  writing transfer data.

- **Bookmarks.** `B` bookmarks the focused pane's current directory and `b`
  opens a picker to jump back to one, so the directories a session actually
  lives in are two keys away instead of a walk down the tree every time. A
  profile's `start_path` already covered one such directory, but only one, and
  only by reconnecting.

  Remote bookmarks belong to the **saved server profile** they were taken on,
  not to the app: `/var/www` names something different on every host, and a
  list that followed you between them would be a way to land in the wrong
  place on a machine where that matters. The consequence is that a connection
  with no saved profile — one dialled straight from the command line — has
  nowhere to keep them, and `B` says so rather than quietly creating a saved
  server the user never asked for. Local bookmarks are global for the
  mirror-image reason: the local pane is not a property of whichever server
  you happened to dial.

  `B` is a toggle, so the same key takes a directory off the list, and it
  works inside the picker too (`shift+b`) — building a list up is one key
  repeated rather than a close-navigate-reopen cycle. `dd` in the picker
  removes the highlighted entry, matching the server list's two-press
  confirmation. A bookmark is just a path, so there is no name to invent or
  keep in step with a directory that moved, and jumping to one that has since
  gone leaves the pane where it was and reports the error. They persist as
  `bookmarks` under each `[[profiles]]` table and `local_bookmarks` at the top
  level of `config.toml`.

- **Implicit FTPS (`ftps-implicit`).** A fourth protocol alongside
  `sftp`/`ftp`/`ftps`, for servers that expect the TLS handshake before any
  FTP command rather than an `AUTH TLS` upgrade — the older port-990 flavour
  that plenty of long-lived FTPS deployments still speak. It is a separate
  protocol rather than a flag on `ftps` because a server offers one or the
  other on a given port and there is nothing to negotiate: an implicit server
  sends no greeting until it has a `ClientHello`, so an explicit client cannot
  detect it, only hang. Available from `--protocol ftps-implicit` and the
  connect form's protocol picker, and it shares every TLS setting with
  explicit FTPS — `--ftps-ca`, `--ftps-insecure`, `--ftps-allow-tls13`, and
  the form's Verify and CA fields.

- **In-app updates.** TideFTP now checks GitHub for a newer release at launch
  and can install it itself: `U` (or Settings → *Updates*) downloads the
  release archive, verifies it against the release's `SHA256SUMS`, replaces
  the binary, and restarts into it. Downloads are accepted only from
  `github.com`, and an archive with a missing or mismatched checksum is
  refused. Installing while transfers are running warns first and asks again,
  rather than refusing — it is your call. `i` ignores a version until the next
  release. This is TideFTP's first outbound request to anything other than the
  server you connect to; it is one call to `api.github.com` per launch and is
  switched off with `check_on_startup = false` under `[updates]`, or in
  Settings. A build that is not a tagged release never checks.

- **`match-omarchy` theme.** For [Omarchy](https://omarchy.org) users, a theme
  that follows the current Omarchy desktop theme: it reads the live palette
  (via `omarchy-theme-color`, falling back to
  `~/.local/state/omarchy/current/theme/colors.toml`), remaps it, and
  contrast-corrects it so file and transfer rows stay readable whatever palette
  Omarchy is on. Works for light and dark Omarchy themes and repaints within a
  couple of seconds when you switch your desktop theme. Falls back to
  `tide-night` when Omarchy isn't installed. Pick it with `t` or in Settings.

- **Recursive delete is a visible, cancellable job.** Deleting a folder with
  thousands of files used to set the status line to "delete..." and then say
  nothing until the whole tree was gone — no count, no current path, no way to
  stop. It now counts the selection before asking, so the prompt reads "Delete
  4000 file(s) in 80 folder(s)?" instead of leaving "and their contents" to
  cover any number, and past a cap it says "at least N" rather than stalling on
  a slow scan. The delete then streams: a progress row is pinned above the
  bottom pane's tabs — visible whichever tab is open — with a running count, the
  path being removed, a spinner that keeps moving through a server stall, and
  `x` to cancel. Every removed path is written to the Log tab.

  Two long-standing faults in the same path went with it. The whole recursive
  walk shared **one 60-second deadline**, so a large tree aborted partway
  through and reported "context deadline exceeded" against a folder it had
  half-emptied; each listing and each removal now carries its own deadline and
  the walk as a whole carries none. And a **single unremovable file abandoned
  every item after it** — one permission-denied file in one subdirectory left
  the rest of the tree untouched; a failed removal is now counted and the walk
  continues, the way the mirror's prune already worked, with the count of
  failures and the first error reported at the end.

### Changed

- **The Stats graph is one green instrument panel now.** The plot box carries a
  backdrop fading from a dark green at the top to black at the bottom, and the
  line is drawn in a single bright green over it. Previously each column was
  tinted along a blue-to-pink ramp by its own height — a second channel
  carrying exactly what the line's height already said, and at odds with the
  tab's stated black-on-green palette. The tint is now a fixed vertical
  reference instead: a line rising into the green is a line running fast.

  The backdrop's top is deliberately very dark, because it sits behind the
  brightest and most interesting part of the graph — the peaks are where the
  line has the least contrast to work with. A test holds every row to at least
  7:1 against the line so nobody lightens it until the peaks wash out.

- **The Stats graph now samples for as long as the connection lasts**, rather
  than only while its tab is on screen, and samples four times a second
  instead of once. Switching to the queue while a transfer ran and then
  switching back used to show an empty graph starting from the moment you
  returned — the stretch worth looking at was exactly the stretch it threw
  away. The history belongs to the connection now: it survives every tab
  switch, and a disconnect is what clears it and stops the sampler.

  Each reading now measures across a one-second window rather than between
  two consecutive ticks, which is what makes sampling that fast meaningful. A
  running transfer only updates its byte count every 200 ms, so a reading
  taken between two ticks depended on how many of those updates happened to
  land in that particular tick — and at any tick interval that is not an exact
  multiple of the reporting interval, the two beat against each other. At
  250 ms against 200 ms a perfectly constant transfer read 0.8×, 0.8×, 0.8×,
  1.6×, forever. The graph scaled itself to a 1.6× that was pure artifact and
  drew the real rate as a flat band two thirds up the box, with no peaks at
  all. Measuring across several reports averages that beat out.

  The graph's ceiling also comes from a bounded lookback now rather than the
  whole history, and from the smoothed curve that actually gets drawn rather
  than the raw maximum. With sampling running for the life of the connection,
  a ceiling anchored to all of history let one early spike flatten every later
  transfer into the bottom row.

- **`Tab` now toggles between the local and remote panes** instead of cycling
  through the transfer pane as a third stop. The two file panes are what a
  session is spent moving between, and passing through the queue on the way
  back cost a keystroke every time. `Shift+Tab` does the same thing, since
  with two panes there is no forwards or backwards.

  The transfer pane is still focusable, so nothing it owns became
  unreachable: `1`-`5` now take focus there along with selecting a tab, a
  mouse click still works, and `R` goes there by itself. Pressed from a file
  pane, `R` moves focus to the transfer pane, switches to the Failed tab when
  the current one holds no failures, and retries the first failure it finds —
  where it used to just report "select a failed transfer to retry". Pressed
  while already on a failed row it retries that row, so repeated presses do
  not snap back to the top.

- **Settings are grouped into sections.** The settings overlay now labels its
  rows Appearance, Transfer performance, Workflow, Reliability, and Updates,
  so the handful that bear on a flaky connection or the queue read as a group
  instead of one flat list.

### Fixed

- **A failed FTP login no longer looks like a domain was appended to the
  username** (issue #3). The error read `login jan@mydomain.com:21: 530 …`,
  which made `jan` appear to have been sent as `jan@mydomain.com`. The
  username has always been sent exactly as typed; the message now reads
  `login as "jan" on mydomain.com:21: 530 …`, and a test pins that the server
  receives the entered name verbatim.

- **Every FTP and FTPS connection dropped the instant it opened**, reporting
  "operation was canceled". Taking over the control dial to bound the greeting
  (see the implicit FTPS entry above) meant handing jlaffaye/ftp a dial
  function — and it reuses that function for every *data* connection too, not
  just the control connection it was written for. So each data connection was
  opened with the connect context, which the UI cancels as soon as the dial
  returns, since it is there to bound connecting and nothing more. The first
  listing after connect needed a data connection and failed immediately.

  Data connections now dial on their own terms: no connect context, and no
  socket deadline. Both mattered — the deadline is an absolute time chosen at
  dial, so a transfer still running when it passed would have been cut off
  mid-stream on a connection the pool considered healthy. Supplying a dial
  function also stopped the library from wrapping data connections in TLS
  itself, so that moved with them; without it an explicit-FTPS data channel
  would have gone out in the clear after `PROT P`.

- **Explicit FTPS defaulted to port 990, which cannot work.** A `ftps` target
  with no port dialled 990 — implicit FTPS's port — while the client only ever
  spoke explicit FTPS (`AUTH TLS`). That put an upgrade-in-place client in
  front of a server waiting for a `ClientHello`, so the connection could not
  succeed by any route. Explicit FTPS now defaults to 21, where it belongs;
  990 is the default for the new `ftps-implicit`. A profile that had worked
  around this by pinning port 990 explicitly should now use the
  `ftps-implicit` protocol instead.

- **A dial could hang forever on a server that went quiet.** `ftp.Dial` reads
  the server's greeting with no deadline — the dial timeout bounds only the
  TCP connect — so a server that accepted the connection and then said nothing
  left the connect spinning with no way out but killing the app. The control
  connection is now opened with a deadline that covers the greeting too, so
  this fails with a timeout the UI can report. It is what the port bug above
  produced, but it applies to plain FTP just as much.

- **An open pane filter could quietly swallow command keys.** A filter input is
  a live text field, so printable keys belong to it — but `ctrl+k` was dropped
  silently too, leaving the command palette unreachable at exactly the moment
  it was the way out. And a dropped connection could leave a filter input open
  across a reconnect, so it kept capturing every key after the session came
  back. `ctrl+k` now always opens the palette, and a disconnect closes any
  live filter input while keeping the query it had narrowed to.

- **The Stats graph could miss a short burst entirely.** A batch of small files
  that finished before the first sample had no earlier reading to compare
  against, so the graph drew nothing for work that had actually moved. Sampling
  is seeded when the connection opens and now also takes a reading as each
  transfer completes.

## v0.2.0

The first release with real networking. `v0.1.0` was the UI shell over a
simulated adapter; this is the working client.

### Added

- **Real protocol adapters** — SFTP, FTP and FTPS over one set of
  interfaces, with a connection lifecycle around the seams. Directory
  listing and the transfer engine are asynchronous and error-returning.
- **Connect flow** — an editable connect form, saved connection profiles,
  per-attempt protocol choice, SFTP identity / `known_hosts` / FTPS-CA
  fields, and opt-in password storage in the OS keyring.
- **SFTP host keys** — checked against `known_hosts` by default, with an
  explicit trust-once / trust-and-remember prompt for an unknown host and a
  per-profile `ask` / `strict` / `off` policy. Encrypted keys accept a
  passphrase.
- **Transfer queue** — adjustable parallelism (`+`/`-`), per-row cancel,
  retry, and queue aging into a History tab; live per-file and overall
  throughput and ETA.
- **Recursive folder transfers** with a pre-flight confirm summary.
- **Conflict policies** — overwrite / overwrite-if-newer / -if-different-size
  / resume / rename / skip, resolved one file at a time or applied to the
  whole batch, with an optional remember-for-session.
- **Directory mirror** (`M`) — walks both trees, queues only what's missing
  or differs by size or a newer mtime, shows a new / updated / unchanged
  plan, and offers opt-in prune of destination extras.
- **Post-transfer verify** (`verify_checksums`, off by default) — re-reads
  both ends and compares SHA-256.
- **Auto-reconnect** (`auto_reconnect`, on by default) — redials after an
  unrequested drop with 2/4/8/15/30 s backoff and returns to the directory
  you were in.
- **Edit in place** (`e`) — checks a file out to a temp copy, opens
  `$EDITOR`, writes it back on change. Editor resolved from Settings or
  `config.toml`.
- **Streaming preview** (`v`) — the first 128 KB as syntax-highlighted text
  or a hexdump (`x` toggles), never downloading the whole file.
- **Filter** (`/`) — narrow a pane's listing live by glob or substring, per
  pane.
- **Sort** (`s` / `S`) — cycle name / size / date / type and reverse, per
  pane, persisted as the startup default.
- **chmod** (`m`) — octal-mode prompt for the selection; local and SFTP.
- **File operations** — new folder, rename (refuses an existing target, with
  a confirm-and-overwrite path), and delete, which now removes a non-empty
  directory and its contents.
- **Copy paths** (`y`) — OSC 52 over SSH so paths reach *your* clipboard.
- **Command palette** (`Ctrl+K`) and a **settings overlay** (`,`).
- **Stats tab** — a real-time throughput graph.
- Config persistence in `config.toml` under the XDG paths.
- `←` / `→` (and `h` / `l`) move focus between the local and remote panes.

### Changed

- The panes re-list themselves when the transfer queue drains, so files a
  batch just moved appear without navigating away and back.
- The mirror scan never lists a destination subtree it already knows is
  absent — one `LIST` instead of one per missing folder, which kept FTP
  scans from hanging.
- `backspace` is now the only "parent directory" key (`h` moved to
  pane-focus).

### Fixed

- A pooled FTP control-connection leak, and a non-recursive `mkdir`.
- Reconnect no longer strands in-flight transfers or freezes their progress.
- Config persistence no longer blocks the UI goroutine.
- Mouse hit-testing, pane scrolling, and stale selections after a refresh.

## v0.1.0

First tagged release — the UI shell, built against a fake remote adapter
with no real networking.

- FileZilla-style two-over-one layout: local pane, remote pane, wide
  transfer pane.
- `tide-night` default theme and a live theme picker.
- Connect, help, conflict, and theme overlays.
- Transfer queue with Queue / Active / Failed / History / Log tabs, live
  scrolling, and `tail -f`-style auto-follow.
- Selection highlighting, an icon toggle with ASCII fallback, coloured
  file and transfer rows.
- Shift-arrow pane resizing; keyboard and basic mouse navigation.
