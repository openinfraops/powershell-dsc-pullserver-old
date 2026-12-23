// Package state stores the agent's state file: enrolment status, applied
// configuration checksum, and recent run history. Writes are atomic; the file's
// restrictive ACL is inherited from the hardened data directory (so SYSTEM and
// Administrators only, via installer ensureDirs).
package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/lcm"
)

// SchemaVersion is the current on-disk state schema.
const SchemaVersion = 1 // +1 for each incompatible change

// RunType identifies what a run did.
const (
	RunTypeRefresh     = "refresh"
	RunTypeConsistency = "consistency"
)

// RunResult is the outcome of a run.
const (
	ResultOK     = "ok"
	ResultDrift  = "drift"
	ResultFailed = "failed"
	ResultReboot = "reboot"
)

// RunInfo is a single recorded run for `dsc-agent status`.
type RunInfo struct {
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Type      string    `json:"type"`
	Result    string    `json:"result"`
	Checksum  string    `json:"checksum"`
	ErrorCode string    `json:"error_code"`
}

// State is the persisted agent state.
type State struct {
	SchemaVersion   int    `json:"schema_version"`
	Enrolled        bool   `json:"enrolled"`
	Enrolment       string `json:"enrolment"` // pending|enrolled|expired
	AgentID         string `json:"agent_id"`
	ConfigHash      string `json:"config_hash"`
	AppliedChecksum string `json:"applied_checksum"`
	IndicatesReboot bool   `json:"indicates_reboot"`
	// ConfigNames are the configurations the node is bound to. Populated at
	// enrolment and refreshed at each pull; drives the GetDscAction ClientStatus.
	ConfigNames []string `json:"config_names"`
	// LCMPrevious holds the LCM settings captured before the agent neutralised
	// the LCM, so `dsc-agent lcm restore` and uninstall can reverse it after a
	// restart or crash (WP8). It is only written at enrolment; it survives a
	// process restart because it lives in the state file, not in memory.
	LCMPrevious *lcm.Settings `json:"lcm_previous,omitempty"`
	// ReportedSwitch records that the lcm-to-agent-switch event was already added
	// to a report, so it is only sent once (brief WP4 / SendReport marker).
	ReportedSwitch bool      `json:"reported_switch"`
	LastRun        RunInfo   `json:"last_run"`
	Runs           []RunInfo `json:"runs"`
}

// Store persists State to a single file.
type Store struct {
	path string
	mu   sync.Mutex
}

// NewStore returns a Store reading/writing path.
func NewStore(path string) *Store { return &Store{path: path} }

// Default returns a fresh, valid State.
func Default() State {
	return State{SchemaVersion: SchemaVersion, Enrolment: "pending"}
}

// BoundConfigs returns the bound configuration names, or an empty slice. It is a
// nil-safe accessor so callers can iterate without checking for nil.
func (s State) BoundConfigs() []string {
	if s.ConfigNames == nil {
		return nil
	}
	return s.ConfigNames
}

// Load reads the state file, returning Default() when it does not exist yet.
func (s *Store) Load() (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

// Save persists st atomically.
func (s *Store) Save(st State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st.SchemaVersion == 0 {
		st.SchemaVersion = SchemaVersion
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("state: marshal: %w", err)
	}
	return s.write(data)
}

// Update loads, applies fn and saves the result in one locked step.
func (s *Store) Update(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return err
	}
	if err := fn(&st); err != nil {
		return err
	}
	if st.SchemaVersion == 0 {
		st.SchemaVersion = SchemaVersion
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("state: marshal: %w", err)
	}
	return s.write(data)
}

func (s *Store) load() (State, error) {
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return Default(), nil
	}
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}, fmt.Errorf("state: decode: %w", err)
	}
	if st.SchemaVersion == 0 {
		st.SchemaVersion = SchemaVersion
	}
	return st, nil
}

func (s *Store) write(data []byte) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("state: create dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("state: create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("state: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("state: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("state: close temp: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		if rmErr := os.Remove(s.path); rmErr != nil && !os.IsNotExist(rmErr) {
			return fmt.Errorf("state: remove existing: %w", rmErr)
		}
		if err := os.Rename(tmpName, s.path); err != nil {
			return fmt.Errorf("state: rename: %w", err)
		}
	}
	// The state file's restrictive ACL is inherited from the hardened data
	// directory (applied by installer ensureDirs with OICI propagation); it is
	// not re-applied per file here so the write stays compatible with the
	// directory-level protection and with unit tests.
	return nil
}
