package dscpm

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/netclient"
)

// serverCA writes the httptest TLS server's certificate to a PEM file so the
// client can trust it (no InsecureSkipVerify anywhere).
func serverCA(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatalf("write ca.pem: %v", err)
	}
	return path
}

// testServer wraps an httptest server that mimics the MS-DSCPM server side: it
// validates the registration signature and the request URL shapes and records
// what it received.
type testServer struct {
	srv      *httptest.Server
	key      []byte
	gotAuth  atomic.Value // string
	gotXMS   atomic.Value // string
	gotBody  atomic.Value // []byte
	gotPath  atomic.Value // string
	handlers map[string]http.HandlerFunc
}

// newTestServer starts an httptest TLS server with the given registration key and
// route handlers keyed by "METHOD path" (without the Host). Unknown routes 404.
func newTestServer(t *testing.T, key string) *testServer {
	t.Helper()
	ts := &testServer{key: []byte(key), handlers: map[string]http.HandlerFunc{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/PSDSCPullServer.svc/", func(w http.ResponseWriter, r *http.Request) {
		ts.record(r)
		key := r.Method + " " + r.URL.Path
		if h, ok := ts.handlers[key]; ok {
			h(w, r)
			return
		}
		http.NotFound(w, r)
	})
	ts.srv = httptest.NewTLSServer(mux)
	t.Cleanup(ts.srv.Close)
	return ts
}

// record captures the last request's auth, date, body and path for assertions,
// then restores the body so the handler can still read it.
func (ts *testServer) record(r *http.Request) {
	ts.gotAuth.Store(r.Header.Get("Authorization"))
	ts.gotXMS.Store(r.Header.Get("x-ms-date"))
	var buf bytes.Buffer
	if _, _ = io.Copy(&buf, r.Body); buf.Len() > 0 {
		ts.gotBody.Store(buf.Bytes())
	}
	r.Body = io.NopCloser(bytes.NewReader(buf.Bytes()))
	ts.gotPath.Store(r.URL.Path)
}

// assertValidSignature verifies the Shared signature against the store's key.
func (ts *testServer) assertValidSignature(t *testing.T, body []byte, xmsDate, auth string) {
	t.Helper()
	bodyHash := sha256.Sum256(body)
	sig := hmac.New(sha256.New, ts.key)
	sig.Write([]byte(base64.StdEncoding.EncodeToString(bodyHash[:]) + "\n" + xmsDate))
	expected := base64.StdEncoding.EncodeToString(sig.Sum(nil))
	got := strings.TrimPrefix(auth, "Shared ")
	if !hmac.Equal([]byte(got), []byte(expected)) {
		t.Fatalf("invalid signature: got %q want %q", got, expected)
	}
}

// newClient builds a dscpm.Client pointed at ts.srv, trusting its CA.
func (ts *testServer) newClient(t *testing.T) *Client {
	t.Helper()
	opts := netclient.Options{
		CAFile:          serverCA(t, ts.srv),
		ConnectTimeout:  2 * time.Second,
		ResponseTimeout: 3 * time.Second,
		Retry:           netclient.RetryOptions{MaxRetries: 0},
	}
	hc, err := netclient.New(opts)
	if err != nil {
		t.Fatalf("netclient.New: %v", err)
	}
	return New(hc, ts.srv.URL+"/PSDSCPullServer.svc")
}

func TestRegisterURLAndSignature(t *testing.T) {
	key := "test-registration-key"
	ts := newTestServer(t, key)
	ts.handlers["PUT /PSDSCPullServer.svc/Nodes(AgentId='node-1')"] = func(w http.ResponseWriter, r *http.Request) {
		ts.assertValidSignature(t, mustBody(t, ts.gotBody), ts.gotXMS.Load().(string), ts.gotAuth.Load().(string))
		json.NewEncoder(w).Encode(RegisterResponse{AgentId: "node-1"})
	}
	c := ts.newClient(t)
	got, err := c.Register(context.Background(), "node-1", RegisterRequest{
		AgentInformation: AgentInfo{NodeName: "web-01", LCMVersion: "3.0.0"},
		RegistrationInformation: RegistrationInfo{
			RegistrationMessageType: "Initial",
			CertificateInformation:  CertInfo{Thumbprint: "abc", Subject: "CN=web-01"},
		},
	}, []byte(key))
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if got != "node-1" {
		t.Fatalf("Register = %q, want node-1", got)
	}
	if p := ts.gotPath.Load().(string); p != "/PSDSCPullServer.svc/Nodes(AgentId='node-1')" {
		t.Fatalf("path = %q", p)
	}
}

func TestRegisterServerError(t *testing.T) {
	ts := newTestServer(t, "key")
	ts.handlers["PUT /PSDSCPullServer.svc/Nodes(AgentId='n')"] = func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Unauthorized: invalid signature", http.StatusUnauthorized)
	}
	c := ts.newClient(t)
	_, err := c.Register(context.Background(), "n", RegisterRequest{}, []byte("key"))
	if err == nil {
		t.Fatalf("Register should fail on 401")
	}
	if statusCode(err) != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", statusCode(err))
	}
}

func TestGetDscAction(t *testing.T) {
	ts := newTestServer(t, "key")
	ts.handlers["POST /PSDSCPullServer.svc/Nodes(AgentId='n')/GetDscAction"] = func(w http.ResponseWriter, r *http.Request) {
		var req GetDscActionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode GetDscAction body: %v", err)
		}
		if len(req.ClientStatus) != 1 || req.ClientStatus[0].ConfigurationName != "web" {
			t.Errorf("ClientStatus = %+v", req.ClientStatus)
		}
		w.Header().Set("ProtocolVersion", "2.0")
		json.NewEncoder(w).Encode(GetDscActionResponse{
			NodeStatus: "OK",
			Details:    []ActionDetail{{ConfigurationName: "web", Status: "OK"}},
		})
	}
	c := ts.newClient(t)
	resp, hdr, err := c.GetDscAction(context.Background(), "n", []ClientStatus{
		{Checksum: "abc", ChecksumAlgorithm: "SHA-256", ConfigurationName: "web"},
	})
	if err != nil {
		t.Fatalf("GetDscAction: %v", err)
	}
	if resp.NodeStatus != "OK" {
		t.Fatalf("NodeStatus = %q", resp.NodeStatus)
	}
	if len(resp.Details) != 1 || resp.Details[0].Status != "OK" {
		t.Fatalf("Details = %+v", resp.Details)
	}
	if hdr.Get("ProtocolVersion") != "2.0" {
		t.Fatalf("ProtocolVersion = %q", hdr.Get("ProtocolVersion"))
	}
}

func TestConfigurationContent(t *testing.T) {
	mof := []byte("// MOF content")
	ts := newTestServer(t, "key")
	ts.handlers["GET /PSDSCPullServer.svc/Nodes(AgentId='n')/Configurations(ConfigurationName='web')/ConfigurationContent"] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Checksum", "ABCDEF")
		w.Header().Set("ChecksumAlgorithm", "SHA-256")
		w.Header().Set("DSC-certificateRotation", "True")
		w.Write(mof)
	}
	c := ts.newClient(t)
	data, hdr, err := c.ConfigurationContent(context.Background(), "n", "web")
	if err != nil {
		t.Fatalf("ConfigurationContent: %v", err)
	}
	if !bytes.Equal(data, mof) {
		t.Fatalf("body = %q", data)
	}
	if hdr.Get("Checksum") != "ABCDEF" {
		t.Fatalf("checksum = %q", hdr.Get("Checksum"))
	}
	if !HeaderCertificateRotation(hdr) {
		t.Fatalf("expected certificate-rotation hint")
	}
}

func TestModuleContent(t *testing.T) {
	zip := []byte("PK\x03\x04zip")
	ts := newTestServer(t, "key")
	ts.handlers["GET /PSDSCPullServer.svc/Modules(ModuleName='xPSDesiredStateConfiguration',ModuleVersion='2.0.0')/ModuleContent"] = func(w http.ResponseWriter, r *http.Request) {
		if cs := r.URL.Query().Get("Checksum"); cs != "DEADBEEF" {
			t.Errorf("Checksum query = %q", cs)
		}
		w.Header().Set("Checksum", "DEADBEEF")
		w.Write(zip)
	}
	c := ts.newClient(t)
	data, hdr, err := c.ModuleContent(context.Background(), "xPSDesiredStateConfiguration", "2.0.0", "DEADBEEF")
	if err != nil {
		t.Fatalf("ModuleContent: %v", err)
	}
	if !bytes.Equal(data, zip) {
		t.Fatalf("body = %q", data)
	}
	if hdr.Get("Checksum") != "DEADBEEF" {
		t.Fatalf("checksum = %q", hdr.Get("Checksum"))
	}
}

func TestSendReport(t *testing.T) {
	ts := newTestServer(t, "key")
	ts.handlers["POST /PSDSCPullServer.svc/Nodes(AgentId='n')/SendReport"] = func(w http.ResponseWriter, r *http.Request) {
		var rep Report
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
			t.Errorf("decode report: %v", err)
		}
		if rep.JobId != "job-1" {
			t.Errorf("JobId = %q", rep.JobId)
		}
		w.Header().Set("ProtocolVersion", "2.0")
		w.WriteHeader(http.StatusCreated)
	}
	c := ts.newClient(t)
	hdr, err := c.SendReport(context.Background(), "n", Report{JobId: "job-1", ReportFormatVersion: "2.0"})
	if err != nil {
		t.Fatalf("SendReport: %v", err)
	}
	if hdr.Get("ProtocolVersion") != "2.0" {
		t.Fatalf("ProtocolVersion = %q", hdr.Get("ProtocolVersion"))
	}
}

func TestCertificateRotation(t *testing.T) {
	ts := newTestServer(t, "key")
	ts.handlers["POST /PSDSCPullServer.svc/Nodes(AgentId='n')/CertificateRotation"] = func(w http.ResponseWriter, r *http.Request) {
		var req RotationRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode rotation: %v", err)
		}
		if req.RotationInformation.CertificateInformation.Thumbprint != "newthumb" {
			t.Errorf("thumbprint = %q", req.RotationInformation.CertificateInformation.Thumbprint)
		}
		w.Header().Set("ProtocolVersion", "2.0")
		w.WriteHeader(http.StatusCreated)
	}
	c := ts.newClient(t)
	hdr, err := c.CertificateRotation(context.Background(), "n", CertInfo{Thumbprint: "newthumb", Subject: "CN=web-01"})
	if err != nil {
		t.Fatalf("CertificateRotation: %v", err)
	}
	if hdr.Get("ProtocolVersion") != "2.0" {
		t.Fatalf("ProtocolVersion = %q", hdr.Get("ProtocolVersion"))
	}
}

func TestURLSegmentEscaping(t *testing.T) {
	ts := &testServer{key: []byte("k")}
	c := &Client{hc: nil, base: "https://host/PSDSCPullServer.svc"}
	if got := c.registerURL(nodesSegment("a b")); got != "https://host/PSDSCPullServer.svc/Nodes(AgentId='a b')" {
		t.Fatalf("registerURL = %q", got)
	}
	if got := c.configURL(nodesSegment("n"), configSegment("my config")); got != "https://host/PSDSCPullServer.svc/Nodes(AgentId='n')/Configurations(ConfigurationName='my config')/ConfigurationContent" {
		t.Fatalf("configURL = %q", got)
	}
	if got := c.moduleURL(modulesSegment("m", "1.0")); got != "https://host/PSDSCPullServer.svc/Modules(ModuleName='m',ModuleVersion='1.0')/ModuleContent" {
		t.Fatalf("moduleURL = %q", got)
	}
	_ = ts
}

func TestGetReports(t *testing.T) {
	report := []byte(`{"JobId":"job-1","Status":"Success"}`)
	ts := newTestServer(t, "key")
	ts.handlers["GET /PSDSCPullServer.svc/Nodes(AgentId='n')/Reports(JobId='job-1')"] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ProtocolVersion", "2.0")
		w.Write(report)
	}
	c := ts.newClient(t)
	data, hdr, err := c.GetReports(context.Background(), "n", "job-1")
	if err != nil {
		t.Fatalf("GetReports: %v", err)
	}
	if !bytes.Equal(data, report) {
		t.Fatalf("body = %q", data)
	}
	if hdr.Get("ProtocolVersion") != "2.0" {
		t.Fatalf("ProtocolVersion = %q", hdr.Get("ProtocolVersion"))
	}
}

// mustBody returns the recorded body as the raw bytes.
func mustBody(t *testing.T, v atomic.Value) []byte {
	t.Helper()
	if v.Load() == nil {
		return nil
	}
	return v.Load().([]byte)
}
