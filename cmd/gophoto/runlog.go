package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Every command that moves, renames or removes files writes what it did to
// <root>/.gophoto-log/<time>-<command>.csv. The undo command (undo.go) reads
// it, and people can use it to trace a file. Lines are in the order things happened: a photo that went to
// NO-GPS first has one line for each move.

// logDirName is the folder for the logs. Walks skip it, like all hidden folders.
const logDirName = ".gophoto-log"

// What a log line says happened to the file in its "from" column.
const (
	logStarted = "started" // first line: the command's source ("from") and root ("to")
	logMoved   = "moved"   // it is now at "to"
	logRenamed = "renamed" // it is now at "to"
	logEdited  = "edited"  // its dates were changed; "to" is the untouched original, if there is one
	logTrashed = "trashed" // it is now at "to", or in the system's Trash if empty
	logDeleted = "deleted" // it is gone (--permanent)
)

// size and modified describe the file after the change, so undo can tell whether
// it is still the same one.
var logHeader = []string{"time", "action", "from", "to", "size", "modified"}

// changeLog is one command's log. The file is created with its first line, so
// a command that changes nothing leaves none.
type changeLog struct {
	mu      sync.Mutex
	source  string
	root    string
	command string
	file    *os.File
	csv     *csv.Writer
	canUndo bool // something other than a permanent deletion was logged
	failed  bool // a warning has been shown; nothing more is written
}

// startChangeLog begins the log of a command that works on root, and on files
// from source if that is another folder. Call stop when the command is done.
// It fails if the log can't be written, before anything has changed.
func (ses *session) startChangeLog(source, root, command string) (stop func(), err error) {
	if err := checkLogWritable(root); err != nil {
		return nil, fmt.Errorf("can't write the log of changes that undo needs, so nothing was changed: %w", err)
	}
	l := &changeLog{source: absPath(source), root: absPath(root), command: command}
	ses.currentLog = l
	return func() {
		ses.currentLog = nil
		l.close()
	}, nil
}

// checkLogWritable makes a file where the log will be and removes it again. A
// root that doesn't exist yet will be made by the command itself.
func checkLogWritable(root string) error {
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	dir := filepath.Join(root, logDirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	defer os.Remove(dir) // only succeeds if there are no logs
	f, err := os.CreateTemp(dir, ".check-*")
	if err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

// logChange records a change that has been made. It is called after the
// change, so that the log never claims something that didn't happen.
func (ses *session) logChange(action, from, to string) {
	if ses.currentLog != nil {
		ses.currentLog.add(action, from, to)
	}
}

func (l *changeLog) add(action, from, to string) {
	from = absEntry(from)
	if to != "" {
		to = absEntry(to)
	}
	size, modified := "", ""
	now := to
	if action == logEdited {
		now = from
	}
	if info, err := os.Lstat(now); now != "" && err == nil {
		size, modified = strconv.FormatInt(info.Size(), 10), info.ModTime().Format(time.RFC3339Nano)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return
	}
	err := l.open()
	if err == nil {
		err = l.write(action, from, to, size, modified)
		l.canUndo = l.canUndo || action != logDeleted
	}
	if err != nil {
		l.failed = true
		outf("⚠️  Can't write the log of changes (%v); the rest of this run isn't logged\n", err)
	}
}

func (l *changeLog) open() error {
	if l.file != nil {
		return nil
	}
	dir := filepath.Join(l.root, logDirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	name := time.Now().Format("2006-01-02-150405") + "-" + l.command
	path := filepath.Join(dir, name+".csv")
	for n := 1; ; n++ {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			l.file, l.csv = f, csv.NewWriter(f)
			if err := l.csv.Write(logHeader); err != nil {
				return err
			}
			return l.write(logStarted, l.source, l.root, "", "")
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		path = filepath.Join(dir, fmt.Sprintf("%s-%d.csv", name, n))
	}
}

// write adds one line straight away, so that a run that is cut short still
// leaves a log of what it did.
func (l *changeLog) write(fields ...string) error {
	if err := l.csv.Write(append([]string{time.Now().Format(time.RFC3339)}, fields...)); err != nil {
		return err
	}
	l.csv.Flush()
	return l.csv.Error()
}

func (l *changeLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return
	}
	err := errors.Join(l.file.Sync(), l.file.Close())
	if err != nil && !l.failed {
		outf("⚠️  The log of changes may be incomplete: %v\n", err)
	}
	if !l.canUndo {
		return
	}
	outf("📝 To reverse this: %s undo %q\n", appName, l.root)
}
