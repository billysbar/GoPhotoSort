package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// heic-pairs: find JPGs that are conversions of a HEIC sitting next to them.
//
// iPhones export HEIC photos as JPEG when transferring to a computer, so a
// library can hold both IMG.HEIC and a JPG made from it. `convert` then puts
// two JPEGs of the same picture in the mirror: the copied JPG and a fresh
// conversion of the HEIC. The HEIC is the original; the JPG adds nothing.
//
// A JPG is only treated as a conversion when ALL of these hold:
//   - same folder and same capture time to the sub-second as a HEIC;
//   - same pixel dimensions, or the same rotated by 90°;
//   - nothing in the JPG says it was edited since (editedSince);
//   - a colour thumbnail comparison shows the same picture.
// Anything else (an edited or cropped export) is reported for review, never
// removed.

// The largest colour differences (0-255) between 64x64 thumbnails still treated
// as the same picture: over the whole picture, and over any one small area, so
// that a retouched detail isn't averaged away. Measured on 22 iPhone photos:
// conversions were at most 2.8 and 12.2. A black-and-white copy was at least
// 11.5 and 41, a retouched patch 1.4 and 19, and a small brightness or
// contrast change 3.7 and 7. A very slight colour change can still pass.
const (
	heicPairMaxDiff     = 3.5
	heicPairMaxAreaDiff = 15.0

	thumbnailSize = 64
	thumbnailArea = 4 // the small areas are 4x4 thumbnail pixels
)

type heicPairFile struct {
	Path          string
	DateTime      string
	SubSec        string
	Width, Height int
	Modified      string // EXIF ModifyDate
	Software      string
	AsCompared    DuplicateFile // size and time before the pictures are compared
}

// editedSince returns why jpg looks edited rather than just converted from
// heic, or "". A plain conversion copies both of these tags unchanged.
func editedSince(heic, jpg heicPairFile) string {
	if jpg.Modified != "" && jpg.Modified != heic.Modified && jpg.Modified != jpg.DateTime {
		return "modified later (" + jpg.Modified + ")"
	}
	if jpg.Software != "" && jpg.Software != heic.Software {
		return "saved by " + jpg.Software
	}
	return ""
}

// heicPair is a JPG judged to be a conversion of a HEIC.
type heicPair struct {
	HEIC, JPG string
	Diff      float64
	// The two files as they were when compared, to notice later changes.
	heicFile, jpgFile DuplicateFile
}

// heicPairReview is a JPG taken at the same moment as a HEIC that does not
// look like a plain conversion (edited, cropped, different picture).
type heicPairReview struct {
	HEIC, JPG string
	Reason    string
}

func isJPEGFile(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".jpg", ".jpeg":
		return true
	}
	return false
}

// readHeicPairCandidates reads capture time and size of every HEIC and JPG
// under dir with a single exiftool process.
func (ses *session) readHeicPairCandidates(dirs ...string) ([]heicPairFile, error) {
	if ses.sortPlan != nil {
		return ses.readPlannedHeicCandidates(dirs)
	}
	args := []string{"-j", "-q", "-q", "-r",
		"-ext", "heic", "-ext", "heif", "-ext", "jpg", "-ext", "jpeg",
		"-i", screenshotsDirName, "-i", "SYMLINKS"}
	args = append(args, heicPairTags...)
	for _, d := range dirs {
		args = append(args, cliPathArg(d))
	}
	out, err := toolOutput(toolScanLimit, "exiftool", args...)
	var exitErr *exec.ExitError
	if err != nil && !(errors.As(err, &exitErr) && len(out) > 0) {
		return nil, fmt.Errorf("exiftool scan of %d folder(s) failed: %v", len(dirs), err)
	}
	if len(strings.TrimSpace(string(out))) == 0 {
		return nil, nil
	}
	var recs []map[string]interface{}
	if err := json.Unmarshal(out, &recs); err != nil {
		return nil, fmt.Errorf("could not parse exiftool output: %v", err)
	}
	// exiftool's own search enters folders that walkFiles stays out of.
	inOffLimits := func(p string) bool {
		for _, d := range dirs {
			d = strings.TrimSuffix(cliPathArg(d), "/")
			if strings.HasPrefix(p, d+"/") && !underOffLimitsDir(p, d) {
				return false
			}
		}
		return true
	}
	var files []heicPairFile
	for _, r := range recs {
		p, _ := r["SourceFile"].(string)
		if p == "" || inOffLimits(p) || isAppleDouble(p) || isJunkFile(filepath.Base(p)) {
			continue
		}
		if f, ok := ses.newHeicPairFile(p, r); ok {
			files = append(files, f)
		}
	}
	return files, nil
}

// readPlannedHeicCandidates is readHeicPairCandidates in a preview, where
// exiftool can't search the folders because the files aren't in them yet.
func (ses *session) readPlannedHeicCandidates(dirs []string) ([]heicPairFile, error) {
	seen := map[string]bool{}
	var paths []string
	for _, d := range dirs {
		_, err := ses.walkFiles(d, nil, func(path string, _ os.FileInfo) error {
			if (isHeicFile(path) || isJPEGFile(path)) && !seen[path] {
				seen[path] = true
				paths = append(paths, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	var files []heicPairFile
	for len(paths) > 0 {
		if stopRequested() {
			return nil, errInterrupted
		}
		n := min(200, len(paths))
		records := ses.exiftoolRecords(heicPairTags, paths[:n])
		for _, p := range paths[:n] {
			if r, ok := records[p]; ok {
				if f, ok := ses.newHeicPairFile(p, r); ok {
					files = append(files, f)
				}
			}
		}
		paths = paths[n:]
	}
	return files, nil
}

// heicPairTags are the exiftool options that read what newHeicPairFile needs.
var heicPairTags = []string{"-DateTimeOriginal", "-SubSecTimeOriginal", "-ImageWidth", "-ImageHeight",
	"-ModifyDate", "-Software"}

// newHeicPairFile makes a heicPairFile from exiftool's record of p. ok is
// false if the file has gone since.
func (ses *session) newHeicPairFile(p string, r map[string]interface{}) (f heicPairFile, ok bool) {
	f = heicPairFile{
		Path:     p,
		DateTime: fmt.Sprint(valueOr(r["DateTimeOriginal"], "")),
		SubSec:   fmt.Sprint(valueOr(r["SubSecTimeOriginal"], "")),
		Modified: fmt.Sprint(valueOr(r["ModifyDate"], "")),
		Software: fmt.Sprint(valueOr(r["Software"], "")),
	}
	w, _ := jsonFloat(r["ImageWidth"])
	h, _ := jsonFloat(r["ImageHeight"])
	f.Width, f.Height = int(w), int(h)
	info, err := ses.lstatPlanned(p)
	if err != nil {
		return heicPairFile{}, false
	}
	f.AsCompared = DuplicateFile{Path: p, Size: info.Size(), ModTime: info.ModTime()}
	return f, true
}

func valueOr(v interface{}, def string) interface{} {
	if v == nil {
		return def
	}
	return v
}

// groupHeicPairCandidates returns, per (folder, capture instant), the HEICs
// and JPGs taken at that moment. Files without a sub-second time are left
// out: a whole-second match alone is not specific enough.
func groupHeicPairCandidates(files []heicPairFile) [][2][]heicPairFile {
	type key struct{ dir, dt, sub string }
	groups := map[key]*[2][]heicPairFile{}
	var order []key
	for _, f := range files {
		if f.DateTime == "" || f.SubSec == "" || strings.HasPrefix(f.DateTime, "0000") {
			continue
		}
		k := key{filepath.Dir(f.Path), f.DateTime, f.SubSec}
		g, ok := groups[k]
		if !ok {
			g = &[2][]heicPairFile{}
			groups[k] = g
			order = append(order, k)
		}
		if isHeicFile(f.Path) {
			g[0] = append(g[0], f)
		} else if isJPEGFile(f.Path) {
			g[1] = append(g[1], f)
		}
	}
	var out [][2][]heicPairFile
	for _, k := range order {
		if g := groups[k]; len(g[0]) > 0 && len(g[1]) > 0 {
			out = append(out, *g)
		}
	}
	return out
}

func sameOrRotatedSize(a, b heicPairFile) bool {
	if a.Width == 0 || a.Height == 0 {
		return false
	}
	return (a.Width == b.Width && a.Height == b.Height) || (a.Width == b.Height && a.Height == b.Width)
}

// colour is one thumbnail pixel: red, green and blue, 0-255.
type colour [3]float64

// sRGBProfile is macOS's sRGB profile. HEICs are usually Display P3 and JPGs
// often sRGB, so both are converted to sRGB before their colours are compared.
const sRGBProfile = "/System/Library/ColorSync/Profiles/sRGB Profile.icc"

// readThumbnail renders a small square sRGB thumbnail of any image the
// converter can read (HEIC included), via a temporary PNG.
func (ses *session) readThumbnail(src string) ([][]colour, error) {
	tmp, err := os.CreateTemp("", appName+"-thumb-*.png")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath)

	side := strconv.Itoa(thumbnailSize)
	var out []byte
	switch ses.activeHeicConverter {
	case "magick":
		out, err = toolCombinedOutput(toolLimit, "magick", cliPathArg(ses.realPath(src)), "-colorspace", "sRGB", "-resize", side+"x"+side+"!", cliPathArg(tmpPath))
	default:
		args := []string{"-s", "format", "png", "-z", side, side}
		if _, err := os.Stat(sRGBProfile); err == nil {
			args = append(args, "-m", sRGBProfile)
		}
		out, err = toolCombinedOutput(toolLimit, "sips", append(args, cliPathArg(ses.realPath(src)), "--out", cliPathArg(tmpPath))...)
	}
	if err != nil {
		return nil, fmt.Errorf("thumbnail of %s failed: %v (%s)", filepath.Base(src), err, strings.TrimSpace(string(out)))
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("thumbnail of %s unreadable: %v", filepath.Base(src), err)
	}
	return colourMatrix(img), nil
}

func colourMatrix(img image.Image) [][]colour {
	b := img.Bounds()
	m := make([][]colour, b.Dy())
	for y := range m {
		m[y] = make([]colour, b.Dx())
		for x := range m[y] {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			m[y][x] = colour{float64(r) / 257, float64(g) / 257, float64(bl) / 257}
		}
	}
	return m
}

func rotate90(m [][]colour) [][]colour {
	h, w := len(m), len(m[0])
	r := make([][]colour, w)
	for x := 0; x < w; x++ {
		r[x] = make([]colour, h)
		for y := 0; y < h; y++ {
			r[x][h-1-y] = m[y][x]
		}
	}
	return r
}

// thumbnailDiff compares two equal-sized square thumbnails. A pixel's
// difference is that of its most different colour channel; mean is the average
// over the picture and area the average over the most different small area.
// It takes the best of the four 90° rotations (one image may have its
// orientation applied to the pixels, the other only in metadata).
func thumbnailDiff(a, b [][]colour) (mean, area float64) {
	mean, area = math.Inf(1), math.Inf(1)
	m := b
	for k := 0; k < 4; k++ {
		if len(m) == len(a) && len(m[0]) == len(a[0]) {
			if md, ad := pixelDiff(a, m); md < mean {
				mean, area = md, ad
			}
		}
		m = rotate90(m)
	}
	return mean, area
}

func pixelDiff(a, b [][]colour) (mean, area float64) {
	type cell struct{ y, x int }
	sums, counts := map[cell]float64{}, map[cell]float64{}
	total := 0.0
	for y := range a {
		for x := range a[y] {
			d := 0.0
			for c := range a[y][x] {
				d = math.Max(d, math.Abs(a[y][x][c]-b[y][x][c]))
			}
			total += d
			k := cell{y / thumbnailArea, x / thumbnailArea}
			sums[k] += d
			counts[k]++
		}
	}
	for k, sum := range sums {
		area = math.Max(area, sum/counts[k])
	}
	return total / float64(len(a)*len(a[0])), area
}

// findHeicPairs scans dir and returns the JPGs that are plain conversions of
// a HEIC beside them, plus same-moment JPGs that need a human look.
func (ses *session) findHeicPairs(dir string, workers int) ([]heicPair, []heicPairReview, error) {
	return ses.findHeicPairsIn([]string{dir}, workers)
}

// findHeicPairsIn is findHeicPairs over several folders (each scanned
// recursively) in one exiftool pass.
func (ses *session) findHeicPairsIn(dirs []string, workers int) ([]heicPair, []heicPairReview, error) {
	files, err := ses.readHeicPairCandidates(dirs...)
	if err != nil {
		return nil, nil, err
	}
	groups := groupHeicPairCandidates(files)
	outf("📊 Read %s HEIC/JPG files; %s capture moments have both a HEIC and a JPG\n",
		formatNumber(len(files)), formatNumber(len(groups)))

	type job struct{ heics, jpgs []heicPairFile }
	jobs := make(chan job)
	var mu sync.Mutex
	var pairs []heicPair
	var reviews []heicPairReview
	var wg sync.WaitGroup
	for i := 0; i < clampWorkers(workers); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				p, r := ses.matchHeicGroup(j.heics, j.jpgs)
				mu.Lock()
				pairs = append(pairs, p...)
				reviews = append(reviews, r...)
				mu.Unlock()
			}
		}()
	}
	tick := newTicker(true)
	for i, g := range groups {
		if stopRequested() {
			break
		}
		if tick.due() {
			outf("\r🔎 Comparing thumbnails %s/%s", formatNumber(i), formatNumber(len(groups)))
		}
		jobs <- job{g[0], g[1]}
	}
	close(jobs)
	wg.Wait()
	tick.done()
	if stopRequested() {
		return nil, nil, errInterrupted
	}
	// Edits made to a JPG are not in its HEIC, so it is no plain conversion.
	pairs = slices.DeleteFunc(pairs, func(p heicPair) bool {
		edits, err := ses.claimSidecars(p.JPG)
		if err != nil {
			reviews = append(reviews, heicPairReview{HEIC: p.HEIC, JPG: p.JPG, Reason: err.Error()})
			return true
		}
		edits.release(ses)
		if len(edits.names) > 0 {
			reviews = append(reviews, heicPairReview{HEIC: p.HEIC, JPG: p.JPG, Reason: "it has its own edit file " + edits.names[0]})
			return true
		}
		return false
	})
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].JPG < pairs[j].JPG })
	sort.Slice(reviews, func(i, j int) bool { return reviews[i].JPG < reviews[j].JPG })
	return pairs, reviews, nil
}

// matchHeicGroup decides, for each JPG taken at the same instant as one or
// more HEICs, whether it is a conversion of one of them.
func (ses *session) matchHeicGroup(heics, jpgs []heicPairFile) ([]heicPair, []heicPairReview) {
	var pairs []heicPair
	var reviews []heicPairReview
	thumbs := map[string][][]colour{}
	thumb := func(p string) ([][]colour, error) {
		if t, ok := thumbs[p]; ok {
			return t, nil
		}
		t, err := ses.readThumbnail(p)
		if err == nil {
			thumbs[p] = t
		}
		return t, err
	}
	for _, j := range jpgs {
		bestDiff, bestArea, bestHeic, reason := math.Inf(1), math.Inf(1), heicPairFile{}, "different dimensions (cropped or resized export?)"
		for _, h := range heics {
			if !sameOrRotatedSize(h, j) {
				continue
			}
			if edited := editedSince(h, j); edited != "" {
				reason = edited
				continue
			}
			th, err := thumb(h.Path)
			if err != nil {
				reason = err.Error()
				continue
			}
			tj, err := thumb(j.Path)
			if err != nil {
				reason = err.Error()
				continue
			}
			if d, area := thumbnailDiff(th, tj); d < bestDiff {
				bestDiff, bestArea, bestHeic = d, area, h
			}
		}
		switch {
		case bestHeic.Path != "" && bestDiff <= heicPairMaxDiff && bestArea <= heicPairMaxAreaDiff:
			pairs = append(pairs, heicPair{HEIC: bestHeic.Path, JPG: j.Path, Diff: bestDiff,
				heicFile: bestHeic.AsCompared, jpgFile: j.AsCompared})
		case bestHeic.Path != "":
			reviews = append(reviews, heicPairReview{HEIC: bestHeic.Path, JPG: j.Path,
				Reason: fmt.Sprintf("looks different (difference %.1f, %.1f in one area): edited export?", bestDiff, bestArea)})
		default:
			reviews = append(reviews, heicPairReview{HEIC: heics[0].Path, JPG: j.Path, Reason: reason})
		}
	}
	return pairs, reviews
}

// removeHeicPairJPGs removes each pair's JPG (and, when mirror is set, the
// byte-identical copy `convert` made of it at the same relative path). Pairs
// with a file that changed since they were compared are kept. Files go to the
// Trash unless --permanent (discardFiles). A JPG is only removed once its
// mirror copy is.
func (ses *session) removeHeicPairJPGs(lib, mirror string, pairs []heicPair, dryRun bool) error {
	failures := newFileFailures("heic-pairs")
	removed, mirrored := 0, 0
	mirrorDirs := map[string][]os.FileInfo{}
	type job struct{ jpg, mirrorCopy string }
	var jobs []job
	mirrorCopies := make([]string, len(pairs))
	if mirror != "" {
		for i, p := range pairs {
			mirrorCopies[i] = ses.findMirrorCopy(lib, mirror, p.JPG, mirrorDirs)
		}
	}
	// Comparing pictures, answering the prompt and searching the mirror take a
	// while, so this check comes after all of them.
	for i, p := range pairs {
		if err := p.heicFile.checkUnchanged(ses); err != nil {
			failures.add(p.JPG, fmt.Errorf("kept, because of its HEIC %s: %w", filepath.Base(p.HEIC), err))
			continue
		}
		if err := p.jpgFile.checkUnchanged(ses); err != nil {
			failures.add(p.JPG, fmt.Errorf("kept: %w", err))
			continue
		}
		mirrorCopy := mirrorCopies[i]
		if dryRun {
			outf("[DRY RUN] Would remove %s (copy of %s)\n", p.JPG, filepath.Base(p.HEIC))
			ses.planRemoval(p.JPG)
			if mirrorCopy != "" {
				outf("[DRY RUN] Would remove mirror copy %s\n", mirrorCopy)
			}
			removed++
			if mirrorCopy != "" {
				mirrored++
			}
			continue
		}
		jobs = append(jobs, job{p.JPG, mirrorCopy})
	}

	interrupted := false
	if len(jobs) > 0 {
		// Mirror copies first: a JPG whose mirror copy could not be removed
		// is kept, so the two folders never drift apart.
		var copies []string
		var copyJob []int
		for i, j := range jobs {
			if j.mirrorCopy != "" {
				copies = append(copies, j.mirrorCopy)
				copyJob = append(copyJob, i)
			}
		}
		blocked := make([]bool, len(jobs))
		for k, err := range ses.discardFiles(mirror, copies) {
			i := copyJob[k]
			switch {
			case errors.Is(err, errInterrupted):
				interrupted = true
				blocked[i] = true
			case err != nil:
				failures.add(copies[k], err)
				blocked[i] = true
			default:
				removeAppleDoubleOf(copies[k])
				mirrored++
			}
		}
		var jpgs []string
		for i, j := range jobs {
			if !blocked[i] {
				jpgs = append(jpgs, j.jpg)
			}
		}
		if !interrupted {
			for k, err := range ses.discardFiles(lib, jpgs) {
				switch {
				case errors.Is(err, errInterrupted):
					interrupted = true
				case err != nil:
					failures.add(jpgs[k], err)
				default:
					removeAppleDoubleOf(jpgs[k])
					removed++
				}
			}
		}
	}
	if interrupted {
		outf("🛑 Interrupted — stopped after removing %d JPGs (%s).\n", removed, ses.discardDestination(lib))
		return errInterrupted
	}
	verb := "Removed"
	if dryRun {
		verb = "[DRY RUN] Would remove"
	}
	outf("\n✅ %s %d JPG conversions", verb, removed)
	if mirror != "" {
		outf(" and %d mirror copies", mirrored)
	}
	fmt.Print(" (the HEIC originals are kept)")
	if !dryRun {
		outf(", %s", ses.discardDestination(lib))
	}
	outln()
	return failures.errOrNil()
}

// findMirrorCopy returns the file in the mirror's matching folder that is a
// byte-identical copy of jpg, or "". It checks the same name first, then any
// other name: older `convert` runs gave the copy a -N name when a HEIC's
// conversion had already taken the plain one. Directory listings are cached.
func (ses *session) findMirrorCopy(lib, mirror, jpg string, cache map[string][]os.FileInfo) string {
	rel, err := filepath.Rel(lib, jpg)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	same := filepath.Join(mirror, rel)
	if ok, err := ses.sameContent(jpg, same); err == nil && ok {
		return same
	}
	src, err := os.Stat(jpg)
	if err != nil {
		return ""
	}
	dir := filepath.Dir(same)
	entries, cached := cache[dir]
	if !cached {
		des, err := os.ReadDir(dir)
		if err != nil {
			cache[dir] = nil
			return ""
		}
		for _, de := range des {
			if info, err := de.Info(); err == nil && info.Mode().IsRegular() && !isJunkFile(de.Name()) {
				entries = append(entries, info)
			}
		}
		cache[dir] = entries
	}
	for _, info := range entries {
		if info.Size() != src.Size() {
			continue
		}
		cand := filepath.Join(dir, info.Name())
		if cand == same {
			continue
		}
		if ok, err := ses.sameContent(jpg, cand); err == nil && ok {
			return cand
		}
	}
	return ""
}

// sameContent reports whether two files have identical bytes.
func (ses *session) sameContent(a, b string) (bool, error) {
	ia, err := os.Stat(ses.realPath(a))
	if err != nil {
		return false, err
	}
	ib, err := os.Stat(ses.realPath(b))
	if err != nil {
		return false, err
	}
	if !ib.Mode().IsRegular() || ia.Size() != ib.Size() {
		return false, nil
	}
	ha, err := ses.calculateFileHash(a)
	if err != nil {
		return false, err
	}
	hb, err := ses.calculateFileHash(b)
	if err != nil {
		return false, err
	}
	return ha == hb, nil
}

// removeAppleDoubleOf deletes the "._name" metadata stub next to p, if any.
func removeAppleDoubleOf(p string) {
	_ = os.Remove(filepath.Join(filepath.Dir(p), "._"+filepath.Base(p)))
}

// processHeicPairs is `dedupe --heic-pairs`.
func (ses *session) processHeicPairs(lib, mirror string, workers int, preview, yes bool) error {
	kind, err := findHeicConverter()
	if err != nil {
		return err
	}
	ses.activeHeicConverter = kind
	defer enterGraceful()()

	outf("🔍 Looking for JPG conversions of HEIC photos in %s\n", lib)
	outln("   Reading capture details of every HEIC and JPG (no progress shown; can take a while on a large library)…")
	pairs, reviews, err := ses.findHeicPairs(lib, workers)
	if err != nil {
		return err
	}
	rel := func(p string) string {
		if r, err := filepath.Rel(lib, p); err == nil {
			return r
		}
		return p
	}
	if len(reviews) > 0 {
		outf("\n🔎 %d JPG(s) taken at the same moment as a HEIC but NOT a plain conversion — kept, please review:\n", len(reviews))
		for _, r := range reviews {
			outf("  %s  (HEIC: %s) — %s\n", rel(r.JPG), filepath.Base(r.HEIC), r.Reason)
		}
	}
	if len(pairs) == 0 {
		outln("\n✅ No JPG conversions of HEIC photos found.")
		return nil
	}
	outf("\n📋 %d JPG(s) are conversions of a HEIC beside them:\n", len(pairs))
	for _, p := range pairs {
		outf("  %s  ⟵ %s  (difference %.1f)\n", rel(p.JPG), filepath.Base(p.HEIC), p.Diff)
	}
	if preview {
		return ses.removeHeicPairJPGs(lib, mirror, pairs, true)
	}
	if !yes {
		msg := fmt.Sprintf("\nRemove these %d JPGs, keeping their HEIC originals", len(pairs))
		if mirror != "" {
			msg += " (and their identical copies in the mirror)"
		}
		if !askYesNo(ses.stdin, msg+"?", false) {
			outln("❌ No files were removed.")
			return nil
		}
	}
	return ses.removeHeicPairJPGs(lib, mirror, pairs, false)
}

// removeHeicPairsInPlaced is sort's automatic HEIC/JPG pass: it checks only the
// folders this run placed files into and removes the JPGs it placed that are
// plain conversions of a HEIC beside them, without asking (like the duplicate
// pass). A JPG that was in the library already stays, because it may have an edit
// too slight to notice; `dedupe --heic-pairs` asks about those. A missing HEIC
// converter or exiftool failure skips the step with a warning.
func (ses *session) removeHeicPairsInPlaced(lib string, placed func(path string) bool, workers int, preview bool) error {
	files, _, err := ses.mediaFilesUnder(lib, func(path string) bool {
		return isStagingDir(path) || path == screenshotsDir(lib) // screenshots are kept as they are
	})
	if err != nil {
		return err
	}
	var existing []string
	seen := map[string]bool{}
	for _, f := range files {
		if d := filepath.Dir(f); placed(f) && !seen[d] {
			seen[d] = true
			existing = append(existing, d)
		}
	}
	if len(existing) == 0 {
		return nil
	}
	kind, err := findHeicConverter()
	if err != nil {
		outf("⚠️  HEIC/JPG pair check skipped: %v\n", err)
		return nil
	}
	ses.activeHeicConverter = kind
	pairs, reviews, err := ses.findHeicPairsIn(existing, workers)
	if err != nil {
		if errors.Is(err, errInterrupted) {
			return err
		}
		outf("⚠️  HEIC/JPG pair check skipped: %v\n", err)
		return nil
	}
	pairs = slices.DeleteFunc(pairs, func(p heicPair) bool { return !placed(p.JPG) && !placed(p.HEIC) })
	reviews = slices.DeleteFunc(reviews, func(r heicPairReview) bool { return !placed(r.JPG) && !placed(r.HEIC) })
	for _, r := range reviews {
		outf("🔎 Kept %s: same moment as %s but %s\n", r.JPG, filepath.Base(r.HEIC), r.Reason)
	}
	found := len(pairs)
	pairs = slices.DeleteFunc(pairs, func(p heicPair) bool { return !placed(p.JPG) })
	if kept := found - len(pairs); kept > 0 {
		outf("ℹ️  Kept %d JPG(s) that were in the library before their HEIC. To review them: %s dedupe <library> --heic-pairs\n", kept, appName)
	}
	if len(pairs) == 0 {
		outln("✅ No JPG conversions of HEIC photos among the new files.")
		return nil
	}
	return ses.removeHeicPairJPGs(lib, "", pairs, preview)
}
