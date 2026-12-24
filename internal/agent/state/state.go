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
const SchemaVersion = 2 // +1 for each incompatible change

// RunType identifies what a run did.
const (
	RunTypeRefresh     = "refresh"
	RunTypeConsistency = "consistency"
	// RunTypeResume is the re-apply of the stored configuration after a reboot.
	RunTypeResume = "resume"
)

// RunResult is the outcome of a run.
const (
	ResultOK     = "ok"
	ResultDrift  = "drift"
	ResultFailed = "failed"
	ResultReboot = "reboot"
)

// Values of State.LCMStatus.
const (
	LCMNeutral    = "neutral"
	LCMNotNeutral = "not_neutral"
	LCMUnreadable = "unreadable"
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

// ConfigState records the per-configuration state the agent tracks for one
// bound configuration (R1). It is the replacement for the single, node-wide
// applied-checksum field: a node can be bound to several configurations and must
// track one checksum (and one failure) per configuration.
type ConfigState struct {
	// Checksum is the lowercase hex SHA-256 of the last successfully applied MOF
	// for this configuration. Empty when it was never successfully applied.
	Checksum string `json:"checksum"`
	// AppliedAt is when the checksum was last recorded as applied.
	AppliedAt time.Time `json:"applied_at"`
	// CheckedAt is when a consistency check last found the applied configuration in
	// the desired state. A check that passed after a failed DSC run means that the
	// node is healthy again.
	CheckedAt time.Time `json:"checked_at"`
	// LastFailedChecksum is the checksum of the last MOF that failed to apply,
	// when one is recorded.
	LastFailedChecksum string `json:"last_failed_checksum,omitempty"`
	// LastError is the escaped, capped error for the last failed apply.
	LastError string `json:"last_error,omitempty"`
	// RebootChecksum and RebootCount count the consecutive reboots the agent
	// triggered for one checksum. They outlive the RebootState, which is cleared after
	// each reboot, so a configuration that always asks for one is stopped.
	RebootChecksum string `json:"reboot_checksum,omitempty"`
	RebootCount    int    `json:"reboot_count,omitempty"`
	// Signature is the base64 PKCS1v15 SHA-256 signature over the canonical
	// signed MOF string (brief §7.4, R9). Stored when a signer is available.
	Signature string `json:"signature,omitempty"`
}

// Phases of a RebootState.
const (
	RebootRequested = "requested" // an apply asked for a reboot, nothing was started
	RebootTriggered = "triggered" // the agent asked Windows to restart
)

// RebootState is a reboot that an apply of the agent asked for. It exists from the
// apply until the machine has rebooted; only an apply of the agent creates it.
type RebootState struct {
	JobID          string    `json:"job_id"`
	ConfigName     string    `json:"config_name"`
	Checksum       string    `json:"checksum"`
	Phase          string    `json:"phase"`
	RequestedAt    time.Time `json:"requested_at"`
	BootTimeBefore time.Time `json:"boot_time_before"`
	// Attempts counts the consecutive reboots triggered for this checksum.
	Attempts int `json:"attempts"`
}

// State is the persisted agent state.
type State struct {
	SchemaVersion   int    `json:"schema_version"`
	Enrolled        bool   `json:"enrolled"`
	Enrolment       string `json:"enrolment"` // pending|enrolled|expired
	AgentID         string `json:"agent_id"`
	ConfigHash      string `json:"config_hash"`
	IndicatesReboot bool   `json:"indicates_reboot"`
	// ConfigNames are the configurations the node is bound to, in the order the
	// pull server reported them. Populated/refreshed at each pull; drives the
	// GetDscAction ClientStatus (R1).
	ConfigNames []string `json:"config_names"`
	// Configs holds one checksum/state per bound configuration (R1), keyed by
	// configuration name. It replaces the old single node-wide applied-checksum
	// field.
	Configs map[string]ConfigState `json:"configs"`
	// LCMPrevious holds the LCM settings captured before the agent neutralised
	// the LCM, so `dsc-agent lcm restore` and uninstall can reverse it (WP8). Only
	// `dsc-agent lcm neutralise` writes it, and never over a saved value.
	LCMPrevious *lcm.Settings `json:"lcm_previous,omitempty"`
	// LCMStatus is what the last check of the LCM saw: neutral, not_neutral or
	// unreadable; empty when it was never checked.
	LCMStatus string `json:"lcm_status,omitempty"`
	// Reboot is the reboot in progress, nil when there is none.
	Reboot *RebootState `json:"reboot,omitempty"`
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
	return State{SchemaVersion: SchemaVersion, Enrolment: "pending", Configs: map[string]ConfigState{}}
}

// BoundConfigs returns the bound configuration names, or an empty slice. It is a
// nil-safe accessor so callers can iterate without checking for nil.
func (s State) BoundConfigs() []string {
	if s.ConfigNames == nil {
		return nil
	}
	return s.ConfigNames
}

// AppliedChecksumOf returns the applied checksum for a single configuration name,
// or "" when that configuration is not bound or was never applied.
func (s State) AppliedChecksumOf(name string) string {
	return s.Configs[name].Checksum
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
	// Migrate an older schema to the current one. There is no installed base for
	// the pre-2 schema, so schema 1 is read and its node-wide applied_checksum is
	// dropped: the per-config Configs map starts empty and the next cycle
	// re-pulls and re-applies (a one-time re-pull is acceptable and intended).
	if st.SchemaVersion < SchemaVersion {
		if err := s.migrate(&st); err != nil {
			return State{}, err
		}
	}
	if st.SchemaVersion > SchemaVersion {
		return State{}, fmt.Errorf("state: written by a newer agent (schema %d, want <= %d)", st.SchemaVersion, SchemaVersion)
	}
	return st, nil
}

// migrate upgrades st (already decoded) from an older schema to the current one,
// writing the migrated value back atomically.
func (s *Store) migrate(st *State) error {
	if st.SchemaVersion < 2 {
		// 1 -> 2: the node-wide applied_checksum is replaced by a per-config
		// Configs map. The old field is simply dropped (json ignores unknown
		// fields on read, so it is already gone); set the map to empty so the
		// next cycle re-pulls and re-applies.
		st.Configs = map[string]ConfigState{}
	}
	st.SchemaVersion = SchemaVersion
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("state: migrate marshal: %w", err)
	}
	return s.write(data)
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
