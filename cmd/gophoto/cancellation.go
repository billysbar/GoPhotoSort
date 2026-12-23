package main

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// reportProgress redraws the progress bar until done is closed.
func (ses *session) reportProgress(progress *ProgressTracker, done <-chan struct{}) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	last := ""
	for {
		select {
		case <-ticker.C:
			if line := progress.FormatProgressBar(); line != last && !ses.isProgressPaused() {
				outf("\r%s", line)
				last = line
			}
		case <-done:
			outf("\r%s\n", progress.FormatProgressBar())
			return
		}
	}
}

// processJobsConcurrentlyWithProgress runs jobs on a pool of workers. After
// Ctrl+C each worker finishes the file it is on, no further file is started,
// and errInterrupted is returned. Otherwise failed files are returned as a
// *fileFailures.
func (ses *session) processJobsConcurrentlyWithProgress(jobs []WorkJob, numWorkers int, showProgress bool) error {
	numWorkers = clampWorkers(numWorkers)
	defer enterGraceful()()
	if stopRequested() {
		return errInterrupted
	}

	progress := NewProgressTracker(len(jobs))
	ses.verbosef("🚀 Starting %d workers to process %d jobs...\n", numWorkers, len(jobs))

	jobChan := make(chan WorkJob, len(jobs))
	for _, job := range jobs {
		jobChan <- job
	}
	close(jobChan)

	var (
		mu      sync.Mutex
		results []WorkResult
		workers sync.WaitGroup
	)
	for i := 0; i < numWorkers; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for job := range jobChan {
				if stopRequested() {
					return
				}
				result := ses.processJob(job)
				progress.Update(result.Success)
				mu.Lock()
				results = append(results, result)
				mu.Unlock()
			}
		}()
	}

	if showProgress {
		done, drawn := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(drawn)
			ses.reportProgress(progress, done)
		}()
		workers.Wait()
		close(done)
		<-drawn
	} else {
		workers.Wait()
	}

	cancelled := stopRequested()
	ses.printPoolSummary(results, progress, cancelled)
	if cancelled {
		return errInterrupted
	}

	// Report per-file failures to the caller instead of only printing them.
	failures := newFileFailures("workers")
	for _, r := range results {
		if !r.Success {
			err := r.Error
			if err == nil {
				err = fmt.Errorf("%s", r.Message)
			}
			failures.errors[r.Job.PhotoPath] = err
		}
	}
	return failures.errOrNil()
}

// printPoolSummary prints what the pool did.
func (ses *session) printPoolSummary(results []WorkResult, progress *ProgressTracker, cancelled bool) {

	total, completed, failed, elapsed := progress.GetStats()

	// Count file types
	photoCount := 0
	videoCount := 0
	photoSuccess := 0
	videoSuccess := 0
	photoFailed := 0
	videoFailed := 0

	for _, result := range results {
		if ses.isVideoFile(result.Job.PhotoPath) {
			videoCount++
			if result.Success {
				videoSuccess++
			} else {
				videoFailed++
			}
		} else {
			photoCount++
			if result.Success {
				photoSuccess++
			} else {
				photoFailed++
			}
		}
	}

	// The sort pipeline prints one combined summary instead (see quietMode).
	switch {
	case ses.quietMode:
	case ses.brief:
		took := elapsed.Round(time.Second)
		switch {
		case cancelled:
			outf("🛑 Stopped: %d of %d files done\n", completed-failed, total)
		case failed > 0:
			outf("⚠️  %d of %d files done in %v, %d failed\n", completed-failed, total, took, failed)
		case len(results) > 0 && results[0].Job.DryRun:
			outf("🔍 Preview: nothing was written\n")
		default:
			outf("✅ %d of %d files done in %v\n", completed-failed, total, took)
		}
	default:
		outf("\n📊 Processing Summary:\n")

		if cancelled {
			outf("🔴 Status: CANCELLED\n")
		} else {
			outf("✅ Status: COMPLETED\n")
		}

		outf("📈 Progress: %d/%d processed\n", completed, total)
		outf("✅ Total successful: %d\n", completed-failed)
		outf("📷 Photos successful: %d/%d\n", photoSuccess, photoCount)
		outf("🎥 Videos successful: %d/%d\n", videoSuccess, videoCount)
		outf("❌ Total failed: %d\n", failed)
		outf("⏱️  Total time: %v\n", elapsed.Round(time.Second))

		if completed > 0 {
			avgTime := elapsed / time.Duration(completed)
			outf("📊 Average time per file: %v\n", avgTime.Round(time.Millisecond))
		}

		// Show completion percentage
		percentage := 0.0
		if total > 0 {
			percentage = float64(completed) / float64(total) * 100
		}
		outf("📋 Completion: %.1f%%\n", percentage)
	}

	// Group errors by type and file type
	errorCounts := make(map[string]int)
	photoErrors := make(map[string]int)
	videoErrors := make(map[string]int)

	for _, result := range results {
		if !result.Success {
			errorType := "Unknown error"
			if result.Error != nil {
				if isNoGPSError(result.Error) {
					errorType = "No GPS data"
				} else {
					errorType = result.Error.Error()
				}
			} else if result.Message != "" {
				errorType = result.Message
			}

			errorCounts[errorType]++

			if ses.isVideoFile(result.Job.PhotoPath) {
				videoErrors[errorType]++
			} else {
				photoErrors[errorType]++
			}
		}
	}

	if len(errorCounts) > 0 {
		outf("\n❌ Error breakdown:\n")
		for _, errorType := range slices.Sorted(maps.Keys(errorCounts)) {
			count := errorCounts[errorType]
			photoCount := photoErrors[errorType]
			videoCount := videoErrors[errorType]
			outf("   - %s: %d files", errorType, count)
			if photoCount > 0 && videoCount > 0 {
				outf(" (%d photos, %d videos)", photoCount, videoCount)
			} else if videoCount > 0 {
				outf(" (%d videos)", videoCount)
			} else if photoCount > 0 {
				outf(" (%d photos)", photoCount)
			}
			outln()
		}
	}

	var warnings []string
	for _, r := range results {
		if r.Warning != "" {
			warnings = append(warnings, fmt.Sprintf("   - %s: %s\n", r.Job.PhotoPath, r.Warning))
		}
	}
	if len(warnings) > 0 {
		sort.Strings(warnings)
		outf("\n⚠️  %d file(s) need a look:\n%s", len(warnings), strings.Join(warnings, ""))
	}

	if cancelled {
		outf("\n💡 Tip: You can resume processing by running the command again\n")
	}
}
