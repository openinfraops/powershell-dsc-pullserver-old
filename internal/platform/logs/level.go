package logs

import (
	"fmt"
	"strings"
)

// Level is a structured log severity (OPT4/F25). It gates which lines are written
// to the log file: the default is Info, and Debug is the hot-poll path that the
// previous code always wrote (about 5 lines/second at 5,000 nodes).
type Level int

const (
	// LevelDebug is the most verbose level: per-poll and per-config lines that
	// fire on every request. Off unless log_level is "debug".
	LevelDebug Level = iota
	// LevelInfo is the default: normal operational lines.
	LevelInfo
	// LevelWarn lines are refusals and degraded states.
	LevelWarn
	// LevelError lines are failures an operator must act on.
	LevelError
)

// ParseLevel converts a configuration string ("debug", "info", "warn", "error",
// case-insensitive) to a Level. Unknown or empty values default to Info so an
// invalid setting does not silence the server.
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

// currentLevel holds the active gate. The default is Info (the pre-2.0.0
// behaviour), so nothing changes unless an operator sets log_level=debug.
var currentLevel = LevelInfo

// SetLevel sets the active log level.
func SetLevel(l Level) { currentLevel = l }

// SetLevelFromConfig sets the active log level from a configuration string.
func SetLevelFromConfig(s string) { SetLevel(ParseLevel(s)) }

// CurrentLevel returns the active log level.
func CurrentLevel() Level { return currentLevel }

// enabled reports whether a message at the given level should be written.
func enabled(l Level) bool { return l >= currentLevel }

func levelPrefix(l Level) string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	default:
		return "INFO"
	}
}

// Debugf writes a debug-level line, but only when log_level is "debug". It is the
// escape hatch for the hot per-poll paths (OPT4/F19): previously these lines were
// written on every request at normal level.
func Debugf(format string, args ...any) {
	if !enabled(LevelDebug) {
		return
	}
	writeLevelLine(LevelDebug, format, args...)
}

// Infof writes an info-level line (the default; always written unless the level
// is warn/error).
func Infof(format string, args ...any) {
	if !enabled(LevelInfo) {
		return
	}
	writeLevelLine(LevelInfo, format, args...)
}

// Warnf writes a warning-level line (refusals, degraded states).
func Warnf(format string, args ...any) {
	if !enabled(LevelWarn) {
		return
	}
	writeLevelLine(LevelWarn, format, args...)
}

// Errorf writes an error-level line (failures an operator must act on).
func Errorf(format string, args ...any) {
	if !enabled(LevelError) {
		return
	}
	writeLevelLine(LevelError, format, args...)
}

// writeLevelLine formats and writes a leveled line through the existing
// writeFileLine path, which classifies by marker for the per-category files and
// routes error-level lines to the dedicated error log.
func writeLevelLine(l Level, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	_ = writeFileLine(fmt.Sprintf("%s %s", levelPrefix(l), msg), classifyMessage(msg))
}
