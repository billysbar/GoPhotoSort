package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// NoGPSError means the GPS pass can't place a file, because it has no usable
// GPS place or no date. The file is staged for the later passes.
type NoGPSError struct {
	File string
	Err  error
}

// DeferredPromptJob represents a file that needs user prompts
type DeferredPromptJob struct {
	MediaPath      string
	SourceBasePath string // for staging to NO-GPS with the source-relative path
	Place          place  // what the lookup found; incomplete
	Lat            float64
	Lon            float64
	Date           time.Time
	DestPath       string
	DryRun         bool
}

// verbosef prints diagnostic detail only when not in quietMode or brief.
func (ses *session) verbosef(format string, args ...interface{}) {
	if !ses.quietMode && !ses.brief {
		outf(format, args...)
	}
}

// displayPath shortens p to a library-relative path in quietMode.
func (ses *session) displayPath(p string) string {
	if ses.quietMode && ses.sortLibrary != "" && isWithin(p, ses.sortLibrary) {
		if rel, err := filepath.Rel(ses.sortLibrary, p); err == nil {
			return rel
		}
	}
	return p
}

// placementLine is the one-line result for a placed file, used in quietMode:
// "📷 IMG_1.jpg → 2024/japan/tokyo/2024-04-03-1830-tokyo.jpg".
func (ses *session) placementLine(src, finalPath string, outcome placeOutcome) string {
	icon := "📷"
	if ses.isVideoFile(src) {
		icon = "🎥"
	}
	name, dst := filepath.Base(src), ses.displayPath(finalPath)
	switch outcome {
	case placeInPlace:
		return fmt.Sprintf("%s %s already in place: %s\n", icon, name, dst)
	case placeAlreadyPresent:
		return fmt.Sprintf("%s %s already in library: %s\n", icon, name, dst)
	default:
		return fmt.Sprintf("%s %s → %s\n", icon, name, dst)
	}
}

// mediaLogMutex serializes the per-file log block emitted by
// processMediaFileInternal so concurrent workers print one self-contained block
// per file instead of interleaving lines (the location/destination lines carry
// no filename, so interleaved output is impossible to attribute).
var mediaLogMutex sync.Mutex

func (e *NoGPSError) Error() string {
	return fmt.Sprintf("no GPS data in %s: %v", e.File, e.Err)
}

// isNoGPSError checks if the error is due to missing GPS data
func isNoGPSError(err error) bool {
	var noGPS *NoGPSError
	return errors.As(err, &noGPS)
}

// moveFileWithoutGPS moves a file the GPS pass could not place into the
// library's NO-GPS staging directory, preserving its path relative to the
// source so later passes (and the user) can still see where it came from.
func (ses *session) moveFileWithoutGPS(sourcePath, sourceBasePath, destBasePath string, dryRun bool) error {
	sourceFileName := filepath.Base(sourcePath)
	sourceDir := filepath.Dir(sourcePath)

	relativeDir := ""
	if sourceBasePath != "" {
		if rel, err := filepath.Rel(sourceBasePath, sourceDir); err == nil && rel != "." && rel != ".." &&
			!strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			relativeDir = rel
		}
	} else if base := filepath.Base(sourceDir); base != "." && base != string(filepath.Separator) {
		relativeDir = base
	}

	// No usable structure: group by the year in the filename, if any.
	if relativeDir == "" {
		if date, err := extractDateFromFilename(sourceFileName); err == nil {
			year := strings.SplitN(date, "-", 2)[0]
			if ses.isVideoFile(sourcePath) {
				relativeDir = filepath.Join("VIDEO-FILES", year)
			} else {
				relativeDir = year
			}
		}
	}

	destDir := filepath.Join(noGPSDir(destBasePath), relativeDir)

	fileIcon := "📷"
	if ses.isVideoFile(sourcePath) {
		fileIcon = "🎥"
	}

	return WithBatchLocks([]string{destDir}, func() error {
		finalPath, outcome, err := ses.placeFile(sourcePath, destDir, sourceFileName, dryRun)
		if err != nil {
			return fmt.Errorf("failed to move %s to NO-GPS directory: %v", sourceFileName, err)
		}
		if ses.quietMode {
			return nil // the pass that places it, or the summary, reports it
		}
		prefix := ""
		if dryRun {
			prefix = "[DRY RUN] "
		}
		switch outcome {
		case placeInPlace:
			outf("%s %sNo GPS place or date - already in NO-GPS: %s\n", fileIcon, prefix, finalPath)
		case placeAlreadyPresent:
			outf("%s %sNo GPS place or date - identical copy already in NO-GPS: %s\n", fileIcon, prefix, finalPath)
		default:
			outf("%s %sNo GPS place or date - moved %s to: %s\n", fileIcon, prefix, sourceFileName, finalPath)
		}
		return nil
	})
}

// processPhotosWithProgress runs the GPS pass: GPS files are placed in the
// library, the rest staged in NO-GPS; files needing a location prompt are
// handled sequentially afterwards.
func (ses *session) processPhotosWithProgress(sourcePath, destPath string, workers int, dryRun bool, showProgress bool) error {
	ses.verbosef("🔍 Scanning for photos and videos...\n")

	ses.deferredPromptMutex.Lock()
	ses.deferredPromptJobs = nil
	ses.deferredPromptMutex.Unlock()

	poolErr := ses.processPhotosConcurrently(sourcePath, destPath, workers, dryRun, showProgress)
	var ff *fileFailures
	if poolErr != nil && !errors.As(poolErr, &ff) {
		return poolErr // cancelled or fatal: don't start prompting
	}

	// Per-file failures in the pool must not strand the deferred files:
	// place them too, then report both sets of failures together.
	var deferredErr error
	if len(ses.deferredPromptJobs) > 0 && !dryRun && !stopRequested() {
		outf("\n🔄 Phase 2: Processing %d files requiring user input...\n", len(ses.deferredPromptJobs))
		deferredErr = ses.processDeferredPromptJobs()
	}
	return errors.Join(poolErr, deferredErr)
}

// processDeferredPromptJobs places files whose lookup found no town or no
// country, prompting once per distinct location. Placement goes through the same
// path as the GPS pass (VIDEO-FILES routing, idempotent placeFile).
func (ses *session) processDeferredPromptJobs() error {
	outf("💬 Processing files requiring user input (no progress bar)...\n\n")

	failures := newFileFailures("location prompts")
	locationCache := make(map[place]place)
	skippedLocations := make(map[place]bool)
	promptsWork := !ses.nonInteractive // false once stdin fails: stop asking
	placed, staged := 0, 0

	// stage moves a file the user didn't place into NO-GPS, as --yes does, so
	// the filename and date passes can still place it.
	stage := func(job DeferredPromptJob) {
		if err := ses.moveFileWithoutGPS(job.MediaPath, job.SourceBasePath, job.DestPath, false); err != nil {
			failures.add(job.MediaPath, err)
			return
		}
		staged++
	}

	for i, job := range ses.deferredPromptJobs {
		if interrupted.Load() {
			return errInterrupted
		}
		outf("📁 File %d/%d: %s\n", i+1, len(ses.deferredPromptJobs), filepath.Base(job.MediaPath))

		loc, cached := locationCache[job.Place]
		if cached {
			outf("🧠 Using your earlier answer: %s\n", loc)
		} else {
			if !promptsWork || skippedLocations[job.Place] {
				stage(job)
				continue
			}
			country, city, err := ses.promptForLocation(job.Place, job.MediaPath, job.Lat, job.Lon)
			if err != nil {
				if errors.Is(err, errLocationSkipped) {
					skippedLocations[job.Place] = true
				} else {
					outf("⚠️  Can't read your answer (%v): staging this and the remaining files\n", err)
					promptsWork = false
				}
				stage(job)
				outln()
				continue
			}
			loc = newPlace(country, city)
			locationCache[job.Place] = loc
		}

		year := job.Date.Format("2006")
		destDir := libraryDir(job.DestPath, year, loc.Country, loc.City, ses.isVideoFile(job.MediaPath))
		newFilename := generateFilenameWithTime(job.MediaPath, job.Date, loc.City)

		finalPath, outcome, err := ses.placeFile(job.MediaPath, destDir, newFilename, false)
		if err != nil {
			failures.add(job.MediaPath, err)
			continue
		}
		placed++
		if outcome == placeMoved {
			outf("✅ Moved to: %s\n\n", finalPath)
		} else {
			outf("⏭️  Already in library: %s\n\n", finalPath)
		}
	}

	outf("🎉 Phase 2 complete: placed %d of %d files requiring user input", placed, len(ses.deferredPromptJobs))
	if staged > 0 {
		outf(", staged %d in %s for the filename and date passes", staged, noGPSDirName)
	}
	outln()
	return failures.errOrNil()
}

func (ses *session) processPhotosConcurrently(sourcePath, destPath string, workers int, dryRun bool, showProgress bool) error {
	ses.verbosef("🔍 Scanning media files from: %s\n", sourcePath)
	ses.verbosef("📁 Destination: %s\n", destPath)

	// Never rescan the destination library if it lives inside the source.
	library := absPath(destPath)
	paths, walked, err := ses.mediaFilesUnder(sourcePath, func(path string) bool { return absPath(path) == library })
	if err != nil {
		return err
	}
	walked.print()

	jobs := make([]WorkJob, len(paths))
	for i, path := range paths {
		jobs[i] = WorkJob{
			PhotoPath:      path,
			DestPath:       destPath,
			SourceBasePath: sourcePath,
			JobType:        "process",
			DryRun:         dryRun,
		}
	}

	if len(jobs) == 0 {
		outln("📭 No media files found to process")
		return walked.unreadable.errOrNil()
	}

	photoCount := 0
	videoCount := 0
	for _, job := range jobs {
		if ses.isVideoFile(job.PhotoPath) {
			videoCount++
		} else {
			photoCount++
		}
	}

	outf("📝 Found %d media files to process (%d photos, %d videos)\n", len(jobs), photoCount, videoCount)

	defer ses.prefetchMeta(paths, workers)()

	// Process jobs concurrently
	return joinFailures(walked.unreadable.errOrNil(), ses.processJobsConcurrentlyWithProgress(jobs, workers, showProgress))
}

// photoExtensions are image formats the organizer places. Formats here are
// moved into the library; anything else is left where it is.
var photoExtensions = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".heic": true, ".heif": true,
	".tiff": true, ".tif": true, ".gif": true, ".webp": true, ".bmp": true,
	".avif": true, ".jxl": true,
	// RAW formats
	".dng": true, ".cr2": true, ".cr3": true, ".crw": true, ".nef": true, ".nrw": true,
	".arw": true, ".srf": true, ".sr2": true, ".orf": true, ".rw2": true, ".raf": true,
	".srw": true, ".pef": true, ".3fr": true, ".fff": true, ".iiq": true, ".k25": true,
	".kdc": true, ".dcr": true, ".mrw": true, ".raw": true, ".x3f": true, ".erf": true,
	".mef": true, ".mos": true,
}

// videoExtensions are video formats the organizer places.
var videoExtensions = map[string]bool{
	".mp4": true, ".mov": true, ".avi": true, ".mkv": true, ".wmv": true, ".flv": true,
	".webm": true, ".m4v": true, ".3gp": true, ".3g2": true, ".mts": true, ".m2ts": true,
	".ts": true, ".mxf": true, ".asf": true, ".rm": true, ".rmvb": true, ".vob": true,
	".ogv": true, ".dv": true, ".qt": true, ".mpg": true, ".mpeg": true, ".m2v": true,
	".mod": true, ".tod": true,
}

func (ses *session) isPhotoFile(path string) bool {
	return !isAppleDouble(path) && photoExtensions[strings.ToLower(filepath.Ext(path))] && ses.contentFitsExtension(path)
}

func (ses *session) isVideoFile(path string) bool {
	return !isAppleDouble(path) && videoExtensions[strings.ToLower(filepath.Ext(path))] && ses.contentFitsExtension(path)
}

// isAppleDouble reports whether path is a macOS "._name" AppleDouble file:
// a small metadata companion (extended attributes, Finder info) that macOS
// writes next to each file on exFAT/FAT/network volumes. It has the photo's
// extension but contains no image data, and macOS moves it along with its
// file, so it must never be sorted, renamed or deduplicated as media.
func isAppleDouble(path string) bool {
	return strings.HasPrefix(filepath.Base(path), "._")
}

func (ses *session) isMediaFile(path string) bool {
	return ses.isPhotoFile(path) || ses.isVideoFile(path)
}

func (ses *session) processMediaFileInternal(mediaPath, sourceBasePath, destBasePath string, dryRun bool) error {
	fileIcon := "📷"
	if ses.isVideoFile(mediaPath) {
		fileIcon = "🎥"
	}

	// Buffer this file's output and flush it as one block on return, so
	// concurrent workers don't interleave a file's processing/location/
	// destination lines with another file's. (See mediaLogMutex.)
	var out strings.Builder
	defer func() {
		mediaLogMutex.Lock()
		outf("%s", out.String())
		mediaLogMutex.Unlock()
	}()

	dryPrefix := ""
	if dryRun {
		dryPrefix = "[DRY RUN] "
	}
	if !ses.quietMode {
		fmt.Fprintf(&out, "%s %s%s\n", fileIcon, dryPrefix, mediaPath)
	}

	meta := ses.readMediaMeta(mediaPath)
	if meta.IsScreenshot {
		// Screenshots are not photos of a place: keep them apart from the
		// YEAR/COUNTRY/CITY library, under their original name.
		finalPath, err := ses.placeScreenshot(mediaPath, destBasePath, dryRun)
		if err != nil {
			return err
		}
		if ses.quietMode {
			fmt.Fprintf(&out, "🖼️  %s → %s\n", filepath.Base(mediaPath), ses.displayPath(finalPath))
		} else {
			fmt.Fprintf(&out, "   🖼️  %sScreenshot → %s\n", dryPrefix, finalPath)
		}
		return nil
	}
	if meta.ReadErr != nil {
		return fmt.Errorf("left where it is: %w", meta.ReadErr)
	}
	if !meta.HasGPS {
		return &NoGPSError{File: mediaPath, Err: meta.GPSErr}
	}
	lat, lon := meta.Lat, meta.Lon

	location, err := ses.getLocationFromCoordinates(lat, lon)
	if errors.Is(err, errNoAddress) {
		// GPS present but resolves to no place (open sea, offline miss):
		// stage it so the filename/date passes can still place it.
		return &NoGPSError{File: mediaPath, Err: err}
	}
	if err != nil {
		if !errors.Is(err, errInterrupted) {
			ses.lookupsFailed.Add(1)
		}
		return fmt.Errorf("failed to get location for %s: %v", filepath.Base(mediaPath), err)
	}

	if !ses.quietMode {
		fmt.Fprintf(&out, "   📍 %s (near %.2f, %.2f)\n", location, lat, lon)
	}

	date := meta.Date
	if meta.DateErr != nil {
		// No capture date stored. The name or folder may have one; if not,
		// there is no year to file the photo under, so stage it.
		day, err := ses.sortDate(mediaPath)
		if err != nil {
			return &NoGPSError{File: mediaPath, Err: err}
		}
		if date, err = ses.captureTimeOn(mediaPath, day); err != nil {
			return err
		}
	}

	country, city := location.Country, location.City
	if !location.complete() {
		if dryRun {
			// Preview can't ask; report the file as staged, which is what
			// --yes or a skipped prompt does with it.
			if !ses.nonInteractive {
				fmt.Fprintf(&out, "🤔 sort would ask you for the place of %s (the lookup found only %s); shown here as if you skip it\n", filepath.Base(mediaPath), location)
			}
			return &NoGPSError{File: mediaPath, Err: fmt.Errorf("the lookup found only %s", location)}
		} else {
			ses.deferredPromptMutex.Lock()
			ses.deferredPromptJobs = append(ses.deferredPromptJobs, DeferredPromptJob{
				MediaPath:      mediaPath,
				Place:          location,
				Lat:            lat,
				Lon:            lon,
				Date:           date,
				DestPath:       destBasePath,
				SourceBasePath: sourceBasePath,
				DryRun:         dryRun,
			})
			ses.deferredPromptMutex.Unlock()
			if ses.quietMode {
				fmt.Fprintf(&out, "%s %s: place name needs your input (asked after this pass)\n", fileIcon, filepath.Base(mediaPath))
			} else {
				fmt.Fprintf(&out, "   ⏸️  Deferred for user input: %s\n", filepath.Base(mediaPath))
			}
			return nil
		}
	}

	newFilename := generateFilenameWithTime(mediaPath, date, city)
	newDir := libraryDir(destBasePath, date.Format("2006"), country, city, ses.isVideoFile(mediaPath))

	// Directory lock serialises name resolution + move for files heading to the
	// same folder, so two workers can't both claim the same free name.
	return WithBatchLocks([]string{newDir}, func() error {
		finalPath, outcome, err := ses.placeFile(mediaPath, newDir, newFilename, dryRun)
		if err != nil {
			if permErr, ok := err.(*PermissionError); ok {
				handlePermissionError(permErr)
			}
			return fmt.Errorf("failed to place %s: %v", mediaPath, err)
		}
		if ses.quietMode {
			out.WriteString(ses.placementLine(mediaPath, finalPath, outcome))
			return nil
		}
		switch outcome {
		case placeInPlace:
			fmt.Fprintf(&out, "   ⏭️  already in place: %s\n", finalPath)
		case placeAlreadyPresent:
			fmt.Fprintf(&out, "   ⏭️  already in library: %s\n", finalPath)
		default:
			fmt.Fprintf(&out, "   ✅ → %s\n", finalPath)
		}
		return nil
	})
}

// sortedKeys returns a map's keys in sorted order, for stable output.
func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
