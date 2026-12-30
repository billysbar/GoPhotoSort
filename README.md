# GoPhotoSort

[![test](https://github.com/billysbar/GoPhotoSort/actions/workflows/test.yml/badge.svg)](https://github.com/billysbar/GoPhotoSort/actions/workflows/test.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**A command-line photo organizer that sorts photos and videos into folders by location and date.**

![GoPhotoSort sorting a folder of photos in guided mode](docs/demo/demo.gif)

Point it at a phone backup, a camera card or an old "Photos" folder and it builds:

```
Library/
├── 2025/
│   ├── spain/palma/2025-09-02-1430-palma.HEIC
│   └── united-kingdom/london/2025-08-15-1812-london.HEIC
├── 2018/October/2018-10-10-0000.JPG          ← no location: sorted by date
├── VIDEO-FILES/2025/spain/palma/2025-09-02-1430-palma.MOV
├── screenshots/IMG_0533.PNG                   ← iPhone screenshots, names unchanged
└── NO-GPS/                                    ← still unplaced at the end: review these
```

Files are **moved and renamed**, and duplicates are removed at the end. Run it
again with the same library whenever you have more photos to add.

### How it decides where a photo goes

`sort` makes several passes. The first uses the GPS location stored in each
photo. Photos without one **wait in `NO-GPS/`**, and each later pass moves out
the ones it can place:

| Pass | Looks at | Example photo | Ends up in |
|------|----------|---------------|------------|
| 1 | GPS in the photo | `IMG_0412.jpg`, taken in Paris at 14:00 on 1 June | `2024/france/paris/` |
| 2 | A place name in the filename | `2020-01-15-london-2.jpg`, no GPS | `NO-GPS/`, then `2020/united-kingdom/london/` |
| 3 | The library photo taken closest in time, up to 3 days away | `DSCF1234.jpg`, no GPS, taken at 14:20 on 1 June | `NO-GPS/`, then `2024/france/paris/`, like the photo from 14:00 |
| 4 | Just the date | `DSC_0996.jpg`, no GPS, October 2018, nothing else from that week | `NO-GPS/`, then `2018/October/` |
| – | Nothing to go on | `scan.jpg`, no GPS and no date | stays in `NO-GPS/` |

So lots of files in `NO-GPS/` **during** a run is normal. Only what's still
there when it finishes needs sorting by hand.

Passes 2 and 3 are educated guesses. They can be wrong if a camera's clock was
wrong, or if you travelled between two photos, so give the result a quick look.

### What it does to your files

**Renames them** to `YYYY-MM-DD-HHMM-city`, so they sort by time:

| Before | After | Why |
|--------|-------|-----|
| `IMG_0412.jpg` | `2024-06-01-1400-paris.jpg` | taken in Paris at 14:00 |
| `IMG_0413.jpg` | `2024-06-01-1400-paris-1.jpg` | same minute, so it gets a number |
| `2020-01-15-london-2.jpg` | `2020-01-15-0000-london.jpg` | `0000` means the time isn't known |
| `DSC_0996.jpg` | `2018-10-10-1000.jpg` | no place found, so no city |

The old names are kept in a log, so `gophoto undo` can put everything back.
Nothing in the library is ever overwritten.

**Removes duplicates of the photos it adds**, without asking, at the end of a
sort. Files that were already in the library stay, even if there are two of them
(use `dedupe` for those):

- **Exact copies:** `IMG_0412.jpg` and `IMG_0412 copy.jpg` with identical
  contents become one file. A resized or edited version isn't identical, so both
  are kept.
- **JPGs made from a HEIC:** if `IMG_0500.HEIC` and a JPG of the same shot end up
  in the same folder, only the HEIC is kept. The capture time, size and picture
  must all match, so an edited or cropped JPG stays. (A barely visible colour
  change can be missed; anything removed is in the Trash.) A JPG that was in the
  library before this run always stays: `dedupe --heic-pairs` finds those, and
  asks first.

They go to the Trash, so you can get them back. Use `--no-cleanup` to skip this.

**Keeps videos separately**, in `VIDEO-FILES/`, with the same year, country and
city folders. The video half of an iPhone Live Photo goes there too, apart from
its photo. iPhone videos are named by the local time where they were filmed. Most
other cameras and phones don't record that, so their videos are named by your
computer's time zone: after a trip abroad, the time and sometimes the day can
be off.

**Screenshots** are kept out of the year and place folders, because they aren't
photos of a place. Any image that an iPhone or iPad marked as a screenshot goes
to `screenshots/` under its original name: `IMG_0533.PNG` becomes
`screenshots/IMG_0533.PNG`. The mark is stored inside the file, so screenshots
from other devices, or ones that lost it when they were shared or edited, are
sorted like any other photo.

**Keeps your edits with your photos.** Edit files with the same name as a photo
or video (`.xmp` from Lightroom and others, `.aae` from Apple, `.thm`) move and
are renamed with it.

**Leaves everything else where it was.** Documents and anything else that isn't
a photo or video stay in the source folder. Folders left empty are removed.

**Stays out of other apps' libraries.** An Apple Photos library, an iMovie
library and similar packages are skipped, as are hidden folders and symbolic
links. To sort photos that are inside Apple Photos, export them to a folder
first (*File → Export*).

> **New to the command line?** Read the [Getting Started guide](docs/GETTING-STARTED.md).

## ⚠️ Before you start

- **Back up your photos.** `sort` *moves* files out of the source folder.
  Duplicates it removes go to the Trash (on Linux, a `.gophoto-trash`
  folder in the library) unless you add `--permanent`.
- **Preview first.** Add `--preview` (or `-n`) to any command that changes files
  to see what it would do. For `sort`, it shows where every photo would end up
  and which duplicates and empty folders would be removed.
- **It can be stopped.** Press Ctrl+C and it finishes the current file, then
  stops. Run the same command again to carry on.
- **It can be undone.** `gophoto undo ~/Pictures/Library` puts the photos back
  where they were, under their old names. Duplicates in the Mac's Trash are
  listed, for you to put back with Finder.

## Install

**With [Homebrew](https://brew.sh)**, which also installs exiftool:

```bash
brew install --cask billysbar/tap/gophoto
```

**Without Homebrew**, you need [exiftool](https://exiftool.org) (on macOS, its
website has an installer; on Debian/Ubuntu,
`sudo apt install libimage-exiftool-perl`), then one of these:

- **Download** a binary for macOS or Linux from the
  [Releases page](https://github.com/billysbar/GoPhotoSort/releases), unpack it and
  move `gophoto` somewhere on your `PATH` (e.g. `/usr/local/bin`). On macOS,
  clear the download quarantine once: `xattr -c gophoto`.

  To check first that GitHub built the download from this repository's code,
  use the [GitHub CLI](https://cli.github.com) (`gh auth login` once):
  `gh attestation verify gophoto_*.tar.gz --repo billysbar/GoPhotoSort`
- **With Go 1.27.5+:** `go install github.com/billysbar/gophotosort/cmd/gophoto@latest`

The command is called `gophoto`. Check it works: `gophoto --version`

## Use

```bash
gophoto                                          # guided: asks two questions
gophoto sort ~/phone ~/Pictures/Library --preview  # see what would happen
gophoto sort ~/phone ~/Pictures/Library            # do it
```

| Command | What it does |
|---------|--------------|
| `sort <source> <library>` | Sort photos & videos into `YEAR/COUNTRY/CITY`, then remove duplicates of what was added, and empty folders |
| `scan <folder>` | Read-only: what's in a folder, how much has GPS, what `sort` would do |
| `dedupe <folder>` | Find and remove duplicate files (`--heic-pairs` for JPGs converted from a HEIC beside them) |
| `convert <source> <dest>` | Make a copy of a folder with HEIC/HEIF photos as JPEGs, e.g. [for a digital frame](#making-jpegs-for-a-digital-photo-frame) (the source is never changed) |
| `backup <source> <backup>` | Keep a copy of a folder [up to date](#keeping-a-backup-up-to-date) (adds missing files) |
| `fix-dates <folder>` | Fix photos stamped at exactly midnight, using the time in their EXIF data |
| `tidy <folder>` | Remove empty folders |
| `undo <library>` | Put files back where they were before the last command that changed the library |

Flags can go before or after the folders. Common ones: `-n/--preview`,
`-y/--yes` (don't ask), `--workers N`, `-v/--verbose`, `--offline`,
`--permanent` (delete instead of moving to the Trash).
Run `gophoto help <command>` for everything else, or see the
[command reference](docs/REFERENCE.md).

**Questions it may ask.** `sort` asks you to confirm before it starts. If a place
name is unclear, it asks for the country and city and remembers your answer.
Type `skip` to leave that photo to the later passes, or use `--yes` to never be
asked. Guided mode (`gophoto` on its own) never asks about places.

**Adding more photos later.** Use the same library again:
`gophoto sort ~/new-photos ~/Pictures/Library`. Photos it already has are
recognised and not added twice. Photos already filed aren't moved.

Folder names with spaces need quotes: `gophoto sort "/Volumes/My Drive/DCIM" ~/Pictures/Library`

## Making JPEGs for a digital photo frame

iPhones save photos as HEIC, which many digital frames, TVs and older computers
can't show. `convert` makes a second folder with JPEG versions and leaves your
originals alone:

```bash
gophoto convert ~/Pictures/Library/2024/japan ~/Pictures/Frame
```

| In your library (unchanged) | In `~/Pictures/Frame` |
|-----------------------------|-----------------------|
| `kyoto/2024-04-06-1722-kyoto.HEIC` | `kyoto/2024-04-06-1722-kyoto.jpg` (converted) |
| `kyoto/2024-04-06-1038-kyoto.jpg` | `kyoto/2024-04-06-1038-kyoto.jpg` (copied) |

Then copy `Frame` to the frame's memory card or USB stick. For each step in detail,
see [how to convert HEIC to JPG for a digital photo frame](docs/guides/heic-to-jpg-digital-photo-frame.md).

- **Pick one trip or year**, as above. Converting the whole library also copies
  its videos and every other file.
- **Run it again after adding photos** and only the new ones are converted. Add
  `--prune` to also remove photos you've since deleted from the library.
- **Photos keep their full size**, date and GPS location. Bear that in mind if you
  give the copies to someone else.
- **On Linux**, it needs ImageMagick 7 with HEIC support.

## Keeping a backup up to date

If you keep a copy of your photos on another disc, `backup` adds what is new
since last time, without copying everything again:

```bash
gophoto backup                                            # asks for both folders
gophoto backup /Volumes/Photos /Volumes/Backup --preview  # see what would be copied
gophoto backup /Volumes/Photos /Volumes/Backup            # do it
```

- **Nothing in the backup is replaced or removed.** A file that differs from its
  copy there is listed, for you to sort out.
- **Files are copied as they are**, not only photos, and HEIC photos stay HEIC.
- **Photos you've moved or renamed** are copied again, and the old copies stay.
- **It isn't a backup of a whole disc:** hidden folders, symbolic links and Apple
  Photos libraries are skipped.

## Privacy

No photos are ever uploaded. To turn GPS coordinates into a place name,
GoPhotoSort first checks a built-in list of about 200 cities. If that doesn't
match, it asks [OpenStreetMap Nominatim](https://nominatim.org), sending only the
coordinates, rounded to about 110 m, at most once per second. `sort` tells you
this once, before the first run that could look anything up.

That server is run on donations and shared by everyone, and its
[usage policy](https://operations.osmfoundation.org/policies/nominatim/)
discourages looking up large amounts of data. For a very big library, use
`--offline`, or set `GOPHOTO_NOMINATIM_URL` to another Nominatim server.

To keep everything on your computer, add `--offline` to any command or set
`GOPHOTO_OFFLINE=1`. Photos outside the built-in list are then sorted by
filename or date instead.

Each library keeps a log of changes for `undo`, in a hidden `.gophoto-log` folder. It
lists file, folder and place names, so delete it before sharing the library if that
matters. On Linux, removed photos stay in `.gophoto-trash` until you delete them.

Place names looked up online are © [OpenStreetMap contributors](https://www.openstreetmap.org/copyright),
available under the Open Database License.

## Configuration

| Environment variable | Purpose |
|----------------------|---------|
| `GOPHOTO_OFFLINE` | `1`, `true`, `yes` or `on`: never use the online geocoder. `0`, `false`, `no` or `off`: use it |
| `GOPHOTO_NOMINATIM_URL` | The `/reverse` address of another Nominatim server, e.g. `https://nominatim.example.org/reverse` |
| `GOPHOTO_USER_AGENT` | User-Agent sent to Nominatim (e.g. to add your contact address) |
| `GOPHOTO_LOCATIONS_DB` | Where your answers to "where is this?" prompts are saved (default: your user config folder, `gophoto/photo-locations.json`) |

## Supported platforms

macOS and Linux. Windows is untested. Photo formats include JPEG, HEIC/HEIF, PNG,
TIFF, WebP, AVIF and most RAW formats (CR2/CR3, NEF, ARW, DNG, ORF, RAF, RW2…);
videos include MOV, MP4, M4V, AVI, MKV, MTS/M2TS, 3GP and more. `.ts`, `.mod` and `.raw`
files are checked first, because other programs use those extensions too.

## More

- [Getting Started](docs/GETTING-STARTED.md): step-by-step guide for beginners
- [Sort photos into folders by location](docs/guides/sort-photos-into-folders-by-location.md)
- [Convert HEIC to JPG for a digital photo frame](docs/guides/heic-to-jpg-digital-photo-frame.md)
- [Command reference](docs/REFERENCE.md): every command and flag, and how sorting works
- [Architecture](docs/ARCHITECTURE.md): how the code is organised
- [Changelog](CHANGELOG.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

## License

MIT. See [LICENSE](LICENSE). Provided as-is with no warranty: back up first.

---

<h3 align="center">More apps by the same developer</h3>

<div align="center">

| App | What it is |
| :-- | :-- |
| 📸 **GoPhotoSort** *(this app)* | A command-line tool that sorts photos and videos into folders by location and date · open source |
| ✅ [**GoTodo**](https://github.com/billysbar/GoTodo) | A fast to-do list in the macOS menu bar · open source |
| 🔔 [**GoMeet**](https://github.com/billysbar/GoMeet) | Today's meetings in the menu bar, with alerts before each one · open source |
| 🔖 [**GoLLuM**](https://github.com/billysbar/GoLLuM) | A terminal tool that shows which Claude Code and Copilot CLI sessions need you, and where you were in each · open source |
| 🚦 [**GoNoGo**](https://usegonogo.com/) | A free Chrome and Edge extension that flags hotel listings that allow pets · closed source |

</div>
