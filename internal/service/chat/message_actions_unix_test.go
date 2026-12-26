//go:build unix

package chat

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestValidateAttachmentsRejectsFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("Mkfifo: %v", err)
	}
	err := validateAttachments([]string{fifo})
	if err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("validateAttachments(fifo) = %v, want 'regular file' error", err)
	}
}
