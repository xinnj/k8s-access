package assistant

import (
	"strings"
	"testing"
)

func TestCaptureStoresLimitAndCountsAll(t *testing.T) {
	capture := NewCapture(8)
	if _, err := capture.Write([]byte("abcdefghij\nklm")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if capture.Output() != "abcdefgh" {
		t.Fatalf("output = %q, want first 8 bytes", capture.Output())
	}
	if capture.Bytes() != int64(len("abcdefghij\nklm")) || capture.Lines() != 1 {
		t.Fatalf("bytes/lines = %d/%d", capture.Bytes(), capture.Lines())
	}
	if !capture.Truncated() {
		t.Fatal("truncated = false, want true")
	}
}

func TestCaptureSmallOutputIsNotTruncated(t *testing.T) {
	capture := NewCapture(1024)
	_, _ = capture.Write([]byte("NAME READY\nweb-0 1/1\n"))
	if capture.Output() != "NAME READY\nweb-0 1/1\n" || capture.Truncated() {
		t.Fatalf("output = %q truncated=%v", capture.Output(), capture.Truncated())
	}
}

func TestExcerptKeepsHeadAndTail(t *testing.T) {
	text := strings.Repeat("A", 100) + "TAIL"
	excerpt := Excerpt(text, 10, 4)
	if !strings.HasPrefix(excerpt, "AAAAAAAAAA") || !strings.HasSuffix(excerpt, "TAIL") {
		t.Fatalf("excerpt = %q", excerpt)
	}
	if !strings.Contains(excerpt, "truncated") {
		t.Fatalf("excerpt has no truncation marker: %q", excerpt)
	}
	if Excerpt("short", 10, 4) != "short" {
		t.Fatal("short text must be returned unchanged")
	}
}
