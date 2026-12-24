package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// processBackup copies the files that backup doesn't have yet from source, under
// the same names. It never changes source, and never replaces or removes a file
// in backup: one with other contents than its original is only reported.
//
// A copy keeps its original's modification time, so later runs recognise it
// without reading it. verify compares the contents of every file instead. With
// ask, it lists the files and asks before copying them.
func (ses *session) processBackup(source, backup string, workers int, dryRun, ask, showProgress, verify bool) error {
	if !dryRun {
		// The source too, so that no other command moves its photos meanwhile.
		release, err := lockFolders(source, backup)
		if err != nil {
			return err
		}
		defer release()
	}
	ses.brief = true
	defer func() { ses.brief = false }()

	files, unreadable, err := ses.backupSources(source, showProgress)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.Join(unreadable, fmt.Errorf("found no files to back up in %s (is the drive connected?)", source))
	}
	plan := &backupPlan{
		ses: ses, source: source, backup: backup, dryRun: dryRun, verify: verify,
		failures: newFileFailures("backup"),
	}
	plan.build(files, showProgress)
	plan.print(dryRun || ask)
	failed := errors.Join(unreadable, plan.failures.errOrNil())
	if len(plan.jobs) == 0 {
		if failed == nil {
			outln("✅ Nothing to copy.")
		}
		return failed
	}
	if free, ok := freeSpace(backup); ok && uint64(plan.size) > free {
		return errors.Join(failed, fmt.Errorf("not enough space in %s: the new files need %s and %s is free; nothing was copied",
			backup, formatFileSize(plan.size), formatFileSize(int64(free))))
	}
	if dryRun {
		outln("🔍 Preview: nothing was written")
		return failed
	}
	if ask && !askYesNo(ses.stdin, "\nCopy them now?", false) {
		outln("👍 Nothing was copied.")
		return failed
	}
	return joinFailures(failed, ses.processJobsConcurrentlyWithProgress(plan.jobs, workers, showProgress))
}

// askBackupFolders asks for the two folders when none were given.
func (ses *session) askBackupFolders() ([]string, error) {
	outln("💾 Copies the files that your backup doesn't have yet. Nothing in it is replaced or removed.")
	outln("(press Enter on a blank path to cancel; you can drag a folder here from Finder)")
	outln()
	var folders []string
	for _, prompt := range []string{
		"📂 SOURCE — folder that has your photos: ",
		"💾 BACKUP — folder to bring up to date: ",
	} {
		path, err := readPath(ses.stdin, prompt)
		if err != nil {
			// A script: "cancelled" would look like a backup that worked.
			outln()
			errln("❌ No folders given. Usage:", appName, "backup <source> <backup>")
			return nil, errUsage
		}
		if path == "" {
			return nil, errCancelled
		}
		if err := requireDir("Folder", path); err != nil {
			return nil, err
		}
		folders = append(folders, argPath(path))
	}
	return folders, nil
}

// backupSources lists the files to back up. unreadable is the folders that
// couldn't be read.
func (ses *session) backupSources(source string, showProgress bool) (files []sourceFile, unreadable, err error) {
	tick := newTicker(showProgress)
	walked, err := ses.walkFiles(source, nil, func(path string, info os.FileInfo) error {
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
		return nil, nil, fmt.Errorf("failed to scan source: %w", err)
	}
	walked.print()
	return files, walked.unreadable.errOrNil(), nil
}

// backupPlan decides what backup does with each source file.
type backupPlan struct {
	ses            *session
	source, backup string
	dryRun, verify bool

	jobs     []WorkJob
	size     int64 // of the files to copy
	upToDate int
	differ   []string // in both folders with other contents, relative to them
	failures *fileFailures
}

func (p *backupPlan) build(files []sourceFile, showProgress bool) {
	tick := newTicker(showProgress)
	defer tick.done()
	for i, f := range files {
		if tick.due() {
			outf("\r🔎 Comparing %s/%s · %s to copy",
				formatNumber(i), formatNumber(len(files)), formatNumber(len(p.jobs)))
		}
		if err := p.add(f); err != nil {
			p.failures.add(f.path, err)
		}
	}
}

// add plans the copy of f, unless backup has a file of that name.
func (p *backupPlan) add(f sourceFile) error {
	rel, err := filepath.Rel(p.source, f.path)
	if err != nil {
		return err
	}
	target := filepath.Join(p.backup, rel)
	existing, err := os.Lstat(target)
	switch {
	case errors.Is(err, os.ErrNotExist):
		p.jobs = append(p.jobs, WorkJob{
			PhotoPath: f.path, DestPath: target, SourceBasePath: p.source, JobType: "backup",
		})
		p.size += f.info.Size()
		return nil
	case err != nil:
		return err
	case !p.verify && sameSizeAndMtime(f.info, target):
		p.upToDate++
		return nil
	case !existing.Mode().IsRegular() || existing.Size() != f.info.Size():
		p.differ = append(p.differ, rel)
		return nil
	}

	want, err := p.ses.calculateFileHash(f.path)
	if err != nil {
		return err
	}
	got, err := p.ses.calculateFileHash(target)
	if err != nil {
		return fmt.Errorf("can't read the copy in the backup: %w", err)
	}
	if got != want {
		p.differ = append(p.differ, rel)
		return nil
	}
	p.upToDate++
	if !p.dryRun && !sameMtime(f.info, target) {
		// So that the next run needn't read it. Failing only costs time then.
		_ = os.Chtimes(target, time.Now(), f.info.ModTime())
	}
	return nil
}

// print says what will be copied, and names every file that differs. With list,
// it also names the first files to copy.
func (p *backupPlan) print(list bool) {
	outf("📝 %s to copy (%s), %s already in the backup\n",
		formatNumber(len(p.jobs)), formatFileSize(p.size), formatNumber(p.upToDate))
	if list {
		const show = 20
		for i, job := range p.jobs {
			if i == show {
				outf("   … and %s more\n", formatNumber(len(p.jobs)-show))
				break
			}
			rel, _ := filepath.Rel(p.backup, job.DestPath)
			outf("   %s\n", rel)
		}
	}
	if len(p.differ) > 0 {
		outf("⚠️  %s differ from the copy in the backup, which was left as it is:\n", formatNumber(len(p.differ)))
		for _, rel := range p.differ {
			outf("   %s\n", rel)
		}
	}
}

// runBackupJob copies one file into the backup.
func (ses *session) runBackupJob(job WorkJob) error {
	if err := os.MkdirAll(filepath.Dir(job.DestPath), 0755); err != nil {
		return err
	}
	return copyFileAtomic(job.PhotoPath, job.DestPath)
}
