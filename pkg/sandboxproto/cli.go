package sandboxproto

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	// CLIHostPort is the guest-initiated port for read-only Gregale commands.
	CLIHostPort      uint32 = 1043
	CLITimeout              = 5 * time.Second
	CLIMaxRows              = 100
	CLIMaxLogBytes          = 4096
	CLIMaxReplyBytes        = 3 << 20
)

const (
	CLIWhoami      = "whoami"
	CLIStatus      = "status"
	CLIDeployments = "deployments"
	CLILogs        = "logs"
)

// CLIRequest has no selectors for sessions, accounts, apps or deployments.
// The host derives the subject and allowed resource from the vsock channel.
type CLIRequest struct {
	Command string `json:"command"`
	Limit   int    `json:"limit,omitempty"`
}

func (r CLIRequest) Validate() error {
	switch r.Command {
	case CLIWhoami, CLIStatus:
		if r.Limit == 0 {
			return nil
		}
	case CLIDeployments, CLILogs:
		if r.Limit >= 1 && r.Limit <= CLIMaxRows {
			return nil
		}
	default:
		return fmt.Errorf("unknown sandbox CLI command %q", r.Command)
	}
	return fmt.Errorf("invalid limit for sandbox CLI command %q", r.Command)
}

func ReadCLIRequest(r io.Reader) (CLIRequest, error) {
	var req CLIRequest
	line, err := bufio.NewReaderSize(r, 1024).ReadSlice('\n')
	if err != nil {
		return req, err
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return req, errors.New("unexpected data after sandbox CLI request")
	}
	return req, req.Validate()
}

type CLIReply struct {
	Error         string          `json:"error,omitempty"`
	SandboxID     string          `json:"sandbox_id,omitempty"`
	App           *CLIApp         `json:"app,omitempty"`
	Recent        []CLIDeployment `json:"deployments,omitempty"`
	Logs          []CLILog        `json:"logs,omitempty"`
	LogDeployment *CLIDeployment  `json:"log_deployment,omitempty"`
}

type CLIApp struct {
	Slug           string         `json:"slug"`
	Status         string         `json:"status"`
	Environment    string         `json:"environment,omitempty"`
	LiveDeployment *CLIDeployment `json:"live_deployment,omitempty"`
}

type CLIDeployment struct {
	ID          string    `json:"id"`
	Status      string    `json:"status"`
	Environment string    `json:"environment,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type CLILog struct {
	Stream    string    `json:"stream"`
	Line      string    `json:"line"`
	WrittenAt time.Time `json:"written_at"`
}
