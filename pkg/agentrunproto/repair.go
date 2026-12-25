package agentrunproto

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// RepairPlaceholder is where a repair command takes its prompt.
const RepairPlaceholder = "{prompt}"

// Repair lets the guest check result.json against Schema and, when it does
// not match, run Command once with a prompt that says why
// (ADR-20261224190100).
type Repair struct {
	Schema  json.RawMessage `json:"schema"`
	Command []string        `json:"command"`
	// TimeoutSec is the run's own timeout. The request's can be longer: it
	// leaves room for approval waits that may never come, and the host stops
	// the run without them. 0 means the request's.
	TimeoutSec int `json:"timeout_sec,omitempty"`
}

func (r Repair) validate() error {
	total := 0
	for _, arg := range r.Command {
		total += len(arg)
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("%w: a repair command argument is invalid", ErrInvalidRequest)
		}
	}
	switch {
	case len(r.Schema) > api.AgentResultSchemaMaxBytes || !IsJSONObject(r.Schema):
		return fmt.Errorf("%w: the result schema must be a JSON object of at most %d bytes", ErrInvalidRequest, api.AgentResultSchemaMaxBytes)
	case r.TimeoutSec < 0 || r.TimeoutSec > MaxTimeoutSec:
		return fmt.Errorf("%w: the repair timeout must be 0 to %d seconds", ErrInvalidRequest, MaxTimeoutSec)
	case len(r.Command) == 0 || len(r.Command) > api.AgentHarnessArgsMax || total > MaxEnvValueBytes || strings.TrimSpace(r.Command[0]) == "" ||
		!slices.Contains(r.Command, RepairPlaceholder):
		return fmt.Errorf("%w: the repair command must have 1 to %d arguments, one of them %s", ErrInvalidRequest, api.AgentHarnessArgsMax, RepairPlaceholder)
	}
	return nil
}

// Argv is the repair command with prompt in place.
func (r Repair) Argv(prompt string) []string {
	argv := slices.Clone(r.Command)
	for i, arg := range argv {
		if arg == RepairPlaceholder {
			argv[i] = prompt
		}
	}
	return argv
}
