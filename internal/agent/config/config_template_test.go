package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDefaultTemplateValid confirms the install template is a valid, parseable
// config (it must pass validation so a fresh install is runnable, V-037).
func TestDefaultTemplateValid(t *testing.T) {
	data, err := DefaultTemplateJSON()
	if err != nil {
		t.Fatalf("DefaultTemplateJSON: %v", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse(default template): %v\n%s", err, data)
	}
	if cfg.ServerURL != placeholderServerURL {
		t.Fatalf("template ServerURL = %q, want %q", cfg.ServerURL, placeholderServerURL)
	}
}

// TestEnsureDefaultWritesWhenAbsent confirms install writes the template only
// when no config file exists.
func TestEnsureDefaultWritesWhenAbsent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("config should not exist yet")
	}
	created, err := EnsureDefaultConfig(path)
	if err != nil {
		t.Fatalf("EnsureDefaultConfig: %v", err)
	}
	if !created {
		t.Fatalf("EnsureDefaultConfig must report it created the file")
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("the written default config must load: %v", err)
	}
}

// TestEnsureDefaultDoesNotOverwrite confirms an existing config is never
// clobbered (install idempotency, V-037).
func TestEnsureDefaultDoesNotOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	operator := `{"server_url":"https://real.example:8443","log_level":"debug"}`
	if err := os.WriteFile(path, []byte(operator), 0o600); err != nil {
		t.Fatalf("write existing config: %v", err)
	}
	created, err := EnsureDefaultConfig(path)
	if err != nil {
		t.Fatalf("EnsureDefaultConfig: %v", err)
	}
	if created {
		t.Fatalf("EnsureDefaultConfig must not overwrite an existing config")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(got) != operator {
		t.Fatalf("existing config was modified:\n%q\nwant %q", got, operator)
	}
}

// TestDefaultTemplateMatchesDocs confirms the template is the same config the
// README documents (server_url placeholder + the LCM defaults).
func TestDefaultTemplateMatchesDocs(t *testing.T) {
	cfg, err := Parse([]byte(validJSON()))
	if err != nil {
		t.Fatalf("Parse(validJSON): %v", err)
	}
	g := DefaultTemplate()
	if g.ServerURL != cfg.ServerURL {
		t.Fatalf("template ServerURL %q != docs %q", g.ServerURL, cfg.ServerURL)
	}
	if g.Policy != cfg.Policy {
		t.Fatalf("template policy %+v != docs %+v", g.Policy, cfg.Policy)
	}
	if g.LogMaxMB != cfg.LogMaxMB || g.LogFiles != cfg.LogFiles || g.MofRetention != cfg.MofRetention {
		t.Fatalf("template retention/log settings diverge from docs: %+v", g)
	}
}
