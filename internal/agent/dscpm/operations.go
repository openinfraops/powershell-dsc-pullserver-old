package dscpm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// headerRotation is the response header the server sets to solicit a
// certificate rotation (§2.2.2.8).
const headerRotation = "DSC-certificateRotation"

// HeaderCertificateRotation reports whether a server response solicits a
// certificate rotation. It is set on GetDscAction, ConfigurationContent and
// SendReport responses.
func HeaderCertificateRotation(h http.Header) bool {
	return h.Get(headerRotation) == "True"
}

// ReadBody reads a bounded response body and returns it. It defers to the
// netclient size limit; the caller is responsible for closing resp.Body.
func ReadBody(resp *http.Response) ([]byte, error) {
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// GetDscAction asks the server whether the node must apply a configuration
// (§3.10). statuses are the checksums of the configurations the node already
// has. The response indicates whether to apply, reboot or do nothing.
func (c *Client) GetDscAction(ctx context.Context, agentID string, statuses []ClientStatus) (*GetDscActionResponse, http.Header, error) {
	req := GetDscActionRequest{ClientStatus: statuses}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, nil, fmt.Errorf("dscpm: getdscaction: marshal: %w", err)
	}
	u := c.getdscActionURL(nodesSegment(agentID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("dscpm: getdscaction: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(ctx, httpReq)
	if err != nil {
		return nil, nil, fmt.Errorf("dscpm: getdscaction: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, resp.Header, newStatusError("getdscaction", resp)
	}
	var out GetDscActionResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, resp.Header, fmt.Errorf("dscpm: getdscaction: decode: %w", err)
	}
	return &out, resp.Header, nil
}

// ConfigurationContent downloads the MOF for a configuration (§3.5). It returns
// the raw bytes plus the response headers (which carry the checksum and the
// certificate-rotation hint).
func (c *Client) ConfigurationContent(ctx context.Context, agentID, configName string) ([]byte, http.Header, error) {
	u := c.configURL(nodesSegment(agentID), configSegment(configName))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("dscpm: configurationcontent: build request: %w", err)
	}
	resp, err := c.hc.Do(ctx, httpReq)
	if err != nil {
		return nil, nil, fmt.Errorf("dscpm: configurationcontent: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.Header, newStatusError("configurationcontent", resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, resp.ContentLength))
	if err != nil {
		return nil, resp.Header, fmt.Errorf("dscpm: configurationcontent: read: %w", err)
	}
	return data, resp.Header, nil
}

// ModuleContent downloads a module zip (§3.4). checksum is optional; when
// non-empty it is passed as the Checksum query parameter so the server verifies
// the stored blob before serving it.
func (c *Client) ModuleContent(ctx context.Context, moduleName, moduleVersion, checksum string) ([]byte, http.Header, error) {
	u := c.moduleURL(modulesSegment(moduleName, moduleVersion))
	if checksum != "" {
		u += "?Checksum=" + checksum
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("dscpm: modulecontent: build request: %w", err)
	}
	resp, err := c.hc.Do(ctx, httpReq)
	if err != nil {
		return nil, nil, fmt.Errorf("dscpm: modulecontent: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.Header, newStatusError("modulecontent", resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, resp.ContentLength))
	if err != nil {
		return nil, resp.Header, fmt.Errorf("dscpm: modulecontent: read: %w", err)
	}
	return data, resp.Header, nil
}

// SendReport posts a report to the server (§3.11). It returns the response
// headers (which may carry the certificate-rotation hint).
func (c *Client) SendReport(ctx context.Context, agentID string, report Report) (http.Header, error) {
	body, err := json.Marshal(report)
	if err != nil {
		return nil, fmt.Errorf("dscpm: sendreport: marshal: %w", err)
	}
	u := c.reportURL(nodesSegment(agentID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("dscpm: sendreport: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(ctx, httpReq)
	if err != nil {
		return nil, fmt.Errorf("dscpm: sendreport: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return resp.Header, newStatusError("sendreport", resp)
	}
	return resp.Header, nil
}

// CertificateRotation posts a new certificate to the server (§3.12). The server
// must have solicited the rotation (header on a prior response) and must have
// client-certificate validation enabled.
func (c *Client) CertificateRotation(ctx context.Context, agentID string, cert CertInfo) (http.Header, error) {
	req := RotationRequest{RotationInformation: RotationInfo{CertificateInformation: cert}}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("dscpm: certificaterotation: marshal: %w", err)
	}
	u := c.rotationURL(nodesSegment(agentID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("dscpm: certificaterotation: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(ctx, httpReq)
	if err != nil {
		return nil, fmt.Errorf("dscpm: certificaterotation: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return resp.Header, newStatusError("certificaterotation", resp)
	}
	return resp.Header, nil
}

// GetReports retrieves a previous report by job id (§3.11). It returns the raw
// report JSON exactly as the server stored it.
func (c *Client) GetReports(ctx context.Context, agentID, jobID string) ([]byte, http.Header, error) {
	u := c.reportsURL(nodesSegment(agentID), jobID)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("dscpm: getreports: build request: %w", err)
	}
	resp, err := c.hc.Do(ctx, httpReq)
	if err != nil {
		return nil, nil, fmt.Errorf("dscpm: getreports: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.Header, newStatusError("getreports", resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, resp.ContentLength))
	if err != nil {
		return nil, resp.Header, fmt.Errorf("dscpm: getreports: read: %w", err)
	}
	return data, resp.Header, nil
}
