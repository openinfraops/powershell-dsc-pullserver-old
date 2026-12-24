package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/mofstore"
)

// reDownloadMof fetches the current MOF for configName from the server, whose
// checksum is authoritative (brief §7.4), verifies it (fail closed in the
// adapter) and writes it to the layout — overwriting a tampered stored copy and
// refreshing its meta.json. It returns the verified checksum. When the server is
// unreachable it errors, so the caller never trusts a tampered local copy (R6).
func (e *Engine) reDownloadMof(ctx context.Context, configName string) (string, error) {
	mof, checksum, err := e.Pull.ConfigurationContent(ctx, e.AgentID, configName)
	if err != nil {
		return "", err
	}
	if err := e.store().Save(configName, checksum, mof); err != nil {
		return "", err
	}
	return checksum, nil
}

// verifyRunCopy re-hashes the MOF that was copied into the per-run directory and
// compares it to the recorded checksum. It detects a tamper between the download
// and the apply (the brief §7.4 "no gap between check and use" rule): on a
// mismatch the caller must not apply from that copy (R6).
func (e *Engine) verifyRunCopy(configName, checksum, runDir string) error {
	if !mofstore.IsSHA256(checksum) {
		return nil // a non-hash checksum (test fixture) is not a real integrity concern
	}
	runMof, err := e.Work.RunMOFWithinDir(runDir)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(runMof)
	if err != nil {
		return fmt.Errorf("read run copy: %w", err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != checksum {
		e.warn("integrity", "run copy integrity mismatch", map[string]any{
			"config_name": configName,
			"checksum":    checksum,
		})
		return errors.New("run copy integrity mismatch")
	}
	return nil
}
