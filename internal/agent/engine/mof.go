package engine

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// writeMOFFile writes mof to path atomically: it writes to a temp file in the
// same directory, fsyncs, then renames it over the destination. A failed or
// interrupted write never leaves a half-written MOF at the destination (brief
// §7.4). The path is fully determined by the caller (the on-disk layout in the
// paths package), so no server-supplied name is interpolated here.
func writeMOFFile(path string, mof []byte) (string, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("engine: create dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".mof-*.tmp")
	if err != nil {
		return "", fmt.Errorf("engine: create temp mof: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename

	if _, err := tmp.Write(mof); err != nil {
		tmp.Close()
		return "", fmt.Errorf("engine: write temp mof: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", fmt.Errorf("engine: sync temp mof: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("engine: close temp mof: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
			return "", fmt.Errorf("engine: remove existing mof: %w", rmErr)
		}
		if err := os.Rename(tmpName, path); err != nil {
			return "", fmt.Errorf("engine: rename mof: %w", err)
		}
	}
	return path, nil
}

// ModuleRef is a module required by a MOF, parsed from its document headers.
type ModuleRef struct {
	Name    string
	Version string
}

// pragmaModuleRe matches the #pragma ModuleName/ModuleVersion lines the DSC
// compiler emits in a MOF document header (case-insensitive, quotes optional).
// The compiler writes the name either as `ModuleName` or `module`; both forms
// and the version are matched here.
var (
	pragmaModuleRe  = regexp.MustCompile(`(?i)^\s*#pragma\s+module(?:name)?\s*=\s*["']?([^"'\s]+)["']?`)
	pragmaVersionRe = regexp.MustCompile(`(?i)^\s*#pragma\s+moduleversion\s*=\s*["']?([^"'\s]+)["']?`)
)

// parseModules extracts the ModuleName/ModuleVersion pairs from a MOF document.
// It parses the #pragma lines the compiler writes; a MOF with no module pragma
// yields an empty list (a no-op for the module flow).
func parseModules(mof []byte) []ModuleRef {
	var out []ModuleRef
	var cur ModuleRef
	for _, raw := range bytes.Split(mof, []byte("\n")) {
		s := strings.TrimSpace(string(raw))
		if s == "" {
			continue
		}
		if m := pragmaModuleRe.FindStringSubmatch(s); m != nil {
			// A new module begins; flush any pending (name-only) module first.
			if cur.Name != "" {
				out = append(out, cur)
			}
			cur = ModuleRef{Name: m[1]}
			continue
		}
		if m := pragmaVersionRe.FindStringSubmatch(s); m != nil {
			if cur.Name != "" {
				cur.Version = m[1]
			}
			continue
		}
	}
	if cur.Name != "" {
		out = append(out, cur)
	}
	return out
}

// copyFile copies src to dst atomically, re-reading the source bytes so the
// destination is a byte-identical copy of what is on disk. It is used to hand a
// verified MOF to the apply script with no gap between check and use.
func copyFile(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", fmt.Errorf("engine: open %s: %w", src, err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", fmt.Errorf("engine: create run dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".runmof-*.tmp")
	if err != nil {
		return "", fmt.Errorf("engine: create temp run mof: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return "", fmt.Errorf("engine: copy %s: %w", src, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", fmt.Errorf("engine: sync run mof: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("engine: close run mof: %w", err)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		if rmErr := os.Remove(dst); rmErr != nil && !os.IsNotExist(rmErr) {
			return "", fmt.Errorf("engine: remove existing run mof: %w", rmErr)
		}
		if err := os.Rename(tmpName, dst); err != nil {
			return "", fmt.Errorf("engine: rename run mof: %w", err)
		}
	}
	return dst, nil
}

// removeAll best-effort removes a path and its contents. It is used to clean up
// per-run directories after a run (brief §7.4); a failure is logged by the
// caller, never fatal.
func removeAll(path string) error {
	if path == "" {
		return nil
	}
	return os.RemoveAll(path)
}
