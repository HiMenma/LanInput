package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewWritesFileAndHook(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "app.log")
	var hooked []string
	log, err := New(path, func(line string) { hooked = append(hooked, line) })
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if log.Path() != path {
		t.Fatalf("Path() = %q, want %q", log.Path(), path)
	}
	log.Infof("hello %s", "world")
	log.Warnf("careful")
	if err := log.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "[INFO] hello world") || !strings.Contains(text, "[WARN] careful") {
		t.Fatalf("log file missing entries: %q", text)
	}
	if len(hooked) != 2 || !strings.Contains(hooked[0], "hello world") {
		t.Fatalf("hook lines = %#v", hooked)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("log permissions = %o, want 600", perm)
	}
}

func TestNewEmptyPathUsesHookOnly(t *testing.T) {
	var hooked []string
	log, err := New("", func(line string) { hooked = append(hooked, line) })
	if err != nil {
		t.Fatalf("New empty: %v", err)
	}
	if log.Path() != "" {
		t.Fatalf("Path() = %q, want empty", log.Path())
	}
	log.Infof("in memory")
	if len(hooked) != 1 || !strings.Contains(hooked[0], "in memory") {
		t.Fatalf("hook lines = %#v", hooked)
	}
	if err := log.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
