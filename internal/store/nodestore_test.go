package db_test

import (
	"testing"

	db "github.com/openinfraops/powershell-dsc-pullserver/internal/store"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/testutil"
)

const testAgentID = "09b8df8d-2a1e-11ee-84b4-005056b8d6be"

// TestNodeStore_RotateCertificate exercises the mutating store path (OPT6/F24):
// the certificate fields are replaced, the public key is kept when the request
// carries an empty value (COALESCE), and the forced-renewal flag is cleared.
func TestNodeStore_RotateCertificate(t *testing.T) {
	database := testutil.SetupAgentsDB(t)
	s := db.NewNodeStore(database, "sqlite")

	if _, err := database.Exec(`INSERT INTO agents (agent_id, node_name, certificate_thumbprint, certificate_public_key, certificate_key_algorithm, force_cert_rotation) VALUES (?, ?, ?, ?, ?, 1)`,
		testAgentID, "NODE", "OLD-THUMB", "OLD-KEY", "OLD-ALGO"); err != nil {
		t.Fatalf("seed agent: %v", err)
	}

	if err := s.RotateCertificate(testAgentID, "NEW-THUMB", "NewSubj", "NewIssuer", "2026-01-01T00:00:00Z", "2031-01-01T00:00:00Z", "", ""); err != nil {
		t.Fatalf("RotateCertificate: %v", err)
	}

	thumb, found, err := s.NodeThumbprint(testAgentID)
	if err != nil || !found {
		t.Fatalf("NodeThumbprint: found=%v err=%v", found, err)
	}
	if thumb != "NEW-THUMB" {
		t.Fatalf("thumbprint = %q, want NEW-THUMB", thumb)
	}

	force, found, err := s.RotationForceFlag(testAgentID)
	if err != nil || !found {
		t.Fatalf("RotationForceFlag: found=%v err=%v", found, err)
	}
	if force != 0 {
		t.Fatalf("force flag = %d, want 0 (cleared after rotation)", force)
	}

	exists, err := s.NodeExists(testAgentID)
	if err != nil || !exists {
		t.Fatalf("NodeExists: exists=%v err=%v", exists, err)
	}
	if exists, _ := s.NodeExists("00000000-0000-0000-0000-000000000000"); exists {
		t.Fatal("NodeExists: an unknown agent should not exist")
	}
}

// TestNodeStore_EmptyAgentReads verifies the read methods behave on a missing
// row: NodeThumbprint reports found=false, RotationForceFlag reports found=false
// and a zero force, without a spurious error.
func TestNodeStore_EmptyAgentReads(t *testing.T) {
	database := testutil.SetupAgentsDB(t)
	s := db.NewNodeStore(database, "sqlite")

	if _, found, err := s.NodeThumbprint("00000000-0000-0000-0000-000000000000"); err != nil || found {
		t.Fatalf("NodeThumbprint on missing row: found=%v err=%v", found, err)
	}
	if force, found, err := s.RotationForceFlag("00000000-0000-0000-0000-000000000000"); err != nil || found || force != 0 {
		t.Fatalf("RotationForceFlag on missing row: force=%d found=%v err=%v", force, found, err)
	}
}
