package main

import (
	"bufio"
	"os"
	"sync"
	"sync/atomic"
)

// session is what one run of the program knows: the options it was given and
// what it has done so far. Functions that need any of it are methods on it, or
// take it as their first parameter.
//
// What belongs to the whole process stays outside: the Ctrl+C state, the locks
// on destination folders, and the geocoder's rate limit and cache.
type session struct {
	// Options.

	// offlineGeocoding disables all network geocoding: only the built-in offline
	// table is used and GPS files outside it are treated as unplaced (staged for
	// the filename/date passes). Set by --offline or GOPHOTO_OFFLINE. Online
	// lookups send the photo's coordinates to a third party (OpenStreetMap).
	offlineGeocoding bool
	// offlineSettingErr is set if GOPHOTO_OFFLINE has a value we don't know.
	offlineSettingErr error
	// permanentDelete is set by the global --permanent flag.
	permanentDelete bool
	// nonInteractive makes prompt sites skip files (treating them as unmatched)
	// rather than blocking on stdin. Set by `sort --yes` / scripted runs.
	nonInteractive bool
	// quietMode (sort without --verbose) suppresses the passes' banners,
	// diagnostics and summary blocks so that runSort can print a single
	// combined summary instead.
	quietMode bool
	// brief (convert) leaves out how the work is done: each step prints only its
	// result, and what was removed or went wrong.
	brief bool
	// helpRequested is set when the user asked for help, so usage goes to stdout
	// (and can be piped to a pager); usage printed for a mistake goes to stderr.
	helpRequested bool

	// stdin is the single buffered reader for all interactive prompts. Creating a
	// new bufio.Reader per prompt drops whatever the previous reader had buffered,
	// which loses answers when input is piped.
	stdin *bufio.Reader

	// The running command.

	// currentLog is the running command's log, or nil in a preview.
	currentLog *changeLog
	// sortPlan is the running preview's plan, or nil. It is set only while no
	// workers are running.
	sortPlan *previewPlan
	// onPreviewEnd is called while the finished plan is still in place. For tests.
	onPreviewEnd func()
	// sortLibrary is the running sort's library root. In quietMode, file results
	// show paths relative to it; on Linux, files sort removes go to its trash
	// folder.
	sortLibrary string
	// deferredPromptJobs are the files that need an answer from the user.
	deferredPromptJobs  []DeferredPromptJob
	deferredPromptMutex sync.Mutex
	// progressPaused stops progress reporting during user input.
	progressPaused     bool
	progressPauseMutex sync.Mutex
	// activeHeicConverter is the converter in use: "sips" or "magick".
	activeHeicConverter string
	// preserveMetadataEnabled is true when exiftool is available, so converted
	// JPEGs get the original's full metadata copied across. Otherwise we fall back
	// to whatever the converter itself preserves.
	preserveMetadataEnabled bool

	// What it has done so far.

	// placedFiles records where this run put files, so sort's final pass only
	// looks where something changed and only removes duplicates of what it added.
	placedFiles pathSet
	// newFolders holds the folders this run created whose own entry in the folder
	// above may not be on the drive yet.
	newFolders pathSet
	// sidecarClaims holds the edit files being moved. Between a photo's move and
	// its edit file's, another worker could take the edit file for its own photo
	// of the same name.
	sidecarClaims pathSet
	// sidecarsMoved counts the edit files sort has put in the library.
	sidecarsMoved atomic.Int64
	// lookupsFailed counts the files sort left in the source because the online
	// lookup of their place failed.
	lookupsFailed atomic.Int64
	// metaSources are the batched reads that readMediaMeta is served from.
	metaSources   map[string]metaSource
	metaSourcesMu sync.RWMutex
}

// pathSet is a set of paths that workers share.
type pathSet struct {
	sync.Mutex
	m map[string]bool
}

func newPathSet() pathSet { return pathSet{m: map[string]bool{}} }

// newSession starts a session with the options in the environment. Make only one
// that reads from the terminal, because it reads ahead.
func newSession() *session {
	ses := &session{
		stdin:         bufio.NewReader(os.Stdin),
		onPreviewEnd:  func() {},
		placedFiles:   newPathSet(),
		newFolders:    newPathSet(),
		sidecarClaims: newPathSet(),
	}
	ses.offlineGeocoding, ses.offlineSettingErr = parseOffline(getenv("OFFLINE"))
	return ses
}
