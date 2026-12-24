// Package logx writes structured JSON log lines to a rotating file and, for
// warnings/errors/lifecycle events, to the Windows Event Log. The registration
// key, proxy credentials, MOF/module content and full request/response bodies
// are never logged; untrusted strings are sanitised and capped.
package logx

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Level is a log severity, ordered from least to most severe.
type Level int

// Severity levels.
const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

// ParseLevel converts a config level string to a Level (defaults to info).
func ParseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error":
		return LevelError
	default:
		return LevelInfo
	}
}

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	default:
		return "info"
	}
}

// Fields carries extra structured fields for one log line. Keys that look
// secret are redacted.
type Fields map[string]any

// EventSink receives warnings/errors and lifecycle events. The Windows impl
// writes to the Application event log; tests use a fake.
type EventSink interface {
	Log(eventID uint32, level Level, message string)
}

// Logger writes JSON lines to a writer and optionally to an event sink.
type Logger struct {
	w     io.Writer
	event EventSink
	now   func() time.Time
	min   Level
	mu    sync.Mutex
	runID string
	jobID string
	// unreachableEmitted rate-limits the "server unreachable" (1600) event: it is
	// sent on the first occurrence and on state changes only, not on each retry
	// (brief §7.5). It resets when a different event fires (a state change).
	unreachableEmitted bool
}

// New returns a Logger writing to w at the given minimum level.
func New(w io.Writer, min Level, event EventSink) *Logger {
	if min < LevelDebug || min > LevelError {
		min = LevelInfo
	}
	return &Logger{w: w, event: event, now: time.Now, min: min}
}

// SetLevel updates the minimum level (re-read at each cycle).
func (l *Logger) SetLevel(min Level) { l.min = min }

// SetRunID sets the run_id carried on subsequent lines.
func (l *Logger) SetRunID(id string) { l.runID = id }

// SetJobID sets the job_id carried on subsequent lines.
func (l *Logger) SetJobID(id string) { l.jobID = id }

// Debug logs at debug level.
func (l *Logger) Debug(component, msg string, fields Fields) {
	l.Log(LevelDebug, component, msg, fields)
}

// Info logs at info level.
func (l *Logger) Info(component, msg string, fields Fields) { l.Log(LevelInfo, component, msg, fields) }

// Warn logs at warn level.
func (l *Logger) Warn(component, msg string, fields Fields) { l.Log(LevelWarn, component, msg, fields) }

// Error logs at error level.
func (l *Logger) Error(component, msg string, fields Fields) {
	l.Log(LevelError, component, msg, fields)
}

// Log writes one JSON line if level is at or above the minimum.
func (l *Logger) Log(level Level, component, msg string, fields Fields) {
	if level < l.min {
		return
	}
	rec := map[string]any{
		"time":      l.now().UTC().Format(time.RFC3339),
		"level":     level.String(),
		"component": component,
		"message":   sanitize(msg),
	}
	if l.runID != "" {
		rec["run_id"] = l.runID
	}
	if l.jobID != "" {
		rec["job_id"] = l.jobID
	}
	for k, v := range fields {
		rec[sanitize(k)] = redactValue(k, v)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return
	}
	line := append(data, '\n')

	l.mu.Lock()
	if l.w != nil {
		_, _ = l.w.Write(line) // best effort; rotation must never kill the service
	}
	// Decide under the lock whether to emit an event: warn/error only, and the
	// 1600 "unreachable" event is rate-limited (first occurrence + state changes,
	// brief §7.5) so a retry loop does not flood the event log.
	evID := uint32(0)
	emit := false
	if l.event != nil && level >= LevelWarn {
		evID = eventID(component, msg)
		emit = l.shouldEmit(evID)
	}
	l.mu.Unlock()

	if emit {
		l.event.Log(evID, level, sanitize(msg))
	}
}

// shouldEmit reports whether the event with the given id must be sent to the
// event sink. It rate-limits the 1600 "server unreachable" event to the first
// occurrence and to state changes (a different event implies the state changed),
// and resets the limiter on any other event.
func (l *Logger) shouldEmit(id uint32) bool {
	if id == 1600 {
		if l.unreachableEmitted {
			return false
		}
		l.unreachableEmitted = true
		return true
	}
	l.unreachableEmitted = false
	return true
}

// sensitiveTokens are substrings that identify a field whose value is a secret
// and must be redacted. Matching is substring-based (case-insensitive) so keys
// like "registration_key", "proxy_password", "private_key" or
// "certificate_private_data" are all caught.
var sensitiveTokens = []string{"key", "secret", "token", "password", "credential", "authorization", "pkey", "private", "proxy"}

// isSensitiveKey reports whether a field key names a secret value.
func isSensitiveKey(key string) bool {
	k := strings.ToLower(key)
	for _, t := range sensitiveTokens {
		if strings.Contains(k, t) {
			return true
		}
	}
	return false
}

// redactValue replaces secret-looking values with "***", and sanitises strings.
func redactValue(key string, v any) any {
	if isSensitiveKey(key) {
		return "***"
	}
	switch val := v.(type) {
	case string:
		return sanitize(val)
	default:
		return v
	}
}

// sanitize strips control characters and caps the length (512) so a hostile
// server, script output or file cannot forge a log line.
func sanitize(s string) string {
	if len(s) > 512 {
		s = s[:512]
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Escape sanitises untrusted text (server/script/file output) before it is
// logged or stored. It removes control bytes (anything < 0x20), caps the result
// at 512 bytes without splitting a UTF-8 rune, and guarantees valid UTF-8. This
// is the single entry point for any string that comes from the network or from a
// script (brief §/rule 8).
func Escape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 {
			continue
		}
		b.WriteRune(r)
	}
	out := b.String()
	if len(out) > 512 {
		out = out[:512]
		// Trim back to the last valid UTF-8 rune boundary.
		for len(out) > 0 && !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
	}
	return out
}

// eventID maps a component/message to a fixed Application event-log ID. The
// mapping is by message content (the component alone is not specific enough);
// the canonical table is documented in doc/agent/README.md.
func eventID(component, msg string) uint32 {
	m := strings.ToLower(msg)
	switch {
	case strings.HasPrefix(m, "service started"):
		return 1000
	case strings.HasPrefix(m, "service stopped"):
		return 1001
	case strings.Contains(m, "enrolment success"):
		return 1100
	case strings.Contains(m, "enrolment"):
		return 1101
	case strings.Contains(m, "apply failed"):
		return 1201
	case strings.Contains(m, "applied"):
		return 1200
	case strings.Contains(m, "drift"):
		return 1202
	case strings.Contains(m, "reboot performed"), strings.Contains(m, "triggering reboot"):
		return 1301
	case strings.Contains(m, "reboot"):
		return 1300
	case strings.Contains(m, "not neutral"), strings.Contains(m, "no longer neutral"):
		return 1400
	case strings.Contains(m, "certificate problem"):
		return 1501
	case strings.Contains(m, "certificate rotated"), strings.Contains(m, "cert rotated"):
		return 1500
	case strings.Contains(m, "server unreachable"), strings.Contains(m, "unreachable"):
		return 1600
	case strings.Contains(m, "integrity"):
		return 1700
	default:
		return 1500
	}
}

// FormatError builds a structured error field for the log (code + message).
func FormatError(code string, err error) Fields {
	if err == nil {
		return Fields{"error": map[string]any{"code": code}}
	}
	return Fields{"error": map[string]any{"code": code, "message": sanitize(err.Error())}}
}

// Stringf is a small helper totalling format+message for convenience.
func Stringf(format string, args ...any) string { return fmt.Sprintf(format, args...) }
