package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// conversionFinder tells which JPEG in a mirror was made from a HEIC. The name
// alone doesn't: cameras start again at IMG_0001, so another folder's photo may
// have it. Conversions get their original's modification time. For JPEGs with
// another time (from older versions, or edited since), it compares the capture
// time, or the pictures if there is none.
type conversionFinder struct {
	records map[string]map[string]interface{}
	// assumed are the HEICs whose JPEG couldn't be compared.
	assumed map[string]bool
}

// read reads what comparing paths needs with few exiftool runs. Files that
// weren't announced are read one by one.
func (c *conversionFinder) read(ses *session, paths []string) {
	if !ses.preserveMetadataEnabled { // no exiftool
		return
	}
	if c.records == nil {
		c.records = map[string]map[string]interface{}{}
	}
	for len(paths) > 0 && !stopRequested() {
		n := min(200, len(paths))
		for p, r := range ses.exiftoolRecords(heicPairTags, paths[:n]) {
			c.records[p] = r
		}
		paths = paths[n:]
	}
}

func (c *conversionFinder) captured(ses *session, path string) (f heicPairFile, known bool) {
	if _, ok := c.records[path]; !ok {
		c.read(ses, []string{path})
	}
	r, ok := c.records[path]
	if !ok {
		return heicPairFile{}, false
	}
	return ses.newHeicPairFile(path, r)
}

// isOf reports whether jpg exists and was made from heic. If that can't be
// told, it is assumed, because converting again would add a copy on every run.
func (c *conversionFinder) isOf(ses *session, heic string, info os.FileInfo, jpg string) bool {
	if st, err := os.Stat(jpg); err != nil || !st.Mode().IsRegular() {
		return false
	}
	if sameMtime(info, jpg) {
		return true
	}
	h, okH := c.captured(ses, heic)
	j, okJ := c.captured(ses, jpg)
	if okH && okJ && h.DateTime != "" && j.DateTime != "" {
		return h.DateTime == j.DateTime && (h.SubSec == j.SubSec || h.SubSec == "" || j.SubSec == "")
	}
	th, err := ses.readThumbnail(heic)
	var tj [][]colour
	if err == nil {
		tj, err = ses.readThumbnail(jpg)
	}
	if err != nil {
		if c.assumed == nil {
			c.assumed = map[string]bool{}
		}
		c.assumed[heic] = true
		return true
	}
	diff, area := thumbnailDiff(th, tj)
	return diff <= heicPairMaxDiff && area <= heicPairMaxAreaDiff
}

// find returns the conversion of heic: the file at desired or, if that belongs
// to another original, at one of the -N names that reserveTarget gives out. It
// returns "" if there is none. taken reports paths known to be another file's.
func (c *conversionFinder) find(ses *session, heic string, info os.FileInfo, desired string, taken func(string) bool) string {
	ext := filepath.Ext(desired)
	stem := strings.TrimSuffix(desired, ext)
	candidate := desired
	for n := 1; ; n++ {
		if !taken(candidate) {
			if _, err := os.Stat(candidate); err != nil {
				return ""
			}
			if c.isOf(ses, heic, info, candidate) {
				return candidate
			}
		}
		candidate = fmt.Sprintf("%s-%d%s", stem, n, ext)
	}
}

// stamp gives jpg its original's modification time, to recognise it quickly
// next time. A failure only costs that speed.
func (c *conversionFinder) stamp(jpg string, original os.FileInfo) {
	if !sameMtime(original, jpg) {
		_ = os.Chtimes(jpg, time.Now(), original.ModTime())
	}
}
