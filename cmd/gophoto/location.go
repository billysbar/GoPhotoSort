package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// userInputMutex serializes user input prompts across all workers.
var userInputMutex sync.Mutex

// errLocationSkipped is returned by promptForLocation when the user answers
// "skip" or presses Enter: the caller stages the file instead of placing it.
var errLocationSkipped = errors.New("location skipped")

// promptForLocation asks where a photo was taken when the lookup found only
// part of the answer, usually a country with no town.
func (ses *session) promptForLocation(found place, mediaPath string, lat, lon float64) (country, city string, err error) {
	// In non-interactive mode, don't block on stdin — signal skip via error.
	if ses.nonInteractive {
		return "", "", fmt.Errorf("non-interactive: skipping prompt for %s", filepath.Base(mediaPath))
	}
	// Serialize user input across all workers
	userInputMutex.Lock()
	defer userInputMutex.Unlock()

	// Pause any progress reporting during user input
	ses.pauseProgress()
	defer ses.resumeProgress()

	// Small delay to ensure progress reporting stops
	time.Sleep(50 * time.Millisecond)

	// Clear any progress line completely and force new line
	fmt.Print("\r\033[K\n")
	outf("📸 File: %s\n", filepath.Base(mediaPath))
	if name := found.String(); name != "" {
		outf("The lookup found only: %s\n", name)
	}
	if lat != 0 || lon != 0 {
		outf("Near: %.2f, %.2f (to about 1 km)\n", lat, lon)
	}

	fmt.Print("Enter country for this location (or press Enter to skip): ")
	os.Stdout.Sync()
	countryInput, err := ses.stdin.ReadString('\n')
	if err != nil {
		return "", "", err
	}

	country = strings.TrimSpace(countryInput)
	if country == "" || strings.ToLower(country) == "skip" {
		return "", "", errLocationSkipped
	}

	fmt.Print("Enter city name: ")
	os.Stdout.Sync()
	cityInput, err := ses.stdin.ReadString('\n')
	if err != nil {
		return "", "", err
	}

	city = strings.TrimSpace(cityInput)
	if city == "" {
		city = country // Default city to country if empty
	}

	country, city = cleanPlaceName(country), cleanPlaceName(city)
	if country == "" { // nothing but punctuation
		return "", "", errLocationSkipped
	}
	if city == "" {
		city = country
	}
	return country, city, nil
}

// pauseProgress pauses progress reporting during user input
func (ses *session) pauseProgress() {
	ses.progressPauseMutex.Lock()
	ses.progressPaused = true
	ses.progressPauseMutex.Unlock()
}

// resumeProgress resumes progress reporting after user input
func (ses *session) resumeProgress() {
	ses.progressPauseMutex.Lock()
	ses.progressPaused = false
	ses.progressPauseMutex.Unlock()
}

// isProgressPaused checks if progress reporting is paused
func (ses *session) isProgressPaused() bool {
	ses.progressPauseMutex.Lock()
	defer ses.progressPauseMutex.Unlock()
	return ses.progressPaused
}
