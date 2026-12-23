package main

import (
	"os"
	"sync"
	"time"
)

// Starting exiftool costs far more than reading one more file with it, so the
// sort passes announce the files they are about to work through (prefetchMeta)
// and readMediaMeta serves them from batched reads.

// metaBatchSize is how many files one exiftool run reads ahead.
const metaBatchSize = 50

// metaBatch is a set of files read by one exiftool run.
type metaBatch struct {
	paths []string
	once  sync.Once
	done  chan struct{}
	files map[string]prefetched
}

// prefetched is a file's metadata with the size and time it had when read, so
// a file that has changed since is read again.
type prefetched struct {
	meta    mediaMeta
	size    int64
	modTime time.Time
}

// metaBlock is a run of consecutive files split over several batches that are
// read at the same time.
type metaBlock []*metaBatch

type metaSource struct {
	batch *metaBatch
	block metaBlock
}

// prefetchMeta makes readMediaMeta read paths in batches, using up to readers
// exiftool processes at once. Nothing is read until the first file of a block
// is asked for, and the next block waits until it is needed, so an interrupted
// run doesn't read the rest. Call the returned function when finished.
func (ses *session) prefetchMeta(paths []string, readers int) (stop func()) {
	readers = max(readers, 1)
	sources := make(map[string]metaSource, len(paths))
	for len(paths) > 0 {
		n := min(metaBatchSize*readers, len(paths))
		// Deal the files out in turn: workers take them in order, so
		// neighbours in different batches all become ready together.
		block := make(metaBlock, min(readers, n))
		for i := range block {
			block[i] = &metaBatch{done: make(chan struct{})}
		}
		for i, p := range paths[:n] {
			b := block[i%len(block)]
			b.paths = append(b.paths, p)
			sources[p] = metaSource{batch: b, block: block}
		}
		paths = paths[n:]
	}
	ses.metaSourcesMu.Lock()
	ses.metaSources = sources
	ses.metaSourcesMu.Unlock()
	return func() {
		ses.metaSourcesMu.Lock()
		ses.metaSources = nil
		ses.metaSourcesMu.Unlock()
	}
}

// prefetchedMeta returns path's metadata from its batch, reading the batch if
// needed. ok is false when the file must be read on its own: it was never
// announced, exiftool had trouble with it, or it changed after it was read.
func (ses *session) prefetchedMeta(path string) (m mediaMeta, ok bool) {
	ses.metaSourcesMu.RLock()
	src, announced := ses.metaSources[path]
	ses.metaSourcesMu.RUnlock()
	if !announced {
		return mediaMeta{}, false
	}
	for _, b := range src.block {
		b.once.Do(func() { go b.read(ses) })
	}
	<-src.batch.done

	f, read := src.batch.files[path]
	if !read {
		return mediaMeta{}, false
	}
	info, err := os.Stat(ses.realPath(path))
	if err != nil || info.Size() != f.size || !info.ModTime().Equal(f.modTime) {
		return mediaMeta{}, false
	}
	return f.meta, true
}

func (b *metaBatch) read(ses *session) {
	defer close(b.done)
	b.files = make(map[string]prefetched, len(b.paths))
	infos := make(map[string]os.FileInfo, len(b.paths))
	for _, p := range b.paths {
		if info, err := os.Stat(ses.realPath(p)); err == nil {
			infos[p] = info
		}
	}
	for p, rec := range ses.exiftoolRecords(mediaMetaTags, b.paths) {
		// exiftool reports an empty file as an error only when read on its own.
		if info := infos[p]; info != nil && info.Size() > 0 {
			b.files[p] = prefetched{meta: parseMediaMeta(rec), size: info.Size(), modTime: info.ModTime()}
		}
	}
}
