// Package logging provides the structured logger used across the platform. The
// output is line delimited JSON so a log shipper can parse it without a regex,
// and the request identifier is attached to every entry that has one.
package logging

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
)

// Level is the severity of a log entry.
type Level int

const (
	// LevelDebug is verbose diagnostic output.
	LevelDebug Level = iota
	// LevelInfo is the default operational level.
	LevelInfo
	// LevelWarn marks recoverable problems.
	LevelWarn
	// LevelError marks failures that need attention.
	LevelError
)

var levelNames = map[Level]string{
	LevelDebug: "debug",
	LevelInfo:  "info",
	LevelWarn:  "warn",
	LevelError: "error",
}

// ParseLevel maps a configuration value onto a level.
func ParseLevel(value string) Level {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "debug":
		return LevelDebug
	case "warn":
		return LevelWarn
	case "error":
		return LevelError
	default:
		return LevelInfo
	}
}

// Logger writes structured entries.
type Logger struct {
	mu     sync.Mutex
	writer io.Writer
	level  Level
	base   map[string]string
}

// New builds a logger over the given writer.
func New(writer io.Writer, level Level) *Logger {
	if writer == nil {
		writer = os.Stdout
	}
	return &Logger{writer: writer, level: level, base: map[string]string{}}
}

// With returns a logger that adds the given fields to every entry.
func (l *Logger) With(fields map[string]string) *Logger {
	merged := make(map[string]string, len(l.base)+len(fields))
	for key, value := range l.base {
		merged[key] = value
	}
	for key, value := range fields {
		merged[key] = value
	}
	return &Logger{writer: l.writer, level: l.level, base: merged}
}

// Debug writes a debug entry.
func (l *Logger) Debug(ctx context.Context, message string, fields map[string]string) {
	l.write(ctx, LevelDebug, message, fields)
}

// Info writes an informational entry.
func (l *Logger) Info(ctx context.Context, message string, fields map[string]string) {
	l.write(ctx, LevelInfo, message, fields)
}

// Warn writes a warning entry.
func (l *Logger) Warn(ctx context.Context, message string, fields map[string]string) {
	l.write(ctx, LevelWarn, message, fields)
}

// Error writes an error entry.
func (l *Logger) Error(ctx context.Context, message string, fields map[string]string) {
	l.write(ctx, LevelError, message, fields)
}

func (l *Logger) write(ctx context.Context, level Level, message string, fields map[string]string) {
	if level < l.level {
		return
	}
	entry := map[string]string{
		"time":    clock.Format(time.Now()),
		"level":   levelNames[level],
		"message": message,
	}
	for key, value := range l.base {
		entry[key] = value
	}
	for key, value := range fields {
		entry[key] = value
	}
	if requestID := reqctx.RequestID(ctx); requestID != "" {
		entry["request_id"] = requestID
	}
	if operation := reqctx.Operation(ctx); operation != "" {
		entry["operation"] = operation
	}

	// Sorted keys keep the output diffable in tests and in log review.
	keys := make([]string, 0, len(entry))
	for key := range entry {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ordered := make(map[string]string, len(entry))
	for _, key := range keys {
		ordered[key] = entry[key]
	}

	encoded, err := json.Marshal(ordered)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.writer.Write(append(encoded, '\n'))
}
