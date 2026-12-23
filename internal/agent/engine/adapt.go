package engine

import (
	"context"
	"fmt"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/dscpm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/psrun"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/report"
)

// pullAdapter adapts a *dscpm.Client to the Puller interface for the engine. It
// translates the engine's wire-neutral types to the dscpm request/response
// types and back.
type pullAdapter struct {
	c *dscpm.Client
}

// NewPuller wraps a dscpm.Client as a Puller for the engine.
func NewPuller(c *dscpm.Client) Puller {
	return &pullAdapter{c: c}
}

func (p *pullAdapter) GetDscAction(ctx context.Context, agentID string, statuses []ClientStatus) (*ActionResponse, error) {
	req := make([]dscpm.ClientStatus, 0, len(statuses))
	for _, s := range statuses {
		req = append(req, dscpm.ClientStatus{
			Checksum:          s.Checksum,
			ChecksumAlgorithm: s.ChecksumAlgorithm,
			ConfigurationName: s.ConfigurationName,
		})
	}
	resp, _, err := p.c.GetDscAction(ctx, agentID, req)
	if err != nil {
		return nil, err
	}
	out := &ActionResponse{NodeStatus: resp.NodeStatus}
	for _, d := range resp.Details {
		out.Details = append(out.Details, ActionDetail{ConfigurationName: d.ConfigurationName, Status: d.Status})
	}
	return out, nil
}

func (p *pullAdapter) ConfigurationContent(ctx context.Context, agentID, configName string) ([]byte, string, error) {
	data, hdr, err := p.c.ConfigurationContent(ctx, agentID, configName)
	if err != nil {
		return nil, "", err
	}
	checksum, err := dscpm.VerifyChecksum(data, hdr)
	if err != nil {
		return nil, "", err
	}
	return data, checksum, nil
}

func (p *pullAdapter) ModuleContent(ctx context.Context, moduleName, moduleVersion, checksum string) ([]byte, string, error) {
	data, hdr, err := p.c.ModuleContent(ctx, moduleName, moduleVersion, checksum)
	if err != nil {
		return nil, "", err
	}
	verified, err := dscpm.VerifyChecksum(data, hdr)
	if err != nil {
		return nil, "", err
	}
	return data, verified, nil
}

func (p *pullAdapter) SendReport(ctx context.Context, agentID string, rep report.WireReport) error {
	dsc := dscpm.Report{
		JobId:               rep.JobId,
		OperationType:       rep.OperationType,
		RefreshMode:         rep.RefreshMode,
		Status:              rep.Status,
		ReportFormatVersion: rep.ReportFormatVersion,
		StartTime:           rep.StartTime,
		EndTime:             rep.EndTime,
		RebootRequested:     rep.RebootRequested,
		Errors:              rep.Errors,
		StatusData:          rep.StatusData,
	}
	for _, kv := range rep.AdditionalData {
		dsc.AdditionalData = append(dsc.AdditionalData, dscpm.KeyValue{Key: kv.Key, Value: kv.Value})
	}
	_, err := p.c.SendReport(ctx, agentID, dsc)
	return err
}

// scriptAdapter adapts a *psrun.Runner to the Scripter interface.
type scriptAdapter struct {
	r *psrun.Runner
}

// NewScripter wraps a psrun.Runner as a Scripter for the engine.
func NewScripter(r *psrun.Runner) Scripter {
	return &scriptAdapter{r: r}
}

// Apply runs apply.ps1 against the per-run directory and maps the JSON result to
// an ApplyResult. A non-zero exit code is preserved as a failure signal (F3).
func (s *scriptAdapter) Apply(ctx context.Context, runDir string) (ApplyResult, error) {
	res, err := s.r.Run(ctx, psrun.Script{Name: "apply", Args: []string{"-RunDir", runDir}})
	if err != nil {
		return ApplyResult{}, err
	}
	out := ApplyResult{
		Status:          jsonString(res.Value, "Status"),
		RebootRequested: jsonBool(res.Value, "RebootRequested"),
		Errors:          jsonStrings(res.Value, "Errors"),
		StatusData:      jsonStrings(res.Value, "StatusData"),
	}
	// A non-zero exit code or a non-success status is a failure, never a success.
	if res.ExitCode != 0 {
		if out.Status == "" {
			out.Status = "Failure"
		}
		out.Errors = append(out.Errors, fmt.Sprintf("apply script exited with code %d", res.ExitCode))
	}
	return out, nil
}

// TestState runs test-state.ps1 and maps the result.
func (s *scriptAdapter) TestState(ctx context.Context) (TestResult, error) {
	res, err := s.r.Run(ctx, psrun.Script{Name: "test-state", Args: []string{"-Json"}})
	if err != nil {
		return TestResult{}, err
	}
	return TestResult{
		InDesiredState: jsonBool(res.Value, "InDesiredState"),
		Errors:         jsonStrings(res.Value, "Errors"),
	}, nil
}

// Report runs report.ps1 and maps the collected run status.
func (s *scriptAdapter) Report(ctx context.Context) (RunStatus, error) {
	res, err := s.r.Run(ctx, psrun.Script{Name: "report", Args: []string{"-Json"}})
	if err != nil {
		return RunStatus{}, err
	}
	return RunStatus{
		JobId:           jsonString(res.Value, "JobId"),
		Status:          jsonString(res.Value, "Status"),
		StartTime:       jsonString(res.Value, "StartTime"),
		EndTime:         jsonString(res.Value, "EndTime"),
		RebootRequested: jsonBool(res.Value, "RebootRequested"),
		Errors:          jsonStrings(res.Value, "Errors"),
		StatusData:      jsonStrings(res.Value, "StatusData"),
	}, nil
}

// jsonString reads a string field from a JSON map (empty when missing).
func jsonString(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
		if f, ok := v.(float64); ok {
			return fmt.Sprintf("%v", f)
		}
	}
	return ""
}

// jsonBool reads a bool field (false when missing or non-bool).
func jsonBool(m map[string]any, key string) bool {
	if v, ok := m[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return false
}

// jsonStrings reads a string slice field; a single string is wrapped.
func jsonStrings(m map[string]any, key string) []string {
	if v, ok := m[key]; ok {
		switch t := v.(type) {
		case []any:
			out := make([]string, 0, len(t))
			for _, e := range t {
				if s, ok := e.(string); ok {
					out = append(out, s)
				}
			}
			return out
		case string:
			if t != "" {
				return []string{t}
			}
		}
	}
	return nil
}
