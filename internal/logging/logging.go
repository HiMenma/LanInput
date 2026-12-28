// Package logging provides a small rotating file logger with an optional line
// hook used by the desktop UI to show recent log lines.
package logging

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	maxLogSize  = 5 << 20
	defaultPerm = 0o600
)

// Logger writes timestamped lines to a file and forwards them to an optional hook.
type Logger struct {
	mu   sync.Mutex
	file *os.File
	path string
	size int64
	hook func(string)

	// Also, optionally, mirror to an io.Writer (tests use this).
	mirror io.Writer
}

// New creates a logger writing to path. If path is empty only the hook/mirror
// receives lines. parent directories are created with 0700.
func New(path string, hook func(string)) (*Logger, error) {
	l := &Logger{hook: hook, path: path}
	if path == "" {
		return l, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := l.openLocked(); err != nil {
		return nil, err
	}
	return l, nil
}

// NewMemory returns a logger without a file, useful for tests and stubs.
func NewMemory(hook func(string)) *Logger {
	return &Logger{hook: hook}
}

// SetHook installs or replaces the line hook. Passing nil removes it.
func (l *Logger) SetHook(hook func(string)) {
	l.mu.Lock()
	l.hook = hook
	l.mu.Unlock()
}

// SetMirror makes every line also available on w.
func (l *Logger) SetMirror(w io.Writer) {
	l.mu.Lock()
	l.mirror = w
	l.mu.Unlock()
}

func (l *Logger) openLocked() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, defaultPerm)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.file = f
	l.size = st.Size()
	return nil
}

func (l *Logger) rotateLocked() {
	if l.file == nil {
		return
	}
	l.file.Close()
	l.file = nil
	_ = os.Rename(l.path, l.path+".1")
	_ = l.openLocked()
}

// Logf writes one line at the given level.
func (l *Logger) Logf(level, format string, args ...any) {
	line := fmt.Sprintf("%s [%s] %s", time.Now().Format("2006-01-02 15:04:05.000"), level, fmt.Sprintf(format, args...))
	l.mu.Lock()
	if l.file != nil {
		if l.size > maxLogSize {
			l.rotateLocked()
		}
		if l.file != nil {
			n, _ := l.file.WriteString(line + "\n")
			l.size += int64(n)
		}
	}
	if l.mirror != nil {
		fmt.Fprintln(l.mirror, line)
	}
	hook := l.hook
	l.mu.Unlock()
	if hook != nil {
		hook(line)
	}
}

// Infof logs an informational line.
func (l *Logger) Infof(format string, args ...any) { l.Logf("INFO", format, args...) }

// Warnf logs a warning.
func (l *Logger) Warnf(format string, args ...any) { l.Logf("WARN", format, args...) }

// Errorf logs an error.
func (l *Logger) Errorf(format string, args ...any) { l.Logf("ERROR", format, args...) }

// Close flushes and closes the log file.
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		err := l.file.Close()
		l.file = nil
		return err
	}
	return nil
}

// Path returns the log file path ("" for memory loggers).
func (l *Logger) Path() string { return l.path }
