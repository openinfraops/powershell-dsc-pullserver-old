package logx

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactionHidesSecretValues(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, LevelDebug, nil)
	l.Log(LevelInfo, "dscpm", "register", Fields{"token": "SECRETVALUE", "url": "https://x"})
	out := buf.String()
	if strings.Contains(out, "SECRETVALUE") {
		t.Fatalf("log leaked a secret value: %s", out)
	}
	if !strings.Contains(out, "***") {
		t.Fatalf("log did not redact the secret: %s", out)
	}
}

func TestControlCharsStripped(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, LevelDebug, nil)
	l.Log(LevelInfo, "engine", "apply", Fields{"message": "hostile\x01\x02server\nname"})
	out := buf.String()
	if strings.Contains(out, "\x01") || strings.Contains(out, "\x02") {
		t.Fatalf("log contained control characters: %q", out)
	}
}

func TestLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, LevelInfo, nil)
	l.Debug("sched", "debug line", nil)
	if buf.Len() != 0 {
		t.Fatalf("debug logged below the info threshold: %s", buf.String())
	}
	l.Info("sched", "info line", nil)
	if !strings.Contains(buf.String(), "info line") {
		t.Fatalf("info line not logged: %s", buf.String())
	}
}

func TestEventSinkOnlyForWarnAndAbove(t *testing.T) {
	var buf bytes.Buffer
	sink := &recordingSink{}
	l := New(&buf, LevelDebug, sink)
	l.Info("svc", "started", nil)
	l.Warn("svc", "warn", nil)
	l.Error("svc", "error", nil)
	if len(sink.events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(sink.events))
	}
	if sink.events[0].level != LevelWarn || sink.events[1].level != LevelError {
		t.Fatalf("unexpected levels: %+v", sink.events)
	}
}

func TestRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.log")
	w, err := NewRotatingWriter(path, 100, 3)
	if err != nil {
		t.Fatalf("NewRotatingWriter: %v", err)
	}
	defer w.Close()
	line := bytes.Repeat([]byte("x"), 60)
	for i := 0; i < 5; i++ {
		if _, err := w.Write(line); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("current log file missing: %v", err)
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("rotated .1 file missing: %v", err)
	}
}

func TestJSONFields(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, LevelDebug, nil)
	l.Log(LevelInfo, "engine", "applied", Fields{"checksum": "abc", "config_name": "demo"})
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, buf.String())
	}
	if rec["component"] != "engine" || rec["checksum"] != "abc" || rec["config_name"] != "demo" {
		t.Fatalf("unexpected record: %v", rec)
	}
	if rec["time"] == "" {
		t.Fatalf("missing time field")
	}
}

type recordedEvent struct {
	eventID uint32
	level   Level
	message string
}

type recordingSink struct{ events []recordedEvent }

func (s *recordingSink) Log(eventID uint32, level Level, message string) {
	s.events = append(s.events, recordedEvent{eventID, level, message})
}
