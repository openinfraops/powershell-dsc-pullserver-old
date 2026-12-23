package engine

import (
	"fmt"
	"os"
	"path/filepath"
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
