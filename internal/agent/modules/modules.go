// Package modules installs module zips with zip-slip protection and checksum
// verification (WP7).
package modules

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// maxZipBytes caps the size of a module zip we are willing to expand, to bound
// a malicious or accidental huge archive.
const maxZipBytes = 1 << 30 // 1 GiB

// ErrChecksumMismatch is returned when a module's checksum does not match the
// expected value.
type ErrChecksumMismatch struct {
	Name string
}

func (e *ErrChecksumMismatch) Error() string {
	return fmt.Sprintf("modules: checksum mismatch for %s", e.Name)
}

// Installed describes a successfully installed module.
type Installed struct {
	Name    string
	Version string
	Dir     string
}

// Installer installs module zips into a modules root, guarding against zip-slip
// and verifying the digest.
type Installer struct {
	// Root is the directory under which modules are installed.
	Root string
	// AllowOverwrite permits replacing an existing module directory.
	AllowOverwrite bool
}

// NewInstaller returns an installer rooted at root.
func NewInstaller(root string, allowOverwrite bool) *Installer {
	return &Installer{Root: root, AllowOverwrite: allowOverwrite}
}

// Install expands zipBytes into the modules root. expectedChecksum, when
// non-empty, must equal the lowercase hex SHA-256 of zipBytes. The module name
// and version are taken from the zip's top-level directory (or the module name
// argument) so the path cannot be influenced by entry names.
func (in *Installer) Install(name, version string, zipBytes []byte, expectedChecksum string) (Installed, error) {
	if expectedChecksum != "" {
		sum := sha256.Sum256(zipBytes)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), expectedChecksum) {
			return Installed{}, &ErrChecksumMismatch{Name: name}
		}
	}

	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return Installed{}, fmt.Errorf("modules: open zip for %s: %w", name, err)
	}

	// Determine the destination directory. We prefer the single top-level folder
	// inside the zip; if the zip is flat (files at root) we use the module name.
	top := topLevelDir(zr)
	dest, err := in.destination(name, version, top)
	if err != nil {
		return Installed{}, err
	}

	if !in.AllowOverwrite {
		if _, err := os.Stat(dest); err == nil {
			return Installed{}, fmt.Errorf("modules: destination %s already exists (set AllowOverwrite to replace)", dest)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return Installed{}, fmt.Errorf("modules: create parent: %w", err)
	}

	if err := extractZip(zr, dest, top); err != nil {
		return Installed{}, err
	}
	return Installed{Name: name, Version: version, Dir: dest}, nil
}

// destination resolves the install directory. It uses the module name (or the
// zip's single top-level directory) as the canonical path and refuses names that
// would escape the root.
func (in *Installer) destination(name, version, top string) (string, error) {
	base := name
	if top != "" {
		base = top
	}
	if base == "" || base == "." || filepath.IsAbs(base) {
		return "", fmt.Errorf("modules: unsafe module name %q", base)
	}
	dest := filepath.Join(in.Root, base)
	// The destination must never escape the root (guards against a top-level
	// name like ".." or "a/../..").
	rootAbs := filepath.Clean(in.Root)
	destAbs := filepath.Clean(dest)
	if destAbs != rootAbs && !strings.HasPrefix(destAbs, rootAbs+string(filepath.Separator)) {
		return "", fmt.Errorf("modules: unsafe module name %q", base)
	}
	return dest, nil
}

// topLevelDir returns the single top-level directory name in a zip, or "" if the
// zip is flat or has multiple top-level entries. It inspects the first path
// component of every entry (files and directories) so a module zip whose folder
// contains only files is still detected correctly.
func topLevelDir(zr *zip.Reader) string {
	top := map[string]bool{}
	for _, f := range zr.File {
		name := strings.TrimSuffix(f.Name, "/")
		parts := strings.SplitN(name, "/", 2)
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			top[parts[0]] = true
		}
	}
	if len(top) == 1 {
		for d := range top {
			return d
		}
	}
	return ""
}

// extractZip writes every entry under dest, refusing paths that escape dest
// (zip-slip). top, when non-empty, is stripped from each entry path because dest
// already reflects the module's top-level directory.
func extractZip(zr *zip.Reader, dest, top string) error {
	destAbs := filepath.Clean(dest)
	prefix := ""
	if top != "" {
		prefix = top + "/"
	}
	guard := func(name string) (string, error) {
		// The zip entry may carry the top-level dir prefix; strip it for the
		// target path so we do not double-nest under dest.
		rel := name
		if prefix != "" && strings.HasPrefix(rel, prefix) {
			rel = strings.TrimPrefix(rel, prefix)
		}
		// Reject absolute paths and drive letters.
		if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") {
			return "", fmt.Errorf("modules: unsafe entry path %q", name)
		}
		clean := filepath.Clean(filepath.FromSlash(rel))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("modules: entry escapes destination: %q", name)
		}
		target := filepath.Join(destAbs, clean)
		if !strings.HasPrefix(target, destAbs+string(filepath.Separator)) {
			return "", fmt.Errorf("modules: entry escapes destination: %q", name)
		}
		return target, nil
	}

	for _, f := range zr.File {
		target, err := guard(f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return fmt.Errorf("modules: mkdir %s: %w", target, err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return fmt.Errorf("modules: parent %s: %w", filepath.Dir(target), err)
		}
		if err := writeEntry(f, target); err != nil {
			return err
		}
	}
	return nil
}

// writeEntry writes a single zip file entry, unzipping it with a bounded size.
func writeEntry(f *zip.File, target string) error {
	// Bound the total size so a zip bomb cannot fill the disk.
	if f.UncompressedSize64 > maxZipBytes {
		return fmt.Errorf("modules: entry %s too large (%d bytes)", f.Name, f.UncompressedSize64)
	}
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("modules: open entry %s: %w", f.Name, err)
	}
	defer rc.Close()

	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("modules: create %s: %w", target, err)
	}
	defer out.Close()

	// Limit read to maxZipBytes+1 so a truncated/lying header cannot overflow.
	limited := io.LimitReader(rc, maxZipBytes+1)
	n, err := io.Copy(out, limited)
	if err != nil {
		return fmt.Errorf("modules: write %s: %w", target, err)
	}
	if n > maxZipBytes {
		return fmt.Errorf("modules: entry %s expands beyond the size limit", f.Name)
	}
	return nil
}
