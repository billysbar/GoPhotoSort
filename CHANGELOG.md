# Changelog

All notable changes are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [1.1.1] - 2026-12-29

### Changed
- The help for `backup` says what it is for: keeping a copy of a folder up to date.
- When place lookups fail, the summary of `sort` says how many photos were left in the
  source, and what to do.
- Photos from the same spot that are sorted at the same time need one place lookup,
  not one each.

### Fixed
- Photos from Kawasaki, Saitama, Kamakura, Otsu, Versailles, Oakland, Berkeley,
  Santa Monica and Jersey City are no longer filed under the big city next to them.
  With `--offline`, they are sorted by filename or date instead. Photos that are
  already in a library stay where they are.
- Your answers to "where is this?" are no longer lost when two sorts run at the same
  time, or when the computer stops while they are being saved.

## [1.1.0] - 2026-12-24

### Added
- `backup` copies the files that a backup folder doesn't have yet, such as new
  photos to a second disc. It never replaces or removes a file there, and lists
  the ones that differ.

## [1.0.0] - 2026-12-23

First public release.

### Added
- `sort` moves photos and videos into `YEAR/COUNTRY/CITY` folders, using their
  GPS location, then a place in the filename, then the date. A guided mode
  (`gophoto` with no arguments) asks for the folders instead.
- `scan` shows what is in a folder and changes nothing.
- `dedupe` removes identical files, and with `--heic-pairs` JPGs that are plain
  conversions of a HEIC beside them.
- `convert` makes a copy of a folder with HEIC photos as JPEGs. `--prune` removes
  copies whose original is gone.
- `fix-dates` corrects photos stamped at exactly midnight.
- Edit files (`.xmp`, `.aae`, `.thm`) move and are renamed with their photo or
  video.
- `undo` puts files back where they were before the last command, using a log
  that every command keeps in the library's `.gophoto-log` folder.
- `--preview` on every command that changes files. For `sort` it covers every
  pass, so it shows where each photo would end up.
- Removed files go to the Trash (on Linux and older macOS, a `.gophoto-trash`
  folder) unless you add `--permanent`.
- Installs with Homebrew: `brew install --cask billysbar/tap/gophoto`.
- Release downloads have a signed build attestation, to check that GitHub built
  them from this repository.
- Places outside the built-in list of cities are looked up with OpenStreetMap.
  Only rounded coordinates are sent, and `--offline` prevents it.

[Unreleased]: https://github.com/billysbar/GoPhotoSort/compare/v1.1.1...HEAD
[1.1.1]: https://github.com/billysbar/GoPhotoSort/compare/v1.1.0...v1.1.1
[1.1.0]: https://github.com/billysbar/GoPhotoSort/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/billysbar/GoPhotoSort/releases/tag/v1.0.0
