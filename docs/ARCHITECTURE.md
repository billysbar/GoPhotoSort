# Architecture

GoPhotoSort is a single Go `package main`, in `cmd/gophoto`, with no third-party Go dependencies.
It shells out to `exiftool` (metadata) and to `sips` or ImageMagick (HEIC
conversion).

## The `sort` pipeline

```mermaid
flowchart TD
    S[source folder] --> P1[Pass 1 · GPS<br/>gpspass.go]
    P1 -->|has GPS| LIB[(library<br/>YEAR/COUNTRY/CITY)]
    P1 -->|screenshot| SS[(library/screenshots)]
    P1 -->|no GPS / unplaceable| NG[(library/NO-GPS)]
    NG --> P2[Pass 2 · place in filename<br/>organize.go]
    P2 -->|placed| LIB
    P2 -->|rest| P3[Pass 3 · closest in time, ±3 days of library photos<br/>datetime.go]
    P3 -->|placed| LIB
    P3 -->|rest| P4[Pass 4 · date only → YEAR/Month<br/>fallback.go]
    P4 -->|placed| LIB
    P4 -->|undatable| NG
    LIB --> P5[Pass 5 · duplicates, HEIC/JPG pairs, empty folders<br/>clean.go · heicpairs.go · cleanup.go]
```

The order is load-bearing. Pass 1 moves files that have GPS into the library
and stages everything else in `<library>/NO-GPS/`. Passes 2–4 read only from
that staging folder, and each moves only the files it can place. Pass 3 learns
dates from what passes 1–2 just placed. The orchestration lives in `runSort`
(`sort.go`).

Per-file failures are collected and reported at the end. They don't stop the
run. Ctrl+C finishes the current file and then stops (`fsops.go`,
`cancellation.go`).

## Source map

All of these are in `cmd/gophoto`.

| Area | Files |
|------|-------|
| CLI, help, flag parsing | `main.go`, `wizard.go`, `appinfo.go`, `output.go` (prints without control characters) |
| State of a run | `session.go` (options, and what the run has done so far; passed to whatever needs it) |
| Pipeline | `sort.go` (orchestrator), `gpspass.go`, `organize.go`, `datetime.go`, `fallback.go` |
| External programs | `tool.go` (exiftool, sips and so on: shielded from Ctrl+C, with a time limit) |
| Metadata | `gps.go` (exiftool reads), `metabatch.go` (reads ahead in batches during `sort`), `date.go`, `screenshots.go` |
| Places | `geocoding.go` (offline table, cache, Nominatim), `places.go` (one spelling per place), `latin.go` (accents), `location.go` (prompts) |
| Finding files | `walk.go` (the one folder walk every command uses, and what it stays out of), `mediacontent.go` (tells video `.ts` from TypeScript) |
| File operations | `fsops.go` (atomic move/copy, `placeFile`, path checks), `filelock.go` (within a run), `folderlock.go` (between runs), `xattr.go` (Finder comments and tags), `permissions.go` |
| Duplicates & cleanup | `clean.go`, `heicpairs.go`, `cleanup.go` |
| Other commands | `scan.go`, `convert.go` + `conversions.go` + `prune.go`, `backup.go` + `diskspace.go`, `fixdates.go` |
| Undo | `runlog.go` (the log every command writes), `undo.go` |
| Edit files | `sidecars.go` (`.xmp`, `.aae` and `.thm` files follow their photo) |
| Preview of `sort` | `previewplan.go` (the passes run against a plan of the moves so far) |
| Concurrency & progress | `concurrent.go` (worker pool, progress bar), `cancellation.go` |

## Safety invariants

- **Never overwrite.** `placeFile` picks a free `-N` name, and
  `renameNoReplace` takes it in one step, so another program can't get it too.
  Never use `os.Rename` to place a file. A byte-identical
  file already at the destination is treated as "already present", and the
  source copy goes to the Trash.
- **Atomic writes.** Copies go to a `.gophoto-*.partial` temp file in the
  destination folder and are renamed into place. Stale partials count as junk.
- **Cleanup removes only empty folders** (folders holding only OS junk such as
  `.DS_Store`). It deletes that junk and nothing else.
- **Stay out of other apps' folders.** `walkFiles` skips libraries, packages, hidden
  folders and symbolic links. Don't walk folders any other way.
- **One command per folder.** `lockFolders` (`folderlock.go`) stops two commands
  from changing the same folders at once.
- **`sort` only removes what it added.** Its last pass never touches files
  that were in the library before (`keepExisting` in `clean.go`,
  `removeHeicPairsInPlaced` in `heicpairs.go`).
- **Log every change.** Whatever moves, renames or removes a file calls
  `logChange` afterwards, or `undo` can't reverse it.
- **Previews change nothing.** In a preview, look at files through `walkFiles`,
  `lstatPlanned` and `realPath`, so that later passes see the planned moves.
- **Overlap checks.** `sort` refuses `source == library` and skips a library
  nested inside the source. `convert` and `backup` refuse any overlap.

These are covered by `safety_test.go`, `interrupt_test.go`,
`sort_integration_test.go` and `pipeline_integration_test.go`. The
integration tests need `exiftool` and skip without it.
