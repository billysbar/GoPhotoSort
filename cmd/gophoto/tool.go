package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// Time limits for the helper programs. They only have to end a wait that would
// never end, such as for a network drive that has gone, so they are far longer
// than the work should take.
const (
	toolLimit     = 5 * time.Minute  // one file
	toolBulkLimit = 30 * time.Minute // a batch of up to a few hundred files
	toolScanLimit = 12 * time.Hour   // a whole library
)

// toolExitGrace is how long to wait for a helper that was told to end.
var toolExitGrace = 5 * time.Second

// errToolTimeout means that a helper program was given up on.
var errToolTimeout = errors.New("no answer in time (is a drive disconnected?)")

// toolOutput runs a helper program (exiftool, sips, trash and so on) and returns
// what it wrote to standard output.
func toolOutput(limit time.Duration, name string, args ...string) ([]byte, error) {
	return runTool(limit, (*exec.Cmd).Output, name, args)
}

// toolCombinedOutput is toolOutput with standard error included.
func toolCombinedOutput(limit time.Duration, name string, args ...string) ([]byte, error) {
	return runTool(limit, (*exec.Cmd).CombinedOutput, name, args)
}

func runTool(limit time.Duration, run func(*exec.Cmd) ([]byte, error), name string, args []string) ([]byte, error) {
	grace := toolExitGrace
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer cancel()
		cmd := toolCommand(ctx, name, args...)
		cmd.WaitDelay = grace // for a child of its own that keeps the output open
		out, err := run(cmd)
		if err != nil && ctx.Err() != nil {
			err = fmt.Errorf("%s: %w", name, errToolTimeout)
		}
		done <- result{out, err}
	}()
	// A program waiting for a dead network drive can't even be killed. Then
	// leave it behind, so that the rest of the run can go on.
	giveUp := time.NewTimer(limit + 2*grace)
	defer giveUp.Stop()
	select {
	case r := <-done:
		return r.out, r.err
	case <-giveUp.C:
		return nil, fmt.Errorf("%s: %w", name, errToolTimeout)
	}
}

// toolCommand is exec.CommandContext for the helper programs, kept out of reach
// of Ctrl+C. The terminal sends Ctrl+C to every program in the foreground group;
// a helper killed halfway would make the current file look as if it had no GPS or
// date, instead of being finished.
func toolCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return shieldFromInterrupt(exec.CommandContext(ctx, name, args...))
}
