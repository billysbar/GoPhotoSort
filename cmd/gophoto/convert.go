package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// isHeicFile reports whether path is a HEIC/HEIF image that should be transcoded.
func isHeicFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".heic", ".heif":
		return true
	default:
		return false
	}
}

// findHeicConverter locates a usable HEIC→JPG converter, preferring the macOS
// built-in `sips` and falling back to ImageMagick's `magick`. It returns the
// converter kind ("sips" or "magick") or an error instructing the user to
// install ImageMagick.
func findHeicConverter() (string, error) {
	if _, err := exec.LookPath("sips"); err == nil {
		return "sips", nil
	}
	if _, err := exec.LookPath("magick"); err == nil {
		return "magick", nil
	}
	return "", fmt.Errorf("no HEIC converter found: install ImageMagick (`brew install imagemagick`) or run on macOS where `sips` is built in")
}

// convertHeicToJpg transcodes a single HEIC/HEIF file to JPEG at dst using the
// given converter kind. Both tools carry EXIF/orientation across.
func convertHeicToJpg(src, dst, kind string) error {
	var output []byte
	var err error
	switch kind {
	case "sips":
		output, err = toolCombinedOutput(toolLimit, "sips", "-s", "format", "jpeg", cliPathArg(src), "--out", cliPathArg(dst))
	case "magick":
		output, err = toolCombinedOutput(toolLimit, "magick", cliPathArg(src), cliPathArg(dst))
	default:
		return fmt.Errorf("unknown converter kind: %s", kind)
	}

	if err != nil {
		return fmt.Errorf("%s failed converting %s: %v\nOutput: %s", kind, filepath.Base(src), err, strings.TrimSpace(string(output)))
	}
	return nil
}

// preserveMetadata copies all metadata (GPS, timestamps, camera info) from the
// original HEIC into the converted JPEG with exiftool. This app organizes by GPS
// and date, so a converter that dropped those tags would silently break a later
// `sort`; sips preserves most EXIF and ImageMagick less reliably, so we copy the
// full tag set to be safe. Best-effort: callers treat a failure as a warning,
// not a fatal error — the JPEG is already written.
func preserveMetadata(src, dst string) error {
	// exiftool fills in %d, %f and so on in this name, and has no dependable way
	// to write a plain %, so a photo with one in its path goes by a link.
	if strings.Contains(src, "%") {
		dir, err := os.MkdirTemp("", appName+"-link-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		link := filepath.Join(dir, "photo"+filepath.Ext(src))
		if err := os.Symlink(absPath(src), link); err != nil {
			return err
		}
		src = link
	}

	output, err := toolCombinedOutput(toolLimit, "exiftool",
		"-TagsFromFile", cliPathArg(src),
		"-all:all",
		"-overwrite_original",
		cliPathArg(dst))
	if err != nil {
		return fmt.Errorf("exiftool metadata copy failed: %v (%s)", err, strings.TrimSpace(string(output)))
	}
	// It reports success even when it can't open the original.
	if strings.Contains(string(output), "Error opening file") {
		return fmt.Errorf("exiftool metadata copy failed: %s", firstLine(output))
	}
	return nil
}

// reserveTarget returns a destination path that collides with neither an
// existing file on disk nor a path already claimed earlier in this run, adding a
// -N suffix as needed and recording the choice in claimed. This prevents two
// source files that map to the same name (classically an iPhone `IMG.HEIC` plus
// its `IMG.JPG` sibling, both wanting `IMG.jpg`) from racing onto one path. Keys
// are lower-cased so the guard also holds on case-insensitive filesystems.
func reserveTarget(claimed map[string]bool, desired string) (string, error) {
	ext := filepath.Ext(desired)
	stem := strings.TrimSuffix(desired, ext)
	candidate := desired
	for i := 1; ; i++ {
		key := strings.ToLower(candidate)
		_, statErr := os.Stat(candidate)
		if statErr != nil && !os.IsNotExist(statErr) {
			return "", statErr // no other name would fare better
		}
		if !claimed[key] && statErr != nil {
			claimed[key] = true
			return candidate, nil
		}
		candidate = fmt.Sprintf("%s-%d%s", stem, i, ext)
	}
}

// processConvert mirrors sourcePath into destPath, transcoding HEIC/HEIF files
// to JPEG and copying every other file through unchanged. It is non-destructive:
// originals are never modified. Re-runs are idempotent — already-converted JPGs
// and byte-identical copies are skipped rather than duplicated. With runDedupe,
// identical photos in different source folders are mirrored once.
//
// Planning is fast on re-runs: a pass-through file whose mirrored copy has the
// same name, size and modification time (copies preserve the original's mtime)
// is skipped without reading either file. verify disables that shortcut and
// confirms every existing copy by content hash.
//
// With prune, mirror files that no source file accounts for (left behind when
// originals were moved, renamed or deleted) are removed afterwards. It runs
// before dedupe so dedupe can never keep a stale copy over a live one.
func (ses *session) processConvert(sourcePath, destPath string, workers int, dryRun, showProgress, runDedupe, verify bool, prune pruneMode) error {
	kind, err := findHeicConverter()
	if err != nil {
		return err
	}
	if !dryRun {
		release, err := lockFolders(destPath)
		if err != nil {
			return err
		}
		defer release()
		stopLog, err := ses.startChangeLog(destPath, destPath, "convert")
		if err != nil {
			return err
		}
		defer stopLog()
	}
	ses.brief = true
	defer func() { ses.brief = false }()
	ses.activeHeicConverter = kind
	outf("🔧 Using converter: %s\n", kind)

	if _, err := exec.LookPath("exiftool"); err == nil {
		ses.preserveMetadataEnabled = true
	} else {
		ses.preserveMetadataEnabled = false
		outln("⚠️  exiftool not found — converted JPEGs will rely on the converter's own metadata handling (GPS/dates may be lost)")
	}

	files, unreadable, err := ses.mirrorSources(sourcePath, showProgress)
	if err != nil {
		return err
	}
	plan := &mirrorPlan{
		ses: ses, source: sourcePath, dest: destPath, dryRun: dryRun, verify: verify,
		claimed: map[string]bool{}, expected: newMirrorExpectations(),
		conversions: &conversionFinder{}, failures: newFileFailures("convert"),
	}
	plan.build(files, runDedupe, showProgress)

	// Failures are reported after the dedupe pass. An unreadable source folder
	// is one: its files look missing, so prune must not run.
	jobErr := errors.Join(unreadable, plan.failures.errOrNil())
	if len(plan.jobs) > 0 {
		if err := ses.processJobsConcurrentlyWithProgress(plan.jobs, workers, showProgress); err != nil {
			var ff *fileFailures
			if !errors.As(err, &ff) {
				return err
			}
			// Some files failed; still dedupe what was written, then report.
			jobErr = errors.Join(jobErr, ff)
		}
	} else {
		outln("✅ Nothing to convert or copy.")
	}

	if prune != pruneOff {
		switch {
		case jobErr != nil:
			outln("\n⚠️  Prune skipped: some files failed to convert or copy. Fix those and re-run.")
		case stopRequested():
			return errInterrupted
		default:
			if err := ses.pruneMirror(sourcePath, destPath, len(files), plan.expected, prune, dryRun); err != nil {
				return err
			}
		}
	}
	if !runDedupe {
		return jobErr
	}
	err = ses.removeNewDuplicates(destPath, plan.jobs, workers, dryRun, showProgress)
	var ff *fileFailures
	if err != nil && !errors.As(err, &ff) {
		return err
	}
	return errors.Join(jobErr, err)
}

// sourceFile is a file that convert mirrors.
type sourceFile struct {
	path string
	info os.FileInfo
}

// mirrorSources lists the files to mirror. Pass-through (non-HEIC) files come
// before HEICs, so that a real `IMG.JPG` claims its name before `IMG.HEIC` is
// mapped to `IMG.jpg` and gets a -N instead. unreadable is the folders that
// couldn't be read.
func (ses *session) mirrorSources(source string, showProgress bool) (files []sourceFile, unreadable, err error) {
	tick := newTicker(showProgress)
	walked, err := ses.walkFiles(source, nil, func(path string, info os.FileInfo) error {
		// OS junk (".DS_Store", "._name" AppleDouble stubs on exFAT, stale
		// partial copies) is not user data: never mirror it, and never hand a
		// "._IMG.HEIC" stub to the converter.
		if isJunkFile(info.Name()) {
			return nil
		}
		files = append(files, sourceFile{path, info})
		if tick.due() {
			outf("\r🔍 Scanning source… %s files", formatNumber(len(files)))
		}
		return nil
	})
	tick.done()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to scan source: %v", err)
	}
	walked.print()
	outf("🔍 Found %s files in source\n", formatNumber(len(files)))
	sort.SliceStable(files, func(i, j int) bool {
		hi, hj := isHeicFile(files[i].path), isHeicFile(files[j].path)
		if hi != hj {
			return !hi // non-HEIC first
		}
		return files[i].path < files[j].path
	})
	return files, walked.unreadable.errOrNil(), nil
}

// mirrorPlan decides what convert does with each source file.
type mirrorPlan struct {
	ses            *session
	source, dest   string
	dryRun, verify bool

	// claimed guards against two source files resolving to the same destination
	// path within this run (see reserveTarget).
	claimed     map[string]bool
	expected    *mirrorExpectations
	conversions *conversionFinder

	jobs                       []WorkJob
	converts, copies, upToDate int
	failures                   *fileFailures
}

// build plans every file. With once, identical source files are mirrored once:
// copying every duplicate and letting the dedupe pass remove it again would
// repeat on every run.
func (p *mirrorPlan) build(files []sourceFile, once, showProgress bool) {
	p.readOlderConversions(files)
	duplicate := map[string]bool{}
	if once {
		paths, infos := make([]string, len(files)), make([]os.FileInfo, len(files))
		for i, f := range files {
			paths[i], infos[i] = f.path, f.info
		}
		duplicate = p.ses.redundantSources(paths, infos, p.mirrorDir, p.conversions)
	}
	if p.verify {
		outln("🔒 --verify: confirming existing copies by content hash (slower)")
	}
	tick := newTicker(showProgress)
	for i, f := range files {
		if tick.due() {
			outf("\r🔎 Planning %s/%s · %s unchanged · %s to copy · %s to convert",
				formatNumber(i), formatNumber(len(files)), formatNumber(p.upToDate),
				formatNumber(p.copies), formatNumber(p.converts))
		}
		if duplicate[f.path] {
			continue
		}
		add := p.addCopy
		if isHeicFile(f.path) {
			add = p.addConversion
		}
		if err := add(f); err != nil {
			p.failures.add(f.path, err)
		}
	}
	tick.done()
	outf("📝 %d to convert, %d to copy, %d already present (skipped)\n", p.converts, p.copies, p.upToDate)
	for _, heic := range slices.Sorted(maps.Keys(p.conversions.assumed)) {
		outf("⚠️  %s wasn't converted: there is a JPEG with its name, and the two couldn't be compared\n", heic)
	}
	if len(duplicate) > 0 {
		outf("⏭️  %d duplicates in the source are mirrored once\n", len(duplicate))
	}
}

// mirrorDir recreates the source subtree under dest.
func (p *mirrorPlan) mirrorDir(path string) string {
	if rel, err := filepath.Rel(p.source, filepath.Dir(path)); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.Join(p.dest, rel)
	}
	return p.dest
}

// conversionPath is where a HEIC's JPEG goes if nothing else has the name.
func (p *mirrorPlan) conversionPath(heic string) string {
	name := filepath.Base(heic)
	return filepath.Join(p.mirrorDir(heic), strings.TrimSuffix(name, filepath.Ext(name))+".jpg")
}

// readOlderConversions reads, in batches, what is needed to recognise JPEGs that
// don't have their original's modification time.
func (p *mirrorPlan) readOlderConversions(files []sourceFile) {
	var heics, jpgs []string
	for _, f := range files {
		if !isHeicFile(f.path) {
			continue
		}
		jpg := p.conversionPath(f.path)
		if _, err := os.Stat(jpg); err == nil && !sameMtime(f.info, jpg) {
			heics, jpgs = append(heics, f.path), append(jpgs, jpg)
		}
	}
	p.conversions.read(p.ses, append(heics, jpgs...))
}

// addConversion plans a HEIC, unless its JPEG is there already.
func (p *mirrorPlan) addConversion(f sourceFile) error {
	desired := p.conversionPath(f.path)
	if made := p.conversions.find(p.ses, f.path, f.info, desired, p.expected.has); made != "" {
		if !p.dryRun && !p.conversions.assumed[f.path] { // a guess mustn't look certain next time
			p.conversions.stamp(made, f.info)
		}
		p.expected.add(made)
		p.upToDate++
		return nil
	}
	if p.expected.has(desired) {
		// Another file's, perhaps in other case (IMG.JPG), which reserveTarget
		// wouldn't see on a case-sensitive disk.
		p.claimed[strings.ToLower(desired)] = true
	}
	if err := p.addJob(f, desired); err != nil {
		return err
	}
	p.converts++
	return nil
}

// addCopy plans a straight copy, unless it is there already.
func (p *mirrorPlan) addCopy(f sourceFile) error {
	destDir, name := p.mirrorDir(f.path), filepath.Base(f.path)
	// Fast path: an earlier run's copy (same name, size and mtime) is
	// unchanged, so skip it without reading either file.
	desired := filepath.Join(destDir, name)
	if !p.verify && !p.claimed[strings.ToLower(desired)] && sameSizeAndMtime(f.info, desired) {
		p.expected.add(desired)
		p.upToDate++
		return nil
	}
	// Otherwise resolveTargetPath skips byte-identical files already present
	// in dest (no -N), keeping copies idempotent too.
	target, alreadyPresent, err := p.ses.resolveTargetPath(f.path, destDir, name)
	if err != nil {
		return err
	}
	if alreadyPresent {
		// Confirmed identical by hash. Give the copy the original's mtime so
		// the next run's size+mtime fast path recognises it without hashing
		// (copies made by older versions did not preserve mtime). Content
		// is never touched; a failure here only costs speed next time.
		if !p.dryRun {
			_ = os.Chtimes(target, time.Now(), f.info.ModTime())
		}
		p.expected.add(target)
		p.upToDate++
		return nil
	}
	if err := p.addJob(f, target); err != nil {
		return err
	}
	p.copies++
	return nil
}

// addJob queues f to be written to desired, or to the next free -N name.
func (p *mirrorPlan) addJob(f sourceFile, desired string) error {
	target, err := reserveTarget(p.claimed, desired)
	if err != nil {
		return err
	}
	p.expected.add(target)
	p.jobs = append(p.jobs, WorkJob{
		PhotoPath:      f.path,
		DestPath:       target,
		SourceBasePath: p.source,
		JobType:        "convert",
		DryRun:         p.dryRun,
	})
	return nil
}

// removeNewDuplicates removes files that jobs wrote and that dest already had
// elsewhere, then empty folders. A preview wrote nothing, so it only says so.
func (ses *session) removeNewDuplicates(dest string, jobs []WorkJob, workers int, dryRun, showProgress bool) error {
	if dryRun {
		outf("\n🧹 New files that are already elsewhere in %s would be removed after conversion (skipped in preview)\n", dest)
		return nil
	}
	written := map[string]bool{}
	for _, j := range jobs {
		written[filepath.Clean(j.DestPath)] = true
	}
	added := func(path string) bool { return written[filepath.Clean(path)] }
	err := ses.processCleanWithConfirm(dest, false, false, workers, showProgress, false, added, nil)
	var ff *fileFailures
	if err != nil && !errors.As(err, &ff) {
		return fmt.Errorf("dedupe pass failed: %w", err)
	}
	if err := ses.cleanupEmptyDirectories(dest, false); err != nil {
		outf("⚠️  Could not clean up empty directories: %v\n", err)
	}
	return err
}

// redundantSources returns the source photos that don't need a mirror copy of
// their own because an identical one in the source gets one. In each identical
// group, files already in the mirror stay as they are; if there are none, the
// first path is mirrored. paths and infos are parallel; mirrorDir gives the
// folder a source file is mirrored into.
func (ses *session) redundantSources(paths []string, infos []os.FileInfo, mirrorDir func(string) string, conversions *conversionFinder) map[string]bool {
	taken := map[string]bool{} // names straight copies get, lower-cased
	bySize := map[int64][]int{}
	for i, p := range paths {
		if !isHeicFile(p) {
			taken[strings.ToLower(filepath.Join(mirrorDir(p), filepath.Base(p)))] = true
		}
		if ses.isMediaFile(p) {
			bySize[infos[i].Size()] = append(bySize[infos[i].Size()], i)
		}
	}
	redundant := map[string]bool{}
	for _, group := range bySize {
		if len(group) < 2 {
			continue
		}
		sort.Ints(group)
		mirrored := map[int]bool{}
		var candidates []int
		for _, i := range group {
			name := filepath.Base(paths[i])
			target := filepath.Join(mirrorDir(paths[i]), name)
			if isHeicFile(name) {
				target = strings.TrimSuffix(target, filepath.Ext(name)) + ".jpg"
				if taken[strings.ToLower(target)] {
					continue // shares its name with a JPG, so its mirror can't be recognised
				}
				mirrored[i] = conversions.isOf(ses, paths[i], infos[i], target)
			} else {
				mirrored[i] = sameSizeAndMtime(infos[i], target)
			}
			candidates = append(candidates, i)
		}
		allMirrored := true
		for _, i := range candidates {
			allMirrored = allMirrored && mirrored[i]
		}
		if len(candidates) < 2 || allMirrored {
			continue // nothing to save, so don't read the files
		}
		same := map[string][]int{} // content and type -> files
		for _, i := range candidates {
			if stopRequested() {
				return nil
			}
			hash, err := ses.calculateFileHash(paths[i])
			if err != nil {
				continue // mirrored normally; a real problem is reported there
			}
			key := fmt.Sprintf("%s %v", hash, isHeicFile(paths[i]))
			same[key] = append(same[key], i)
		}
		for _, files := range same {
			keep := -1
			for _, i := range files {
				if mirrored[i] {
					keep = i
					break
				}
			}
			if keep < 0 {
				keep = files[0]
			}
			for _, i := range files {
				if i != keep && !mirrored[i] {
					redundant[paths[i]] = true
				}
			}
		}
	}
	return redundant
}

// runConvertJob handles a single "convert" WorkJob: it ensures the destination
// directory exists, then transcodes HEIC/HEIF sources to JPEG or copies any
// other file through unchanged.
func (ses *session) runConvertJob(job WorkJob) (msg, warning string, err error) {
	if job.DryRun {
		if isHeicFile(job.PhotoPath) {
			return fmt.Sprintf("Would convert to %s (dry run)", job.DestPath), "", nil
		}
		return fmt.Sprintf("Would copy to %s (dry run)", job.DestPath), "", nil
	}

	if err := os.MkdirAll(filepath.Dir(job.DestPath), 0755); err != nil {
		return "", "", err
	}

	if isHeicFile(job.PhotoPath) {
		return ses.convertHeicAtomically(job.PhotoPath, job.DestPath)
	}

	if err := copyFileAtomic(job.PhotoPath, job.DestPath); err != nil {
		return "", "", err
	}
	return "Copied", "", nil
}

// convertHeicAtomically converts into a temp file next to dst and renames it
// into place only once conversion (and metadata copy) has finished. An
// interrupted or failed conversion therefore never leaves a partial JPEG at
// dst — which matters because re-runs skip any HEIC whose .jpg already exists.
func (ses *session) convertHeicAtomically(src, dst string) (msg, warning string, err error) {
	tmp, err := os.CreateTemp(filepath.Dir(dst), partialPrefix+"*"+partialSuffix+".jpg")
	if err != nil {
		return "", "", err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	os.Remove(tmpPath) // converters create the output themselves
	defer os.Remove(tmpPath)

	if err := convertHeicToJpg(src, tmpPath, ses.activeHeicConverter); err != nil {
		return "", "", err
	}
	// Copy the original's metadata (GPS/dates/camera) into the JPEG so a later
	// `sort` can still organize it. Best-effort: a metadata failure is a
	// warning, not a job failure.
	if ses.preserveMetadataEnabled {
		if err := preserveMetadata(src, tmpPath); err != nil {
			warning = fmt.Sprintf("the JPEG may lack the photo's date and location (%v)", err)
		}
	}
	// The original's modification time tells the next run whose conversion this
	// is. Without it that takes longer (see conversionFinder).
	if info, err := os.Stat(src); err == nil {
		_ = os.Chtimes(tmpPath, time.Now(), info.ModTime())
	}
	if err := renameNoReplace(tmpPath, dst); err != nil {
		return "", "", fmt.Errorf("failed to finalize %s: %v", dst, err)
	}
	return "Converted to JPEG", warning, nil
}

// mtimeTolerance absorbs filesystem timestamp precision when comparing a copy's
// mtime with its original's (FAT stores 2-second steps; exFAT 10 ms).
const mtimeTolerance = 2 * time.Second

// sameSizeAndMtime reports whether dst is a regular file with src's size and
// (within mtimeTolerance) its modification time — i.e. an unchanged copy made
// by an earlier run, since copies preserve the original's mtime.
func sameSizeAndMtime(src os.FileInfo, dst string) bool {
	info, err := os.Lstat(dst)
	return err == nil && info.Mode().IsRegular() && info.Size() == src.Size() && sameMtime(src, dst)
}

// sameMtime reports whether dst has src's modification time, within
// mtimeTolerance.
func sameMtime(src os.FileInfo, dst string) bool {
	info, err := os.Lstat(dst)
	return err == nil && info.ModTime().Sub(src.ModTime()).Abs() < mtimeTolerance
}

// ticker rate-limits a single-line progress display.
type ticker struct {
	enabled bool
	next    time.Time
	shown   bool
}

func newTicker(enabled bool) *ticker { return &ticker{enabled: enabled} }

// due reports whether it is time to redraw the progress line.
func (t *ticker) due() bool {
	if !t.enabled {
		return false
	}
	now := time.Now()
	if now.Before(t.next) {
		return false
	}
	t.next = now.Add(500 * time.Millisecond)
	t.shown = true
	return true
}

// done clears the progress line, if one was drawn.
func (t *ticker) done() {
	if t.shown {
		fmt.Print("\r\033[K")
		t.shown = false
	}
}
