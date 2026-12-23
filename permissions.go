package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// PermissionError represents a file permission error with additional context
type PermissionError struct {
	Path      string
	Operation string
	Err       error
}

func (e *PermissionError) Error() string {
	return fmt.Sprintf("permission error during %s on %s: %v", e.Operation, e.Path, e.Err)
}

// isPermissionError checks if an error is related to file permissions
func isPermissionError(err error) bool {
	if err == nil {
		return false
	}

	// Check for common permission error types
	if os.IsPermission(err) {
		return true
	}

	// Check for syscall errors
	if pathErr, ok := err.(*os.PathError); ok {
		if errno, ok := pathErr.Err.(syscall.Errno); ok {
			return errno == syscall.EACCES || errno == syscall.EPERM
		}
	}

	// Check for common permission error strings
	errStr := strings.ToLower(err.Error())
	return strings.Contains(errStr, "permission denied") ||
		strings.Contains(errStr, "access is denied") ||
		strings.Contains(errStr, "operation not permitted")
}

// handlePermissionError provides user-friendly error handling for permission issues
func handlePermissionError(err error) {
	if permErr, ok := err.(*PermissionError); ok {
		outf("❌ Permission Error: Cannot %s %s\n", permErr.Operation, permErr.Path)
		outf("   Reason: %v\n", permErr.Err)

		// Provide helpful suggestions
		switch permErr.Operation {
		case "read":
			outf("💡 Suggestions:\n")
			outf("   • Check if the file exists and is readable\n")
			outf("   • Verify file ownership: ls -la %s\n", permErr.Path)
		case "write", "create", "create directory":
			outf("💡 Suggestions:\n")
			outf("   • Check if you have write permissions to the directory\n")
			outf("   • Verify directory ownership: ls -la %s\n", filepath.Dir(permErr.Path))
			outf("   • Try a different destination directory\n")
		case "delete":
			outf("💡 Suggestions:\n")
			outf("   • The file was copied successfully but couldn't be deleted from source\n")
			outf("   • You may need to manually remove: %s\n", permErr.Path)
			outf("   • Check file attributes: lsattr %s (Linux) or ls -lO %s (macOS)\n", permErr.Path, permErr.Path)
		case "move":
			outf("💡 Suggestions:\n")
			outf("   • Check permissions on both source and destination\n")
			outf("   • Files may be on different filesystems (will attempt copy instead)\n")
		}
		outf("\n")
	} else {
		outf("❌ File operation error: %v\n", err)
	}
}
