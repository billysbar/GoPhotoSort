package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestToolTimeLimit(t *testing.T) {
	old := toolExitGrace
	toolExitGrace = 100 * time.Millisecond
	t.Cleanup(func() { toolExitGrace = old })

	start := time.Now()
	if _, err := toolOutput(50*time.Millisecond, "sleep", "30"); !errors.Is(err, errToolTimeout) {
		t.Errorf("sleep: %v, want errToolTimeout", err)
	}
	// Its own child keeps the output open after it has been killed.
	if _, err := toolOutput(50*time.Millisecond, "sh", "-c", "sleep 2 & wait"); !errors.Is(err, errToolTimeout) {
		t.Errorf("sh: %v, want errToolTimeout", err)
	}
	// One that can't be killed is left behind.
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	stuck := func(*exec.Cmd) ([]byte, error) { <-block; return nil, nil }
	if _, err := runTool(50*time.Millisecond, stuck, "stuck", nil); !errors.Is(err, errToolTimeout) {
		t.Errorf("stuck: %v, want errToolTimeout", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestToolResultsAreUnchanged(t *testing.T) {
	if out, err := toolOutput(toolLimit, "sh", "-c", "echo out; echo err >&2"); string(out) != "out\n" || err != nil {
		t.Errorf("got %q, %v", out, err)
	}
	var exit *exec.ExitError
	if out, err := toolCombinedOutput(toolLimit, "sh", "-c", "echo bad >&2; exit 3"); string(out) != "bad\n" || !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Errorf("got %q, %v", out, err)
	}
	if _, err := toolOutput(toolLimit, filepath.Join(t.TempDir(), "none")); err == nil || errors.Is(err, errToolTimeout) {
		t.Errorf("missing program: %v", err)
	}
}
