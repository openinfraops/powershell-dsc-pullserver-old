package scripts

import (
	"strings"
	"testing"
)

func TestLoadAllScriptsValid(t *testing.T) {
	for _, path := range Names() {
		data, err := Load(path)
		if err != nil {
			t.Fatalf("Load(%q): %v", path, err)
		}
		if len(data) == 0 {
			t.Fatalf("Load(%q): empty", path)
		}
	}
}

func TestLoadUnknown(t *testing.T) {
	if _, err := Load("nope"); err == nil {
		t.Fatalf("Load(unknown) should fail")
	}
}

func TestHashesMatchFiles(t *testing.T) {
	// Every registered script must have an entry in hashes whose value equals the
	// computed SHA-256 of the embedded bytes.
	for _, s := range All() {
		data, err := content.ReadFile(s.Filename)
		if err != nil {
			t.Fatalf("read %s: %v", s.Filename, err)
		}
		if want, ok := hashes[s.Filename]; !ok {
			t.Fatalf("%s has no registered hash", s.Filename)
		} else if got := hashFor(data); got != want {
			t.Fatalf("%s hash = %s, want %s (regenerate the hashes map)", s.Filename, got, want)
		}
	}
}

func TestPermittedArgs(t *testing.T) {
	// Ensure each script declares at least one allow-listed arg (psrun rejects
	// scripts with no args if the caller passes any).
	for _, s := range All() {
		if len(s.PermittedArgs) == 0 {
			t.Fatalf("script %q has no permitted args", s.Name)
		}
	}
}

func TestScriptContentIsPowerShell(t *testing.T) {
	data, _ := Load("lcm")
	if !strings.HasPrefix(strings.TrimSpace(string(data)), "#") {
		t.Fatalf("lcm.ps1 does not start with a comment")
	}
}
