package engine

import (
	"context"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/dscpm"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/psrun"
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

func (p *pullAdapter) SendReport(ctx context.Context, agentID string, report Report) error {
	rep := dscpm.Report{
		JobId:               report.JobId,
		OperationType:       report.OperationType,
		RefreshMode:         report.RefreshMode,
		Status:              report.Status,
		ReportFormatVersion: report.ReportFormatVersion,
		StartTime:           report.StartTime,
		EndTime:             report.EndTime,
		RebootRequested:     report.RebootRequested,
		Errors:              report.Errors,
		StatusData:          report.StatusData,
	}
	for _, kv := range report.AdditionalData {
		rep.AdditionalData = append(rep.AdditionalData, dscpm.KeyValue{Key: kv.Key, Value: kv.Value})
	}
	_, err := p.c.SendReport(ctx, agentID, rep)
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

func (s *scriptAdapter) Apply(ctx context.Context, mofPath string) (scriptResult, error) {
	res, err := s.r.Run(ctx, psrun.Script{Name: "apply", Args: []string{"-MofPath", mofPath}})
	if err != nil {
		return scriptResult{}, err
	}
	return scriptResult{Value: res.Value}, nil
}

func (s *scriptAdapter) GetLcmStatus(ctx context.Context) (scriptResult, error) {
	res, err := s.r.Run(ctx, psrun.Script{Name: "lcm", Args: []string{"get"}})
	if err != nil {
		return scriptResult{}, err
	}
	return scriptResult{Value: res.Value}, nil
}
