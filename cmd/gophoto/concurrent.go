package main

import (
	"fmt"
	"sync"
	"time"
)

// WorkJob represents a single photo processing job
type WorkJob struct {
	PhotoPath      string
	DestPath       string
	SourceBasePath string // Base path for relative path calculation in NO-GPS moves
	JobType        string // "process", "fix-dates", "convert", "backup"
	DryRun         bool   // whether this is a dry run
}

// WorkResult represents the result of processing a job
type WorkResult struct {
	Job      WorkJob
	Success  bool
	Error    error
	Message  string
	Warning  string // done, but something about it needs telling
	Duration time.Duration
}

// ProgressTracker tracks processing progress with thread safety
type ProgressTracker struct {
	Total     int
	Completed int
	Failed    int
	StartTime time.Time
	mu        sync.Mutex
}

// NewProgressTracker creates a new progress tracker
func NewProgressTracker(total int) *ProgressTracker {
	return &ProgressTracker{
		Total:     total,
		StartTime: time.Now(),
	}
}

// Update increments the completed count
func (pt *ProgressTracker) Update(success bool) {
	pt.mu.Lock()
	defer pt.mu.Unlock()

	pt.Completed++
	if !success {
		pt.Failed++
	}
}

// GetStats returns current progress statistics
func (pt *ProgressTracker) GetStats() (total, completed, failed int, elapsed time.Duration) {
	pt.mu.Lock()
	defer pt.mu.Unlock()

	return pt.Total, pt.Completed, pt.Failed, time.Since(pt.StartTime)
}

// IsComplete checks if all jobs are processed
func (pt *ProgressTracker) IsComplete() bool {
	pt.mu.Lock()
	defer pt.mu.Unlock()

	return pt.Completed >= pt.Total
}

// EstimateTimeRemaining calculates ETA based on current progress
func (pt *ProgressTracker) EstimateTimeRemaining() time.Duration {
	pt.mu.Lock()
	defer pt.mu.Unlock()

	if pt.Completed == 0 {
		return 0
	}

	elapsed := time.Since(pt.StartTime)
	remaining := pt.Total - pt.Completed

	if remaining <= 0 {
		return 0
	}

	avgTimePerJob := elapsed / time.Duration(pt.Completed)
	return time.Duration(remaining) * avgTimePerJob
}

// FormatProgressBar returns a formatted text progress bar
func (pt *ProgressTracker) FormatProgressBar() string {
	total, completed, failed, elapsed := pt.GetStats()

	percentage := 0.0
	if total > 0 {
		percentage = float64(completed) / float64(total) * 100
	}

	// Create progress bar (40 characters wide)
	barWidth := 40
	filledWidth := int(float64(barWidth) * percentage / 100)
	bar := ""
	for i := 0; i < barWidth; i++ {
		if i < filledWidth {
			bar += "█" // Filled character
		} else {
			bar += "░" // Empty character
		}
	}

	// Format numbers with commas for large counts
	completedStr := formatNumber(completed)
	totalStr := formatNumber(total)

	// Base progress line
	progressLine := fmt.Sprintf("[%s] %s/%s (%.1f%%) | %v",
		bar, completedStr, totalStr, percentage, elapsed.Round(time.Second))

	// Add ETA if available
	eta := pt.EstimateTimeRemaining()
	if eta > 0 {
		progressLine += fmt.Sprintf(" | ETA: %v", eta.Round(time.Second))
	}

	// Add failure count if any
	if failed > 0 {
		progressLine += fmt.Sprintf(" | Failed: %d", failed)
	}

	return progressLine
}

// formatNumber adds commas to large numbers
func formatNumber(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	return fmt.Sprintf("%s,%03d", formatNumber(n/1000), n%1000)
}

// processJob processes a single job with the appropriate handler
func (ses *session) processJob(job WorkJob) WorkResult {
	startTime := time.Now()

	result := WorkResult{
		Job:      job,
		Success:  false,
		Duration: 0,
	}

	var err error
	switch job.JobType {
	case "process":
		err = ses.processMediaFileInternal(job.PhotoPath, job.SourceBasePath, job.DestPath, job.DryRun)
		if err != nil {
			if isNoGPSError(err) {
				// Move file to NO-GPS directory structure instead of treating as error
				moveErr := ses.moveFileWithoutGPS(job.PhotoPath, job.SourceBasePath, job.DestPath, job.DryRun)
				if moveErr != nil {
					result.Error = moveErr
					result.Success = false
				} else {
					result.Success = true
					// Determine file type for success messages
					if ses.isVideoFile(job.PhotoPath) {
						if job.DryRun {
							result.Message = "Video without GPS would be moved to NO-GPS directory (dry run)"
						} else {
							result.Message = "Video without GPS moved to NO-GPS directory"
						}
					} else {
						if job.DryRun {
							result.Message = "Photo without GPS would be moved to NO-GPS directory (dry run)"
						} else {
							result.Message = "Photo without GPS moved to NO-GPS directory"
						}
					}
				}
			} else {
				result.Error = err
			}
		} else {
			result.Success = true
			// Determine file type for success messages
			if ses.isVideoFile(job.PhotoPath) {
				if job.DryRun {
					result.Message = "Video would be processed (dry run)"
				} else {
					result.Message = "Video processed successfully"
				}
			} else {
				if job.DryRun {
					result.Message = "Photo would be processed (dry run)"
				} else {
					result.Message = "Photo processed successfully"
				}
			}
		}

	case "fix-dates":
		err = ses.fixDatesInFile(job.PhotoPath, job.DryRun)
		if err != nil {
			result.Error = err
		} else {
			result.Success = true
			result.Message = "Checked"
		}

	case "convert":
		msg, warning, cErr := ses.runConvertJob(job)
		if cErr != nil {
			result.Error = cErr
		} else {
			result.Success = true
			result.Message = msg
			result.Warning = warning
		}

	case "backup":
		if err := ses.runBackupJob(job); err != nil {
			result.Error = err
		} else {
			result.Success = true
			result.Message = "Copied"
		}

	default:
		result.Error = fmt.Errorf("unknown job type: %s", job.JobType)
	}

	result.Duration = time.Since(startTime)
	return result
}
