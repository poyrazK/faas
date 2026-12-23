package sandboxes

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Collect once after the last command and before archiving or teardown. Output
// diagnostics never include file contents and cannot mask the command result.
func (h *Handler) collectJobOutputs(ctx context.Context, job *agentstore.SandboxJob, token string) {
	req, p := job.Request, &job.Progress
	if req.OutputFile == "" || len(req.Secrets) != 0 || len(req.SecretBindings) != 0 {
		return
	}
	narrow, cancel := context.WithTimeout(ctx, api.SandboxJobOutputReadSec*time.Second)
	defer cancel()
	data, truncated, err := h.JobClient.ReadSandboxFile(narrow, job.SandboxID, token, path.Join(sandboxJobWorkdir(job), req.OutputFile), api.SandboxJobOutputFileMaxBytes)
	switch {
	case err != nil:
		p.OutputError = "unavailable"
	case truncated:
		p.OutputError = "too_large"
	default:
		p.Outputs = decodeJobOutputs(data)
		if p.Outputs == nil {
			p.OutputError = "invalid"
		}
	}
}

// Read object members individually to reject duplicates. Accept only bounded
// JSON scalars that can round trip through Postgres JSONB, including numbers
// without losing large integer precision to a float conversion.
func decodeJobOutputs(data []byte) api.SandboxJobOutputs {
	if !utf8.Valid(data) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if first, err := dec.Token(); err != nil || first != json.Delim('{') {
		return nil
	}
	out := make(api.SandboxJobOutputs)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || len(out) >= api.SandboxJobOutputFieldsMax || !api.ValidSandboxJobFieldName(name) || out[name] != nil {
			return nil
		}
		value, err := dec.Token()
		if err != nil {
			return nil
		}
		switch v := value.(type) {
		case string:
			if strings.ContainsRune(v, 0) {
				return nil
			}
		case bool:
		case json.Number:
			// Keep the fractional digits plus any negative exponent well
			// within the scale supported by PostgreSQL numeric.
			if len(v.String()) > api.SandboxJobOutputNumberMaxBytes {
				return nil
			}
			if _, err := v.Float64(); err != nil {
				return nil
			}
			// Bound decimal expansion when JSONB normalizes exponent notation.
			if i := strings.IndexAny(v.String(), "eE"); i >= 0 && len(strings.TrimLeft(v.String()[i+1:], "+-")) > 3 {
				return nil
			}
		default:
			return nil
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil
		}
		out[name] = encoded
	}
	if last, err := dec.Token(); err != nil || last != json.Delim('}') || len(out) == 0 {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return out
}

type jobUsageStore interface {
	SandboxSessionUsage(context.Context, string, string) (agentstore.SandboxUsage, bool, error)
}

var _ jobUsageStore = (*agentstore.Store)(nil)

// Reuse agentd's existing cumulative samples. A missing meter or an
// unavailable reading must never hold up sandbox teardown.
func (h *Handler) recordJobMemory(ctx context.Context, job *agentstore.SandboxJob) {
	store, ok := h.Store.(jobUsageStore)
	if !ok {
		return
	}
	narrow, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	u, found, err := store.SandboxSessionUsage(narrow, job.AccountID, job.SandboxID)
	if err != nil || !found {
		return
	}
	job.Progress.Memory = &api.SandboxJobMemoryUsage{
		PeakPrivateMB: u.PeakPrivateMB, PrivateMBMillis: u.PrivateMBMillis,
		MeasuredMS: u.MeasuredMillis, PausedMS: u.PausedMillis, FrozenMS: u.FrozenMillis,
		Samples: u.Samples, ExpectedSamples: u.ExpectedSamples, ColdBoot: u.ColdBoot, Final: u.Final,
	}
}
