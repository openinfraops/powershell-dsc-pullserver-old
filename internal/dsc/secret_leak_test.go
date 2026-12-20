package dsc

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/auth"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/platform/logs"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/testutil"
)

// Secret values used by the F25 secret-leak regression tests. They must never
// appear in captured log output: the code paths that handle them (DSC
// registration, API-token auth) must not log the key/token itself.
const (
	secretRegKey   = "SECRET-registration-key-7f3c9a2b-4d5e-4f6a-8b1c-d0e1f2a3b4c5-donot-log"
	secretAPIToken = "SECRET-api-token-value-zzX99-AbCdEfGhIjKlMnOpQrStUvWxYz-donot-log"
)

// captureSlog installs a debug-level text slog handler and routes every rendered
// log line to the returned buffer via logs.SetTestWriter. It restores the
// previous logger, the slog default and the test writer on teardown, so the
// capture never leaks into later tests.
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	saved := logs.CurrentSlog()
	logs.SetupSlog("debug", "text")
	logs.SetTestWriter(buf)
	t.Cleanup(func() {
		logs.SetTestWriter(nil)
		logs.SetSlog(saved)
	})
	return buf
}

// TestSecretLeak_RegistrationKeyNotLogged is the F25 regression guard for the
// DSC registration path: the configured registration key (config.Current.
// DSCPullServer.RegistrationKey) is used to verify the request signature, and
// must never be written to the log. An invalid signature is sent so the
// [REGISTER][AUTH] failure line is emitted -- the test asserts the failure line
// IS captured (non-vacuous) and that the registration key is NOT in it.
func TestSecretLeak_RegistrationKeyNotLogged(t *testing.T) {
	database := setupDSCIntegrationDB(t)
	injectDSCShared(t, database, "sqlite", secretRegKey, true)

	buf := captureSlog(t)

	// Any non-matching signature reaches the signature check and is refused.
	body := []byte(`{"AgentInformation":{"NodeName":"leak-node","LCMVersion":"1.0"}}`)
	req := dscRegisterRequest(t, body, dscRegAgentID, nil)
	req.Header.Set("Authorization", "Shared invalid-signature-AAAAAAAAAAAAAAAA")
	rec := httptest.NewRecorder()
	RegisterHandler(database)(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for an invalid signature, got %d (body: %s)", rec.Code, rec.Body.String())
	}

	out := buf.String()
	if strings.Contains(out, secretRegKey) {
		t.Fatalf("DSC registration key leaked into log output:\n%s", out)
	}
	if !strings.Contains(out, "invalid DSC registration signature") {
		t.Fatalf("expected the auth-failure log line to be captured, got:\n%s", out)
	}
}

// TestSecretLeak_APITokenNotLogged is the F25 regression guard for the API-token
// path: a token presented in the "Authorization: Token <token>" header is
// validated but must never be written to the log. An unknown token is sent so
// the middleware exercises the token branch and refuses it (401) without
// reaching the wrapped handler. The test asserts the presented API token never
// appears in the captured output.
func TestSecretLeak_APITokenNotLogged(t *testing.T) {
	database := testutil.SetupAgentsDB(t)

	buf := captureSlog(t)

	// next is a sentinel that fails the test if it is reached: an unknown token
	// must never pass the middleware.
	reached := false
	authmw := auth.JwtOrAPITokenAuthMiddleware(database)
	handler := authmw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/agents", nil)
	req.Header.Set("Authorization", "Token "+secretAPIToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for an unknown API token, got %d (body: %s)", rec.Code, rec.Body.String())
	}
	if reached {
		t.Fatal("unknown API token must not reach the wrapped handler")
	}
	if strings.Contains(buf.String(), secretAPIToken) {
		t.Fatalf("API token leaked into log output:\n%s", buf.String())
	}
}
