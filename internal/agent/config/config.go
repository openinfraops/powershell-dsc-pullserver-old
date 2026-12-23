// Package config loads, validates and writes the dsc-agent JSON configuration
// and owns the policy struct (defaults = LCM defaults).
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// DefaultPath is where the agent looks for its configuration on a node. It can
// be overridden with --config (used by tests and by install.ps1).
const DefaultPath = `C:\ProgramData\DscAgent\config.json`

// Config is the on-disk agent configuration.
type Config struct {
	ServerURL             string `json:"server_url"`
	ServerCAFile          string `json:"server_ca_file"`
	LogLevel              string `json:"log_level"`
	LogMaxMB              int    `json:"log_max_mb"`
	LogFiles              int    `json:"log_files"`
	MofRetention          int    `json:"mof_retention"`
	EnrolmentTimeoutHours int    `json:"enrolment_timeout_hours"`
	Proxy                 Proxy  `json:"proxy"`
	Policy                Policy `json:"policy"`
}

// Proxy holds the outbound proxy configuration. An empty URL means no proxy;
// no WinHTTP lookup is done in this version.
type Proxy struct {
	URL           string   `json:"url"`
	Bypass        []string `json:"bypass"`
	CredentialRef string   `json:"credential_ref"`
}

// Policy holds the agent behaviour settings (defaults = LCM defaults).
type Policy struct {
	ConfigurationMode          string `json:"configuration_mode"`
	RefreshIntervalMinutes     int    `json:"refresh_interval_minutes"`
	ConsistencyIntervalMinutes int    `json:"consistency_interval_minutes"`
	RebootIfNeeded             bool   `json:"reboot_if_needed"`
	ActionAfterReboot          string `json:"action_after_reboot"`
	AllowModuleOverwrite       bool   `json:"allow_module_overwrite"`
	MaxDownloadMB              int    `json:"max_download_mb"`
	StatusRetentionDays        int    `json:"status_retention_days"`
}

// Default returns a Config populated with the LCM defaults. VERIFY(WP1): confirm
// ConfigurationMode and StatusRetentionTimeInDays against the LCM defaults.
func Default() Config {
	return Config{
		ServerURL:             "",
		ServerCAFile:          "",
		LogLevel:              "info",
		LogMaxMB:              10,
		LogFiles:              5,
		MofRetention:          3,
		EnrolmentTimeoutHours: 72,
		Proxy: Proxy{
			URL:    "",
			Bypass: []string{"<local>"},
		},
		Policy: Policy{
			ConfigurationMode:          "ApplyAndMonitor",
			RefreshIntervalMinutes:     30,
			ConsistencyIntervalMinutes: 15,
			RebootIfNeeded:             false,
			ActionAfterReboot:          "ContinueConfiguration",
			AllowModuleOverwrite:       false,
			MaxDownloadMB:              500,
			StatusRetentionDays:        10,
		},
	}
}

// Load reads, strictly decodes and validates the config at path. Missing fields
// keep their defaults; unknown keys are rejected.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return Parse(data)
}

// Parse strictly decodes and validates a config document.
func Parse(data []byte) (Config, error) {
	cfg := Default()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("decode config: %w", err)
	}
	if dec.More() {
		return cfg, errors.New("config: trailing data after JSON document")
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// Save writes cfg to path atomically (temp file then rename). On Windows a
// rename over an existing file fails, so the destination is removed first as a
// fallback; the temp file is always written and flushed before the swap.
func Save(path string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	return atomicWrite(path, data)
}

// placeholderServerURL is the canonical example server the template ships with.
// The operator edits it before enrolling; it is a real, valid https URL so the
// default config passes validation (a leading install must be runnable).
const placeholderServerURL = "https://dsc.contoso.local:8080"

// DefaultTemplate returns the config `install` writes when none exists (brief
// WP11: the configuration template). It is `Default()` plus a placeholder
// server_url, because an empty server_url would not validate and the agent must
// be installable before the operator supplies the real server.
func DefaultTemplate() Config {
	c := Default()
	c.ServerURL = placeholderServerURL
	return c
}

// DefaultTemplateJSON returns the indented JSON of DefaultTemplate.
func DefaultTemplateJSON() ([]byte, error) {
	return json.MarshalIndent(DefaultTemplate(), "", "  ")
}

// EnsureDefaultConfig writes the default configuration template to path if (and
// only if) no config file exists there. It returns true when it wrote the file.
// An existing config (even a partial or invalid one) is never overwritten, so
// install is idempotent and never clobbers an operator's settings (V-037).
func EnsureDefaultConfig(path string) (bool, error) {
	if _, err := os.Stat(path); err == nil {
		return false, nil
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("stat config %s: %w", path, err)
	}
	data, err := DefaultTemplateJSON()
	if err != nil {
		return false, fmt.Errorf("marshal default config: %w", err)
	}
	if err := atomicWrite(path, data); err != nil {
		return false, err
	}
	return true, nil
}

// FileSHA256 returns the lowercase hex SHA-256 of the file at path.
func FileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// atomicWrite writes data to path via a temp file in the same directory, then
// renames it over the destination.
func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		// Windows cannot rename over an existing file; replace it.
		if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
			return fmt.Errorf("remove existing config: %w", rmErr)
		}
		if err := os.Rename(tmpName, path); err != nil {
			return fmt.Errorf("rename config: %w", err)
		}
	}
	return nil
}
