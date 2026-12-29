# Command reference

```
gophoto                          guided setup (asks for source and library)
gophoto <command> [flags] <folders>
gophoto help [command]
gophoto --version
```

Flags may appear before, between or after the folder arguments. Use `--` to
pass a folder whose name starts with `-`. A `~` at the start of a folder
name is expanded; anything else is taken as it is.

**Flags every command accepts:**

| Flag | Meaning |
|------|---------|
| `-n`, `--preview` | Show what would happen; change nothing |
| `-y`, `--yes` | Don't ask for confirmation (not `scan`) |
| `--offline` | Never send coordinates to an online geocoder |
| `--permanent` | Delete removed files instead of moving them to the Trash (see [Removed files](#removed-files)) |
| `-h`, `--help` | Show the command's help |

**What commands leave alone:** symbolic links, hidden folders (names starting
with `.`), system folders such as `$RECYCLE.BIN`, and folders that belong to
other apps (`.photoslibrary`, `.imovielibrary`, `.fcpbundle`, `.lrdata`,
`.app` and similar). Commands that change files refuse a folder inside one of
those. A subfolder that can't be read is reported and skipped, and the command
exits with `1` at the end.

**Exit codes:** `0` success or cancelled at a prompt · `1` error ·
`2` invalid command line · `130` interrupted (Ctrl+C).

---

## sort

```
gophoto sort <source> <library> [flags]
```

Moves every photo and video out of `<source>` into `<library>`.

| Flag | Default | Meaning |
|------|---------|---------|
| `-n`, `--preview` | | Move nothing |
| `-y`, `--yes` | | Don't ask. Files whose location can't be parsed go to `NO-GPS/` instead of prompting |
| `-v`, `--verbose` | | Show every pass's details (skipped files, saved place names, per-pass summaries) |
| `--workers N` | 4 | Files processed in parallel (1–16). Use fewer on USB/network drives |
| `--no-cleanup` | | Skip the final duplicate / empty-folder pass |

### How a file is placed

1. **GPS**: coordinates are turned into `COUNTRY/CITY` (see
   [Geocoding](#geocoding)). Photos go to `YEAR/COUNTRY/CITY/`, videos to
   `VIDEO-FILES/YEAR/COUNTRY/CITY/`, and screenshots to `screenshots/`
   under their original names (images whose EXIF `UserComment` is `Screenshot`, as
   iPhones and iPads write).
   Everything else is staged in `<library>/NO-GPS/`.
2. **Place in the filename**: e.g. `2020-01-15-london-2.jpg`. Places count if
   they are in the built-in list or your saved answers, or if a dated name ends
   in `-city-country` (`2020-01-15-brighton-england.jpg`). Unclear
   names, such as `2019-05-01-milton-keynes-england.jpg`, are asked about once, and
   your answer is remembered. Ordinary words are ignored:
   `2019-05-01-summer holiday spain.jpg` has no place, so it goes by date.
   A name in GoPhotoSort's own format (`2024-04-08-1205-kyoto.jpg`) may hold a
   guess from an earlier run. If a GPS photo was taken within two hours on the
   same day, the file is left for step 3 instead.
3. **Date match**: a file dated within ±3 days of photos already in the library
   joins the `COUNTRY/CITY` of the one taken closest in time, preferring the
   same day. Files with no time of day, and all videos, join the place with
   the most files on the nearest day. If a day has several places and some of
   its library files have GPS, only those are used. This relies on camera
   clocks agreeing. Only `YEAR/COUNTRY/CITY` folders are learned from.
   See also [which date is used](#which-date-is-used).
4. **Date only**: `YEAR/Month/`.
5. **Cleanup**: added files that duplicate another file in the library are
   removed, and so are added JPGs that are conversions of a HEIC beside them.
   Files that were there before the run stay; [dedupe](#dedupe) finds duplicates
   among those, or ones left by a run you stopped, and with `--heic-pairs` the
   JPGs. Empty folders in the library, `NO-GPS/` and the source are removed.

Files waiting in `NO-GPS/` are moved on by the first step that can place them.
For example, on a day with these GPS photos in the library:

| Taken | Place |
|-------|-------|
| 07:15 | Paris |
| 08:49 | Dijon (from the train) |
| 09:46 | Lyon |

files without GPS are placed like this:

| File | Taken | Goes to | Why |
|------|-------|---------|-----|
| `IMG_1.jpg` | 07:00 | Paris | closest in time to 07:15 |
| `IMG_2.jpg` | 13:00 | Lyon | closest in time to 09:46 |
| `2024-06-01-1300-paris.jpg` | 13:00 | Paris | the name is GoPhotoSort's own, but no GPS photo is within two hours, so it is kept |
| `2024-06-01-1000-paris.jpg` | 10:00 | Lyon | a GPS photo from 09:46 outweighs the earlier guess |
| `IMG_3.jpg` | no date | stays in `NO-GPS/` | nothing to go on |

### Which date is used

A photo with GPS is filed under the capture date stored in it. For photos
without GPS, or without a stored date, the first of these that exists is used:

| | Date | Example |
|---|------|---------|
| 1 | A full date in the filename | `2023-04-03-cake.jpg`, `IMG_20230403_101500.jpg` |
| 2 | The capture date stored in the file | |
| 3 | A filename date with the year last, read day first if it could be either | `03-04-2023-cake.jpg` is 3 April |
| 4 | A date in the name of its folder | `2019-06-28 - Summer trip/IMG_1.jpg` |

If the stored date (2) is more than a year away from the date in 3 or 4, the
name is used instead. For example, prints scanned in 2021 in a folder named
`1998-08-01 - Wedding` are filed under 1998.

### Names and repeat runs

Files are renamed `YYYY-MM-DD-HHMM-city.ext`, using the photo's capture time
where it has one, and are never overwritten. A name
clash gets a `-N` suffix, and a byte-identical file already in the library is
recognised and the source copy goes to the Trash. That's why re-running is safe.

- `NO-GPS/` lives inside the library, so separate libraries never take each
  other's leftovers.
- The library may be inside the source (it is skipped while scanning), but the
  two can't be the same folder.
- `--preview` runs every pass, including the cleanup, and shows where each file
  would end up. Two things can differ in the real run: it asks you about places
  it can't identify, which the preview treats as skipped, and files that would
  get the same name may swap their `-N` suffixes.
- Only one command at a time can change a folder. A second one stops with an
  error; run it again when the first has finished.
- Cleanup removes only folders that are empty (apart from `.DS_Store`-style
  junk). Documents, and edit files whose photo isn't there, stay where they are.

### Edit files

`.xmp`, `.aae` and `.thm` files hold edits or details for the photo or video of
the same name beside them, as `IMG_1.xmp` or `IMG_1.CR3.xmp`. `sort`, `dedupe`
and `fix-dates` move and rename them with it.

- If several files share the name, `IMG_1.xmp` and `IMG_1.aae` go with the RAW
  file, else the HEIC, else another photo, else the video. `IMG_1.thm` goes with
  the video first.
- When a duplicate photo is removed, its edit file moves to the copy that is
  kept. If that copy has different edits already, the edit file stays where it
  is and you are told.
- A JPG with an edit file of its own isn't removed as a conversion of a HEIC.
- `convert` copies edit files like any other file, under their old names.

## scan

```
gophoto scan <folder>
```

Read-only. Counts photos, videos and other files, how many have GPS and dates,
the date range and folder breakdown, and suggests the `sort` command to run.

## dedupe

```
gophoto dedupe <folder> [flags]
```

Finds files with identical content (SHA-256). It shows what it will remove,
asks, removes the duplicates, then removes empty folders.

| Flag | Default | Meaning |
|------|---------|---------|
| `-n`, `--preview` | | Delete nothing |
| `-y`, `--yes` | | Delete without asking |
| `-v`, `--verbose` | | Detailed logging |
| `--workers N` | 4 | Files hashed in parallel (1–16) |
| `--heic-pairs` | | Instead of exact duplicates, remove JPGs that are conversions of a HEIC beside them |
| `--mirror DIR` | | With `--heic-pairs`: also remove the matching copies `convert` made in `DIR` |

**Which copy is kept:**
1. a well-named file (`YYYY-MM-DD-HHMM-location.ext`);
2. a file in a year folder, preferably in the `YEAR/COUNTRY/CITY` layout;
3. not a file named like a copy (`copy`, `(1)`, `-1`, …);
4. otherwise the newest.

## convert

```
gophoto convert <source> <dest> [flags]
```

Mirrors `<source>` into `<dest>`, converting HEIC/HEIF to JPEG and copying
everything else. `<source>` is never changed. The two folders must not overlap.

| Flag | Default | Meaning |
|------|---------|---------|
| `-n`, `--preview` | | Write nothing |
| `--workers N` | 4 | Files converted in parallel (1–16) |
| `--no-progress` | | No progress bar |
| `--no-dedupe` | | Keep new files that `<dest>` already has elsewhere. Without it they are removed again; files that were there before the run always stay |
| `--verify` | | Check existing copies by content hash instead of size + modification time. A copy that differs is kept, and a good one is added beside it with `-1` in its name |
| `--prune` | | Delete files in `<dest>` whose original is gone from `<source>` (asks first) |
| `-y`, `--yes` | | With `--prune`, delete without asking |

- **Converter:** uses macOS `sips`, otherwise ImageMagick 7 (`magick`) built
  with HEIC support (libheif).
- **Metadata:** EXIF data, including GPS and dates, is copied across when
  `exiftool` is installed.
- **Re-runs:** existing conversions and identical copies are skipped. A
  conversion is recognised by its name and modification time, else by its capture
  time or picture. Another photo with the same name gets `-1` in its name.

## backup

```
gophoto backup                              asks for both folders
gophoto backup <source> <backup> [flags]
```

Copies the files that `<backup>` doesn't have yet from `<source>`, under the same
names. It never changes `<source>`, and never replaces or removes anything in
`<backup>`. The two folders must not overlap, and both must exist: a missing
`<backup>` usually means that its drive isn't connected.

On its own, `gophoto backup` asks for the two folders, shows what is missing and
asks before copying. With folders, it copies without asking.

| Flag | Default | Meaning |
|------|---------|---------|
| `-n`, `--preview` | | Write nothing |
| `--workers N` | 4 | Files copied in parallel (1–16) |
| `--no-progress` | | No progress bar |
| `--verify` | | Compare the contents of every file instead of size + modification time |

| A file in `<source>` that… | Result |
|----------------------------|--------|
| isn't in `<backup>` | Copied, with its modification time |
| has the same size and time there | Skipped without reading it |
| has the same size but another time there | Both are read. If they are identical, the copy is given the original's time; if not, it is listed |
| has another size there | Listed |

- **First run on an existing copy:** if the program that made it didn't keep the
  files' times, every file is read once. Later runs are quick.
- **Files that differ** are listed on every run. To replace one, delete the copy and
  run `backup` again.
- **Moved or renamed files** are copied again. The old copies stay.
- **Space:** if the new files don't fit on the drive, nothing is copied.
- **Stopping it** with Ctrl+C is safe. Run it again to carry on.
- Every type of file is copied, apart from `.DS_Store`-style junk and what
  [all commands leave alone](#command-reference).

## fix-dates

```
gophoto fix-dates <folder> [flags]
```

For photos whose capture time is exactly midnight (`00:00:00`, common with
scanners and some cameras), and whose EXIF `ModifyDate` is a real time on the
same day, it:

1. writes that time to the EXIF date fields, and
2. renames the file to match, keeping any location in the name.

Every other photo is left exactly as it is, name included. Videos are skipped.
There are no location lookups and no prompts. The exit code is `1` if a photo
couldn't be fixed. exiftool keeps the original as
`<name>_original`: undo with `exiftool -restore_original`, or remove the
backups with `exiftool -delete_original` once you've checked. Files are never
moved.

| Flag | Default | Meaning |
|------|---------|---------|
| `-n`, `--preview` | | Modify nothing |
| `-y`, `--yes` | | Don't ask for confirmation |
| `--workers N` | 1 | Files processed in parallel (1 is safest) |

---

## tidy

```
gophoto tidy <folder> [flags]
```

Removes empty folders under `<folder>`. A folder that holds only system files
such as `.DS_Store` counts as empty. It asks first, unless you add `-y`. `undo`
doesn't bring empty folders back.

## Geocoding

Coordinates are looked up in this order:

1. **Built-in table** of about 200 cities, with no network access. It holds rough
   outlines: large neighbours such as Kawasaki (Tokyo) and Versailles (Paris) are
   left to step 3, but a small town at a city's edge can be filed under the city.
2. **In-memory cache** for the run, keyed to about 110 m, so a folder of
   photos from one place makes one lookup.
3. **OpenStreetMap Nominatim**. Coordinates are rounded to 3 decimal places
   (about 110 m), requests are limited to 1 per second across all workers, and
   the service is skipped for the rest of the run after repeated failures.
   The public server's [usage policy](https://operations.osmfoundation.org/policies/nominatim/)
   discourages large jobs: for a very big library, use `--offline` or your own
   server (`GOPHOTO_NOMINATIM_URL`).

Coordinates that resolve to nothing (open sea) or to `0,0` are treated as
having no GPS. Online results are © [OpenStreetMap contributors](https://www.openstreetmap.org/copyright)
(Open Database License). `--offline` / `GOPHOTO_OFFLINE=1` skips step 3.

The first `sort` (or guided run) that isn't offline prints a notice about
step 3 before asking to continue; with `--yes` it prints it and carries on.
An empty `gophoto/geocoding-notice-shown` file in your user config folder
records that it was shown. Delete that file to see the notice again.

## Removed files

Files the tool removes are not deleted. That covers duplicates from `dedupe`
and `sort` (including a source photo that is already in the library), JPG
conversions from `dedupe --heic-pairs`, and stale copies from
`convert --prune`. They go to:

- **macOS 15 and later:** they go to the Trash. Finder's *Put Back* returns
  them to where they were.
- **Linux and older macOS:** they're moved into a `.gophoto-trash` folder
  inside the folder the command worked on, in a timestamped subfolder that
  keeps their original paths:
  `Library/.gophoto-trash/2026-12-18-104500/2024/spain/palma/…`.
  For `sort`, the folder is in the library; source files that were already
  there keep just their name (with `-1`, `-2`, … if two share one).
  GoPhotoSort ignores this folder and never empties it, so it grows with every run
  that removes something. Once you've checked the results, see how big it is
  and delete it:

  ```
  du -sh ~/Pictures/Library/.gophoto-trash
  rm -r ~/Pictures/Library/.gophoto-trash
  ```

With `--permanent` they are deleted immediately instead, which can't be undone.
Moving to the Trash frees no disk space until the Trash (or the folder) is
emptied.

## undo

```
gophoto undo <library> [--preview] [--yes]
```

Puts files back where they were, with their old names, before the last `sort`,
`dedupe`, `fix-dates` or `convert` that changed `<library>`. Run it again to undo
the command before that. `<library>` is the folder that was sorted into,
deduplicated, had its dates fixed, or was converted into.

| Flag | Default | Meaning |
|------|---------|---------|
| `--preview` | off | Show what would be put back; change nothing |
| `--yes`, `-y` | off | Don't ask for confirmation |

- A file that was changed or moved since is left where it is and reported, and
  the exit code is `1`. Nothing is overwritten.
- Files in the macOS Trash are listed with the folder they came from; put them
  back with Finder. Files in `.gophoto-trash` are put back.
- Files deleted with `--permanent` can't be put back.
- For `fix-dates`, it puts exiftool's `_original` copy back and removes the
  corrected photo. If you deleted those copies, the photo stays as it is.
- JPEGs that `convert` made aren't removed, and empty folders that a command
  removed aren't remade unless a file goes back into them.
- The library and the folder the files came from must be where they were.
- If a drive or permission problem stops some files, fix it and run `undo` again.

**The log.** Each command that changes files writes
`<library>/.gophoto-log/<time>-<command>.csv`: one line per file, with its old and
new path. `undo` adds `.undone` to the name once it is done with a log. The logs contain
folder and place names, so delete `.gophoto-log` before sharing a library if that
matters. Without the logs, those commands can't be undone.

## Environment variables

| Variable | Purpose |
|----------|---------|
| `GOPHOTO_OFFLINE` | `1`, `true`, `yes` or `on` is the same as `--offline`; `0`, `false`, `no` or `off` is the default. Commands stop at any other value |
| `GOPHOTO_NOMINATIM_URL` | The `/reverse` address of another Nominatim server. The limit of 1 request per second still applies |
| `GOPHOTO_USER_AGENT` | User-Agent sent to Nominatim |
| `GOPHOTO_LOCATIONS_DB` | Path of the saved location answers |

## Troubleshooting

| Problem | Fix |
|---------|-----|
| `exiftool not found` | `brew install exiftool` (macOS) or `sudo apt install libimage-exiftool-perl` |
| `no HEIC converter found` | On Linux, install ImageMagick 7 with HEIC support. Version 6, which Ubuntu 24.04 has, lacks the `magick` command |
| "does not exist" for a folder you can see | Quote paths that contain spaces |
| `unexpected argument` | Same: an unquoted space split the path in two |
| Many files in `NO-GPS/` | Normal for photos with no GPS, no date and no place in the name. Sort these by hand |
| Geocoder `403` / blocked | The public server's limit covers all GoPhotoSort users together, so it can refuse you even though GoPhotoSort sends at most 1 request per second. Try later, use `--offline`, or set `GOPHOTO_NOMINATIM_URL` |
| Slow on a USB drive | Use `--workers 1` or `2` |
