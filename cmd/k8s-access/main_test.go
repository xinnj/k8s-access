package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

func TestRunRequiresDatabaseURL(t *testing.T) {
	err := run(context.Background(), []string{"migrate"}, func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("run error = %v, want DATABASE_URL error", err)
	}
}

func TestRunRejectsUnknownCommand(t *testing.T) {
	err := run(context.Background(), []string{"bogus"}, func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("run error = %v, want unknown command error", err)
	}
}

func TestRunRequiresCommand(t *testing.T) {
	err := run(context.Background(), nil, func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("run error = %v, want usage error", err)
	}
}

func TestEncryptionKey(t *testing.T) {
	valid := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32))
	key, err := encryptionKey(valid)
	if err != nil {
		t.Fatalf("encryptionKey: %v", err)
	}
	if len(key) != 32 {
		t.Fatalf("key length = %d", len(key))
	}
	if _, err := encryptionKey(""); err == nil {
		t.Fatal("empty key was accepted")
	}
	if _, err := encryptionKey("not-base64"); err == nil {
		t.Fatal("invalid base64 key was accepted")
	}
	if _, err := encryptionKey(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("short key was accepted")
	}
}
