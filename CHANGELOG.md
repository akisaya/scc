# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and this project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.18.0] - 2026-12-09

### Added

- `scc mv` moves files between local storage and S3, or inside one account.
  Each file is copied as `cp` would, then its source is deleted; folder
  placeholders move last, and a local move removes the directories it
  emptied.
- `scc stat` shows what HEAD reports about an object: size, time, ETag,
  Content-Type, storage class, version and user metadata.
- `scc du` totals the size and number of objects under a directory, prefix or
  bucket, reading the listing page by page; `-d N` adds a line per directory
  down to N levels.
- `cp`, `get`, `put` and `mv` take `-j N`, the number of files transferred at
  once (default 4).
- Files over 64 MiB are uploaded in parts, four at a time, so files over 5 GiB
  can be uploaded to AWS at all. A failed or interrupted upload aborts itself,
  also after Ctrl-C. Objects over 5 GiB are copied in ranges with
  UploadPartCopy, keeping their headers and metadata; this covers renaming
  them in the web UI too.

### Changed

- Directory transfers run four files at a time, so their `src -> dst` lines
  come in the order the files finish; `-j 1` restores one at a time. After a
  failure no new file starts, the ones in flight finish, and every failure is
  reported.
- A copy or move inside one bucket whose destination keys include source keys
  (`cp -r a a/b` with files already in `a/b/`) is refused: with several files
  in flight, such a key could be replaced before it was copied.
- Web uploads go on to S3 as they arrive instead of being written to a
  temporary file first, so the server needs no disk space for them and the
  wait after the progress bar fills is short.

## [0.17.0] - 2026-12-09

### Security

- The web UI sends `X-Frame-Options: SAMEORIGIN`. Without it, any site could
  frame the UI and steer a click onto delete and then onto the confirmation
  (clickjacking); the Host check does not help there, since the framed page
  is loaded from 127.0.0.1.
- `listen` and `token` in the configuration resolve `env:NAME` like every
  other value, as the docs said. `token: env:SCC_TOKEN` used to set the
  literal, guessable token "env:SCC_TOKEN" (and so also switched the Host
  check off). A token variable that is set but empty is an error.
- Without a token, `*.localhost` host names are no longer accepted, only
  `localhost` itself: not every browser resolves those names on its own.
- A `?token=` holding `;` or a bad escape is redacted from the log too.

### Fixed

- Web: select-all while a folder was loading picked up the rows of the folder
  being left, and the batch delete then removed those. The selection now only
  holds keys of the listing on screen, and select-all waits for the listing.
- Web: uploads of more than 200 new files check every target for an existing
  object, 200 per request, instead of overwriting files past the first 200;
  a "检查同名文件" card shows while they are checked, and the server runs the
  checks eight at a time.
- `get -r` on macOS and Windows reports keys that differ only in case
  (`A.txt`, `a.txt`) as a conflict before downloading, instead of letting one
  file silently replace the other.
- `cp -r` of a directory onto itself is a usage error, like the single-object
  case.
- `rm -r` and the web folder delete give the permission hint again when the
  service refuses some objects; 0.16.0 lost it.
- Web: error headlines no longer take a cause from a file name: a refused
  upload of `timeout.log` is not "endpoint 没有响应".
- Web: saving an account whose default bucket is `env:B` opens the resolved
  bucket.
- Web: an upload, delete, rename or new folder that finishes after the user
  moved elsewhere no longer reloads the folder they moved to, which dropped
  their selection and every page after the first.
- Web: sorting or filtering while a folder loads waits for the listing
  instead of showing it as empty; 加载更多 keeps keyboard focus; a failed text
  preview shows the server's reason.
- Web API: `limit` above 1000 is capped at 1000 instead of falling back to 200.
- `scc account use acct://` with the bucket left out is a usage error instead
  of clearing the default bucket; clearing is `acct:` or `--clear`.
- install.sh only warns that another copy takes precedence when one does.

### Changed

- A failed multi-file transfer names the object it stopped at and how many
  files it did not get to.
- A directory without `-r` exits with status 1 for `rm` and `put` too, as
  `get` and `cp` already did, and an account without a default bucket gets the
  same message and status from every command: both depend on what is stored,
  not on the command line.
- Upload progress over plain http measures its speed from the actual send,
  not from the signing pass that reads the file first.

## [0.16.0] - 2026-12-09

### Security

- `scc web` without a token now only answers requests whose Host is an IP
  address, `localhost` (or `*.localhost`) or the listen host. A web page could
  otherwise point its own domain at 127.0.0.1 (DNS rebinding) and drive the
  API: list, download and delete objects, or replace an account's keys.
- Every object served from `/raw/` gets `Content-Security-Policy: sandbox`
  unless it is a PDF with a well-formed type. The sandbox used to apply only to
  five listed types, so an object stored as `text/html; x` or `*/*+xml` ran
  script on the scc origin when previewed. A type that does not parse is sent
  as `application/octet-stream`.
- `-addr :8080` (all interfaces) no longer counts as local, so starting
  without a token prints the exposure warning.
- The token is compared in constant time and a `?token=` is redacted in the
  request log.

### Fixed

- Web: uploads, batch deletes, renames and new folders keep the account,
  bucket and folder they started in. Navigating while one ran sent the rest
  of its requests to the new location, deleting same-named keys from another
  bucket or uploading into another folder without the overwrite check. Row
  buttons of a listing still on screen while the next one loads act on the
  rows' own location.
- Web: keys are sent as one encoded path component. Keys with an empty, `.` or
  `..` segment (`a//b.txt`, `/x/`) were cleaned by the server and redirected
  to another key, so deleting `a//b.txt` deleted `a/b.txt`. Such folders also
  keep their place in the URL hash now.
- Web: a recursive `DELETE …?recursive=1` on `docs` removes the directory
  `docs/`, never `docs-old/` or `docs.txt`; and a folder delete in which the
  service refused some objects reports an error instead of success.
- Web: the overwrite check works for credentials without ListBucket (S3 then
  answers HEAD on a missing key with 403) and asks before going ahead when
  the check itself fails, instead of overwriting silently.
- Web: after jumping to a partial prefix with Enter, uploads and new folders
  go into its folder instead of being glued to the prefix (`photosa.jpg`).
- Web: `/api/accounts` resolves `env:` references, so a default bucket of
  `env:B` no longer opens a bucket literally named `env:B`.
- `mb` works outside us-east-1 on AWS: when the service asks for a location
  constraint, the request is repeated with the account's region.
- `ls -n N` above 1000 printed at most 1000 entries (S3's page size) while
  saying it showed N; it now pages until it has N, and the footer counts the
  entries printed.
- `hint:` lines come from the error's type and the service's error code only.
  A path holding "timeout" or "certificate" used to get a network or TLS hint.
- Server-side copies escape every reserved character in the source key, so a
  `+` cannot be read as a space by the service.

### Changed

- `put` and `cp` with a destination such as `minio:/docs`, where `docs/` is an
  existing directory, put the file inside it (`docs/a.txt`), as `cp` does
  locally. An object named `docs` still wins, and a new name is used as given.
  Copying an object onto itself is a usage error.
- `ls` shows modification times in local time instead of unlabelled UTC, and
  directory names line up with file names. A negative `-n` is a usage error.
- `cat` on a missing key or a directory says so like `ls` and `get` do.
- Errors from S3 are shortened to `Operation: Code: message (HTTP status,
  request ID …)`, and new hints cover invalid or taken bucket names, missing
  keys and objects too large for a single upload or copy.
- `rm` prints its summary once, on stderr; stdout stays empty.
- A transfer that fails before moving anything no longer prints a summary of
  zeros above the error.
- Saving the configuration keeps the comments of a hand-edited file, writes a
  temporary file and renames it over the old one, and follows a symlinked
  config to its target.
- `account add -default-bucket` and the web form reject a path such as
  `minio://data` where a bucket name belongs.
- Web: the progress card says when an upload has reached scc and is being
  written to S3; the token cookie lasts 30 days and is `SameSite=Lax`; a 401
  says how to pass the token.

## [0.15.0] - 2026-12-09

### Changed

- The `accounts` command is now `account`, singular like every other command
  name: `scc account add|list|rm|use`. `scc accounts …` fails as an unknown
  command; `acct` still works as the short form. The configuration file keeps
  its `accounts:` key and the web API keeps `/api/accounts`.
- Setting an account's default bucket moved under `account`:
  `scc account use <account> <bucket>` (or `scc acct use …`) sets it and
  `scc account use <account> --clear` clears it. The old path forms work
  there too: `<account>://bucket` sets, `<account>:` clears. The top-level
  `scc use` is gone, since the default bucket is part of an account's
  configuration like everything else `account` manages.
- `scc -h` and `scc help account` mention that `acct` is short for
  `account`. The short form already worked but was not documented.

## [0.14.0] - 2026-12-09

### Added

- `scc lb <account>` lists the account's buckets, one name per line, named
  after `mb` and `rb`. The default bucket does not apply.

### Removed

- `scc buckets <account>` is gone; use `scc lb <account>`, which prints the
  same output.

### Changed

- `ls` lists objects only. `ls <account>`, `ls <account>://` and, without a
  default bucket, `ls <account>:` used to list buckets under a `BUCKET` label;
  they now fail and point at `scc lb <account>`. The first two are usage errors
  (exit status 2); the third depends on the configuration (exit status 1).
  Listing buckets through `ls` gave one command two kinds of output, and
  whether `acct:` listed buckets or objects depended on the default bucket.

## [0.13.0] - 2026-12-09

### Added

- `scc ls <account>` and `scc ls <account>://` list the account's buckets
  regardless of any default bucket. Both name the account root explicitly,
  like `mb`, `rb` and `use` name a bucket with `//`. The bare account name makes
  bucket listing a first-class path instead of a special case of one config
  state; `scc buckets <account>` remains an equivalent spelling.
- When a default bucket is set, listing the account root now prints a hint for
  reaching the default bucket's contents (`<account>:/`) instead of the old
  "no default bucket" advice, which would have been wrong in that case.

### Changed

- `acct:` still resolves to the default bucket's root when one is set. To list
  buckets in that state, use the bare account name or `acct://`.

## [0.12.1] - 2026-12-09

### Fixed

- A flag that takes a value but is the last argument (`scc accounts add x
  --access-key`) now reports `flag needs an argument: --access-key` instead of
  a usage line that blamed the missing account name.
- `scc version -v` prints the version again. The `version` command was handled
  only when it was the sole argument, so a flag after it fell through to
  `unknown command "version"`.
- Account names may no longer start with `-`. `accounts add … -- -h` used to
  create an account that only a `--` terminator could reach, so `accounts rm -h`
  and `scc ls -h://…` failed with a flag error. Names already stored that way
  can still be removed with `accounts remove -- <name>`.

## [0.12.0] - 2026-12-09

### Changed

- The Web API returns each listed object as `key`, `size`, `last_modified` and
  `etag` instead of the Go field names `Key`, `Size`, `LastModified` and
  `ETag`. Every other response was already snake_case; the object listing was
  the one place where a struct's Go names leaked into the JSON. Scripts that
  read `objects[].Key` need to switch to `key`; the bundled UI was updated
  together with it.

## [0.11.0] - 2026-12-08

### Changed

- `ls` on an account without a default bucket labels the listed buckets
  `BUCKET` instead of `DIR`, and prints one line on stderr saying how to enter
  one or set a default. A bucket is not a directory, and the old output gave no
  reason for the listing being buckets. `acct:/` still means the same place as
  `acct:`: the account root, which is all there is without a default bucket.
- A single-slash path without a default bucket now says why it needs one
  before naming the two ways to proceed.

### Added

- The web interface copies an object's location: each row and the preview has
  a "复制路径" action that puts `acct://bucket/key` (a directory with its
  trailing slash) on the clipboard, ready to paste into any `scc` command.
  On a plain-http address, where the browser denies the clipboard API, the
  message shows the full path instead.

## [0.10.0] - 2026-12-07

### Changed

- Server-side copies and batch deletes use the same response limit as every
  other request again (`SCC_TIMEOUT`, default 60 seconds). For a server that
  answers only once a large copy has finished, raise `SCC_TIMEOUT`.
- The configuration file is written in place again with a plain write; the
  temporary file plus rename from 0.9.0 and the symlink handling from 0.9.2
  are gone. A new file is still created with mode 0600.

### Removed

- `accounts add -secret-key -` no longer reads the secret from standard input;
  pass the secret directly or as `env:VAR`. A `-` is now stored as is.

## [0.9.2] - 2026-12-07

### Fixed

- Ctrl-C at the hidden `secret key:` prompt of `accounts add -secret-key -`
  ends the command at once with status 130 and leaves terminal echo on. It used
  to be ignored the first time, and the second Ctrl-C exited with echo still
  disabled. Ctrl-C or SIGTERM also ends a wait for the secret on a pipe.
- The installer no longer picks an install directory that is on `PATH` but
  cannot be created, such as `/usr/local/bin` on a fresh Apple silicon Mac,
  where it stopped with `cannot create /usr/local/bin`; it moves on to the next
  candidate.
- Saving the configuration writes through a symlinked `config.yaml` (for
  example one kept in a dotfiles repository) instead of replacing the link with
  a plain file.
- `rm --log FILE` opens the file before deleting anything, so a path that
  cannot be written stops the command with nothing deleted. A regular file is
  made private before it is written; a device such as `/dev/stdout` keeps its
  mode.
- `rm` accounts for every selected object: the summary and the `--log` file
  also list objects whose request ended without an answer (`unconfirmed`, for
  example after Ctrl-C or a timeout, which may already be gone) and objects
  never sent because an earlier batch failed (`not-attempted`).
- Server-side copies and batch deletes wait up to 30 minutes for the server's
  answer (or `SCC_TIMEOUT` if longer; `0` still waits forever). Servers that
  reply only once a large `CopyObject` or a 1000-object delete has finished
  used to hit the 60-second default, and the SDK repeated the whole operation
  three times before failing.

## [0.9.1] - 2026-12-06

### Fixed

- `ls` no longer limits output or prints a truncation notice when stdout is redirected to `/dev/null`; terminal detection now checks for a real tty.
- The installer keeps its documented exit code 2 on usage errors and exits immediately on Ctrl-C, hangup or termination.
- The transfer progress line ignores terminal escape codes when measuring its width, so long labels are no longer trimmed too far.
- `rm` prints a compact summary on stderr (count, size and failed objects, capped at 20 lines) instead of every deleted path; `--log FILE` writes the full per-object list with mode 0600. Partial failures name the failed objects without claiming they were deleted.

## [0.9.0] - 2026-12-06

### Fixed

- `accounts add` on an existing account keeps every option that is not given.
  Rotating the secret key no longer resets the endpoint, region, default bucket
  or path style to their defaults.
- `env:NAME` references are resolved for every string field of an account, as
  the documentation already promised, not only for the credentials. A reference
  to an unset variable is now an error that names the field and the variable
  instead of an empty value that surfaced as `access_key/secret_key is empty`.
- Ctrl-C cancels the running command and removes the unfinished
  `.scc-download-*.part` file; the process exits with status 130. A second
  Ctrl-C exits immediately.
- The configuration file is saved atomically (temporary file plus rename) and
  always ends up mode 0600, so an interrupted write cannot leave a truncated
  file with every account in it.
- Every request gives up after waiting 60 seconds for the server to start
  answering (`SCC_TIMEOUT` changes the limit; `0` waits forever). An endpoint
  that accepted the connection but never replied used to hang the command.
- `ls` prints its truncation notice in English like all other output.
- `ls` no longer applies the terminal limit of 100 entries when stdout is
  redirected to `/dev/null`.

### Changed

- Command-line mistakes exit with status 2 and point at `scc help <command>`;
  operational failures keep status 1. An unknown flag used to print the flag
  package's bare message with the same status as a failed transfer.
- `rm` writes the full path of each deleted object to stderr, matching the
  `--dry-run` listing, so a recursive delete leaves a record of what it took.
- The transfer progress line is shortened to the terminal width instead of
  wrapping and leaving residue that cannot be cleared.
- The installer stops when the checksum cannot be checked instead of warning
  and continuing (`--no-verify` skips the check explicitly), exits with 2 on a
  usage error as its header stated, prefers an install directory that is
  already on `PATH`, resolves `--dir` to an absolute path for the source
  build, and suggests a startup file the user's shell actually reads.

### Added

- `-v` and `-V` print the version, like `version` and `--version`.
- `accounts add -secret-key -` reads the secret from standard input, without
  echo on a terminal, so it never appears in the shell history.
- `accounts add` rejects an endpoint that is not an `http://` or `https://`
  URL before saving it.

## [0.8.2] - 2026-12-02

### Fixed

- The web sidebar keeps an account usable when its credentials may not call
  ListBuckets: the configured default bucket is listed in place of the
  AccessDenied error. Accounts without a default bucket, and failures other
  than a denied listing, still show the error.

## [0.8.1] - 2026-11-23

### Fixed

- Local downloads with `--skip-existing` atomically keep destinations created
  during transfer and report them as skipped, without leaving temporary files.
- Recursive uploads use the size of the opened target file for file symlinks.
  A directory symlink is accepted as the upload root; nested directory symlinks
  are skipped explicitly, and broken links fail before any files are uploaded.
- Account commands reject extra arguments before changing configuration, accept
  flags interspersed with the account name, and honor `--` for literal names.
- `get -r` and S3-source `cp -r` accept bucket roots, including default buckets.
- `cp`, `get` and `put` share path classification, preserving Windows absolute
  paths and explicit bucket references with one-letter account names.

## [0.8.0] - 2026-11-20

### Added

- `get [-p] [-r] [--skip-existing] <S3-source> [local-path]` downloads to the
  current directory or an explicit local destination, using the same path and
  prefix rules as `cp`.
- `put [-r] [--skip-existing] <local-source> <S3-destination>` uploads local
  files or directory contents using the same behavior as `cp`.
- `rm -p` explicitly matches raw prefixes, and `rm --dry-run` previews the exact
  selected objects, including folder placeholders, without deleting them.
- `get`, `put` and `cp` support `--skip-existing`, terminal transfer progress
  and final summaries of completed files, bytes and skipped destinations.
- `scc help <command>` and `<command> --help` show options and examples without
  requiring configuration or a connection.

### Changed

- `rm` uses the same exact-file and directory boundaries as `ls`, `get` and `cp`.
  Use `rm -p -r` for the former recursive prefix matching.
- Missing paths now fail explicitly; empty directories and unmatched prefixes
  have distinct stderr messages without contaminating listing stdout.

### Fixed

- Downloads replace their destination only after successful reception and clean
  up temporary files on failure, preserving existing data and file permissions.
- Batch deletions report partial S3 failures and the successful deletion count.

## [0.7.0] - 2026-11-19

### Added

- `ls -p` and `cp -p` explicitly match a raw S3 prefix. Without `-r`, only the
  immediate objects are listed or copied; `-p -r` expands all matching levels.

### Changed

- `ls` and S3-source `cp` now resolve an exact file first, even with `-r`.
  Directory paths automatically gain a trailing slash, so `docs` cannot include
  `docs-old/`. Use `-p -r` for the former recursive prefix matching.
- Prefix listings and copies retain names relative to the prefix's parent
  directory rather than cutting through a filename. Normal recursive copies
  continue to copy directory contents.

### Fixed

- Prefix downloads detect conflicting local paths before copying any objects,
  and directory copies skip S3 folder placeholders.
- A single S3 file can be downloaded into an existing relative local directory.

## [0.6.4] - 2026-11-15

The web UI hands its dialogs and menus back to the browser, and the listing is
usable on a phone and from the keyboard.

### Changed

- The preview, confirm and input dialogs are native `<dialog>` elements opened
  with `showModal()`. The hand-written focus trap, Escape stack, backdrop and
  focus restore are gone, and a dialog now returns focus to the row that opened
  it.
- The narrow-screen ⋯ menu is a popover, so the browser keeps Escape, outside
  clicks, the top layer and `aria-expanded` in sync. The `role="menu"` that had
  no arrow keys is gone.
- The theme button returns to following the system once you switch back to the
  system's current colours, instead of pinning the choice from then on.
- Table headers carry `scope` and a caption, the filename is a row header, the
  breadcrumbs are an ordered list with `aria-current="page"`, and the listing is
  a named region so it scrolls from the keyboard.

### Fixed

- Enter in the search box no longer jumps to a prefix while an IME is composing.
- 上传 is a real button. As a label around a hidden input it was never in the tab
  order, so the picker was mouse-only.
- Below 860px the modified time and size move under the filename instead of
  being hidden, and on touch devices inputs are 16px, so iOS Safari no longer
  zooms the page when one takes focus.
- Toast text is announced: the live region no longer starts at `display:none`,
  and a toast is not removed while focus is inside it.
- Long previews and long error output scroll from the keyboard.

### Removed

- The "skip to the listing" link. It did move focus, but on a sidebar this short
  it saved a few tab stops and covered the brand on the first Tab.

## [0.6.3] - 2026-11-05

The web sidebar now identifies the running binary, so it is clear which release
the browser is currently connected to.

### Added

- The web UI shows the running binary's version beside the scc brand, using the
  same release stamp as `scc version`.

## [0.6.2] - 2026-11-05

The README is a short front page now, with the full reference split into three
documents under docs/. The logo is an abstract scc and both UI screenshots show
the new mark.

### Changed

- The README keeps only what a first-time reader needs; the command, web and
  development reference lives in docs/cli.md, docs/web.md and
  docs/development.md. The hand-maintained English translation is gone.
- The logo is an abstract scc now: two tangent C-shaped arcs whose combined
  stroke traces an S, in white on a deeper blue-to-violet tile. The old badge
  showed a padlock and said nothing about the name.

## [0.6.1] - 2026-11-04

The toolbar and preview buttons share one style, and the low-contrast text and
undersized targets in the web UI are fixed.

### Changed

- 新建文件夹 is an outlined button with a folder icon, and 上传 has an upload
  icon. As a borderless grey label 新建文件夹 did not read as a button.
- The preview header's 下载, 新标签打开 and 关闭 are icon buttons like the pager
  arrows. A file that cannot be previewed shows 下载 and 新标签打开 as buttons
  in the dialog body instead of pointing at the header.
- Font sizes are in rem, so a larger default font size in the browser settings
  scales the text.
- Account names and table headers are no longer uppercased: the transform
  turned an account named minio into MINIO and did nothing for the Chinese
  headers.

### Fixed

- Text contrast reaches WCAG AA: the light theme's accent is a shade darker
  (the active bucket was 4.44:1), and the account ＋ no longer fades to 2.2:1
  at rest.
- The account ＋, the bucket delete, the search clear and the upload cancel are
  24px, the smallest target WCAG 2.2 allows.

## [0.6.0] - 2026-11-03

The web UI works from the keyboard and on a phone, and its code is split into
ES modules with unit tests, still without a build step.

### Changed

- The web UI is split into ES modules under `static/js/`, loaded from
  `main.js` with `<script type="module">`. There is still no build step and the
  CSP is unchanged. The modules that do not touch the DOM (formatting, the URL
  hash, sorting, error naming) have unit tests in `test/web/`, which CI runs
  with `node --test`.
- The page works from the keyboard. Buckets, breadcrumbs and directory names
  are links, file names are buttons, so Tab reaches all of them; ↑/↓ moves
  between rows and Delete or ⌘⌫ deletes the focused one after its confirm.
  Focus stays on the same row when the table redraws.
- Below 640px the sidebar is a drawer, and the breadcrumbs take a row of their
  own. A 172px sidebar column left the breadcrumbs no width at all on a phone.
- Progress and messages are separate toasts. A message no longer replaces a
  running upload's bar, and up to three messages stack.
- The preview steps to the previous or next file with ←/→ or the header arrows,
  following the filter and sort of the list on screen.
- Font sizes come from five tokens instead of nine values between 10.5px and
  15px, and the page edge is one `--gutter` value.

### Fixed

- A rename whose copy succeeded but whose delete failed says that both objects
  now exist, instead of showing only the delete's error.
- Below 860px the row buttons were invisible: hiding the date cells with
  `display: none` slid the action cell into the zero-width date column.

- An account without a default bucket opens its first bucket on load. Boot used
  to look for the bucket rows before their listing came back, and said to
  create a bucket.
- Text without an extension previews in any directory: `ext()` read the whole
  key, so `dir/Dockerfile` only previewed at the bucket root. `README` and
  `LICENSE` count as text.
- The text preview reads the first 200 KB with a `Range` request instead of
  downloading the whole object.
- A failed or cancelled upload refreshes the list, so the files that did go up
  show, and says how many finished. A dropped folder is skipped and named
  instead of failing with a bare 网络错误.
- A prefix jump survives a refresh: `#/acct/bucket/many/shard_03?` is the
  partial prefix, and links without the `?` still open the directory.

## [0.5.1] - 2026-11-03

An object key is untrusted input, so the preview dialog renders it as a node,
and `/raw` gives an uploaded document no script on this origin.

### Security

- The preview dialog no longer builds its markup from the object key. A key is
  chosen by whoever can write to the bucket, and a quote in the name closed the
  `title` attribute it sat in and added an event handler to the element. The
  media and PDF branches now create their node and set properties on it.
- The page is served with a `Content-Security-Policy` that allows no inline
  script, so a value that escapes into markup cannot bring a handler with it.
  The theme bootstrap moved to `static/theme.js` to allow this; it is still a
  blocking script in `<head>`, so it still runs before the first paint.
- `/raw` sends `X-Content-Type-Options: nosniff`, and the types a browser
  renders as a document (`html`, `xhtml`, `svg`, `xml`) also get
  `Content-Security-Policy: sandbox`. Opening an uploaded `.html` used to run its
  script on this origin, where it could read `/api/accounts` or delete objects.

### Fixed

- An upload can be cancelled from the progress toast. A stalled 5 GB `PutObject`
  used to leave reloading the page as the only way out.
- A selection hidden by the filter is reported as such — `已选 3 项 · 其中 2 项被
  过滤隐藏` — instead of reading as if all three were on screen, which is exactly
  when a batch delete was about to remove something unseen.
- The account form names a recognised failure in one line, like every other error
  surface, instead of printing the raw SDK text; that form is where a wrong
  endpoint or key is first typed.
- The table is not clickable while the next page loads. The rows stayed dimmed
  but kept their handlers, so a click landed on the directory being left.

## [0.5.0] - 2026-11-03

The web UI sorts, selects in bulk, and asks before it overwrites something it
could not see.

### Added

- Column headers sort by name, size and modification time. Name order matches
  `scc ls`: directories first, then key order within each group. Clicking the
  same header cycles ascending → descending → back to the default order.
- Every row has a checkbox, so batch download and batch delete no longer need
  one confirmation per file.
- `POST /api/b/{acct}/stat` reports which keys already exist. An upload or a
  rename into a partly loaded directory now warns before overwriting a key that
  is not on screen.

### Changed

- The filter box and the prefix jump box are one field: typing filters what is
  loaded, Enter navigates to the text as an S3 prefix.
- Per-row actions became icon buttons that appear on hover; rows are 38px
  instead of 44px; timestamps are absolute (`2026-11-03 01:42`) with the full
  stamp in a tooltip, so rows can be compared at a glance.
- The table uses a fixed layout, so the name column no longer caps out and
  leaves a gap on wide screens. Breadcrumbs scroll sideways to keep the current
  directory visible instead of cutting it off with an ellipsis.
- On narrow screens the refresh and new-folder buttons move into an overflow
  menu instead of disappearing.
- Renaming, creating a folder and creating a bucket use an in-app input dialog
  instead of the native `prompt()`, which browsers can suppress.

### Fixed

- The theme is applied before the first paint, so a light-mode visitor no
  longer sees a dark frame first.
- The add-account dialog was announced as "文件预览" to screen readers, and no
  dialog trapped focus; both are fixed.
- An error toast can be dismissed instead of sitting at the bottom of the
  screen until the next message.
- Breadcrumbs separate crumbs with a chevron instead of `/`. The first crumb is
  `acct/bucket`, so a slash between crumbs drew the same glyph with two
  different gaps (tight inside the crumb, spaced outside it) and read as a
  typo. When the path overflows, the left edge fades so it no longer opens on
  a separator with nothing in front of it.
- Sort arrows are CSS triangles instead of `↕`/`↑`/`↓`: the glyphs are drawn
  differently by each font and land as a slanted stroke at header size.
- A failed bucket listing is a card in the sidebar (cause, endpoint, 重试,
  查看错误信息) instead of the raw SDK string dropped into a 34px row, where it
  wrapped over the account name and the 添加账户 button. A failed directory
  listing gets the same card in the table area, so the page no longer goes
  blank while only a toast explains why, and the account list shows 读取桶列表…
  while the endpoint is probed. Recognised causes are named in Chinese in the
  toast instead of leading with the SDK's English hint.
- Opening 查看错误信息 no longer blows up the card. The card is a flex item in
  the table panel, so its width came from its content, and the raw SDK line is
  ~1900px on one line; the panel went with it and the card was pushed off the
  left edge of the window, half out of view. The panel now takes the width it
  is given and the card is sized inside it.
- The raw error text wraps instead of scrolling sideways, so the message is not
  cut at "operation error S3: ListBuck" with the rest hidden behind a scroll
  gesture. The box only scrolls vertically when it is longer than the space
  available, and its scrollbar is drawn (macOS hides overlay scrollbars until
  a scroll starts, which is what made the cut look like truncation).
- The table no longer blanks while the next page loads.
- Dragging files over the window shows a drop target instead of accepting the
  drop silently.

## [0.4.0] - 2026-11-03

Bucket paths now mark bucket names with `//`.

### Changed

- A bucket name is now always marked with a double slash: `acct://bucket/key`.
  A single slash (`acct:/dir/file`) is relative to the account's default bucket
  and is an error when no default is set. `acct:` still lists buckets, and
  `mb`, `rb` and `use` now take `acct://bucket`.

## [0.3.1] - 2026-10-30

The add-account dialog shows only what the form needs.

### Fixed

- The add-account dialog no longer shows the preview's 下载 / 新标签打开 / 关闭
  buttons or the last previewed file's size, which leaked in because both share
  one modal. 取消, Escape and a click outside still close it.

## [0.3.0] - 2026-10-22

Installing no longer requires the source tree.

### Added

- Each release ships `checksums.txt` with a SHA-256 for every archive.

### Changed

- Module path is `github.com/akisaya/scc` instead of `scc`, so
  `go install github.com/akisaya/scc@latest` works without cloning. Tags before
  0.3.0 declare `module scc` and cannot be fetched under the new path; 0.3.0 is
  the first release installable that way.

### Documentation

- README lists the prebuilt binaries attached to each release (macOS, Linux,
  Windows; amd64 and arm64) for people who would rather not install Go.

## [0.2.0] - 2026-10-21

Browsing large directories no longer dead-ends at one page.

### Added

- Directories load one page of 200 entries at a time with a `加载更多` row that
  shows how many are loaded. The listing API takes `limit` and `cursor` and
  returns `next_cursor`.
- A filter box narrows the loaded entries and reports how many matched, so a
  partial directory is never mistaken for a complete one.
- A separate jump box takes any S3 prefix and navigates there on Enter, which
  reaches deep prefixes without paging through everything above them.

### Changed

- The sidebar account name reads as a heading (12px/700, body colour) instead of
  a muted label.

### Fixed

- The jump box now finds a file whose name you typed in full: a listing used to
  drop an object whose key equalled the requested prefix, because that check was
  meant for zero-byte `dir/` placeholders.
- Names are shown relative to the directory part of the prefix, so jumping to a
  partial key (`README`) or a nested one (`many/shard_03`) no longer truncates
  the matched names.

## [0.1.0] - 2026-10-21

First stable release: one binary serving both a browser UI and a CLI, with
accounts in a local YAML file and no database. Same code as 0.1.0-rc1, which was
validated against a live S3-compatible endpoint; only the test and CI plumbing
changed since then.

### Added

- `scc web`: browser UI with account/bucket sidebar, breadcrumbs, previews for
  images, video/audio (with seeking), PDF and text, upload with progress (button
  or drag & drop), new folder, download, rename, delete, and bucket management.
- `scc ls`, `cat`, `cp`, `rm`, `mb`, `rb`, `buckets`, `accounts add|list|rm`,
  with `-r` for recursive copy, delete and listing.
- Accounts stored in `$SCC_CONFIG`, else `$XDG_CONFIG_HOME/scc/config.yaml`,
  else `~/.config/scc/config.yaml`, written with mode `0600`. Per-account
  `endpoint`, `region`, `path_style` and `default_bucket`; secrets may be
  `env:VAR` references so they stay out of the file.
- Default bucket semantics: `acct:` is the bucket root and `acct:/dir/file` is
  relative to it; `scc use acct:/bucket` switches it, `scc use acct:` clears it.
- `acct://bucket/key` names a bucket explicitly, so cross-bucket copies work
  even when a default bucket is configured.
- Web paths live in the URL (`#/account/bucket/prefix`), so refresh and
  back/forward keep their place; a listing is capped at 1000 keys with a hint.
- Optional shared `token` for the web UI, bound to `127.0.0.1` by default.
- S3 compatibility: path-style addressing for custom endpoints, flexible
  checksums limited to when an operation requires them (R2/B2), server-side
  streaming preview with Range support.
- Actionable hints for common failures (wrong secret, unknown access key, clock
  skew, permissions, non-empty bucket, missing bucket, TLS, unreachable host).
- Account name validation (letters, digits, `-`, `_`, `.`; max 64 characters).
- Tests: unit tests for config, target parsing, listing caps and error hints,
  plus `test/e2e-cli.sh` and `test/e2e-web.sh` against any S3 endpoint.
- Add or update accounts in the web UI (`＋ 添加账户`): name, endpoint, region,
  keys, path-style and optional default bucket. An existing name asks before
  overwriting, and the secret is never sent back to the browser.
- `ls` prints at most 100 entries on a terminal and tells you when it stopped;
  `-n N` changes the cap, `-n 0` prints everything. Piped output is uncapped.
- Every `/api/` request is logged with its status, so a browser-side failure can
  be checked against what actually reached the server.
- Flags may follow the path (`ls acct:/dir -n 5`), not only precede it.
- `scc version` / `scc --version` prints the version, which the release build
  stamps into the binary.
- CI (gofmt, vet, `-race` tests, a syntax check of the UI, and both end-to-end
  scripts against a MinIO container) plus a tag-driven release workflow that
  publishes macOS, Linux and Windows binaries with notes from this file.

### Changed

- Destructive actions (delete file, delete folder, delete bucket, overwrite on
  upload, overwrite on rename, replace account) confirm in an in-app dialog
  instead of `window.confirm`, which browsers silently suppress after a few
  dialogs. Cancel is focused by default.
- Web UI redesigned: quieter surfaces, rounded controls, sticky table header,
  icon buttons, and a preview/toast treatment that matches the rest.
- Preview modal puts the file's path, size and timestamp in the header next to a
  primary 下载 button and 新标签打开; unpreviewable types get a card explaining
  what to do instead of a raw API URL.
- Dark and light themes, following the system by default, with a sidebar toggle
  that remembers the choice.
- Dark theme uses a soft charcoal palette (#1e222a canvas, #262b34 surfaces)
  instead of near-black, with borders and muted text tuned for it.

### Fixed

- Per-row actions and the bucket delete button stay visible on touch devices,
  where hover never happens.
