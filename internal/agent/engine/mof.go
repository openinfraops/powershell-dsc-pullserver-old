package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// writeMOFFile writes mof to workDir/<sanitized config name>.mof. The file name
// is derived from the configuration name but sanitized so a config name cannot
// become an unsafe path. It returns the absolute path.
func writeMOFFile(workDir, configName string, mof []byte) (string, error) {
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return "", fmt.Errorf("engine: create work dir: %w", err)
	}
	name := sanitizeName(configName)
	path := filepath.Join(workDir, name+".mof")
	if err := os.WriteFile(path, mof, 0o600); err != nil {
		return "", fmt.Errorf("engine: write mof: %w", err)
	}
	return path, nil
}

// sanitizeName makes a configuration name safe for use as a file name.
func sanitizeName(s string) string {
	s = strings.TrimSpace(s)
	repl := strings.NewReplacer(
		"\\", "_",
		"/", "_",
		":", "_",
		"*", "_",
		"?", "_",
		"\"", "_",
		"<", "_",
		">", "_",
		"|", "_",
	)
	s = repl.Replace(s)
	if s == "" || s == "." || s == ".." {
		// Fall back to a digest so an empty/invalid name never collides.
		sum := sha256.Sum256([]byte(s))
		return "config-" + hex.EncodeToString(sum[:8])
	}
	return s
}
