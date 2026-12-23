package modules

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// makeZip builds an in-memory zip from a set of entries (name -> content).
func makeZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create %q: %v", name, err)
		}
		w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func checksumOf(t *testing.T, b []byte) string {
	t.Helper()
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestInstallNestedModule(t *testing.T) {
	root := t.TempDir()
	in := NewInstaller(root, false)
	zipBytes := makeZip(t, map[string]string{
		"xPSDesiredStateConfiguration/2.0.0/xPSDesiredStateConfiguration.psd1": "# manifest",
		"xPSDesiredStateConfiguration/2.0.0/DSCResources/":                     "",
	})
	inst, err := in.Install("xPSDesiredStateConfiguration", "2.0.0", zipBytes, checksumOf(t, zipBytes))
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if inst.Dir != filepath.Join(root, "xPSDesiredStateConfiguration") {
		t.Fatalf("Dir = %q", inst.Dir)
	}
	if _, err := os.Stat(filepath.Join(inst.Dir, "2.0.0", "xPSDesiredStateConfiguration.psd1")); err != nil {
		t.Fatalf("manifest not extracted: %v", err)
	}
}

func TestChecksumMismatchRejected(t *testing.T) {
	root := t.TempDir()
	in := NewInstaller(root, false)
	zipBytes := makeZip(t, map[string]string{"mod/file.psm1": "content"})
	_, err := in.Install("mod", "1.0", zipBytes, strings.Repeat("0", 64))
	var cm *ErrChecksumMismatch
	if err == nil || !errors.As(err, &cm) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
}

func TestZipSlipRejected(t *testing.T) {
	root := t.TempDir()
	in := NewInstaller(root, false)
	zipBytes := makeZip(t, map[string]string{"../../evil.txt": "pwned"})
	_, err := in.Install("mod", "1.0", zipBytes, "")
	if err == nil {
		t.Fatalf("zip-slip should be rejected")
	}
	if !strings.Contains(err.Error(), "escape") && !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("err = %v", err)
	}
	// The file must not exist outside the root.
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "evil.txt")); err == nil {
		t.Fatalf("escaped file was written")
	}
}

func TestAbsolutePathRejected(t *testing.T) {
	root := t.TempDir()
	in := NewInstaller(root, false)
	zipBytes := makeZip(t, map[string]string{"/etc/passwd": "bad"})
	if _, err := in.Install("mod", "1.0", zipBytes, ""); err == nil {
		t.Fatalf("absolute path should be rejected")
	}
}

func TestOverwriteGuard(t *testing.T) {
	root := t.TempDir()
	zipBytes := makeZip(t, map[string]string{"mod/file.psm1": "v1"})
	in := NewInstaller(root, false)
	if _, err := in.Install("mod", "1.0", zipBytes, ""); err != nil {
		t.Fatalf("first install: %v", err)
	}
	// Second install without overwrite should be refused.
	zipBytes2 := makeZip(t, map[string]string{"mod/file.psm1": "v2"})
	if _, err := in.Install("mod", "1.0", zipBytes2, ""); err == nil {
		t.Fatalf("overwrite should be refused when AllowOverwrite=false")
	}
	// With overwrite allowed it succeeds.
	in2 := NewInstaller(root, true)
	if _, err := in2.Install("mod", "1.0", zipBytes2, ""); err != nil {
		t.Fatalf("overwrite install: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "mod", "file.psm1"))
	if string(data) != "v2" {
		t.Fatalf("file content = %q, want v2", data)
	}
}
