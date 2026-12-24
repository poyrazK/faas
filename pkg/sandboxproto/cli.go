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
	// CLIIdentityToken mints an OIDC token for the session's identity
	// (ADR-20261223213000).
	CLIIdentityToken = "identity-token"
	// CLIMaxAudienceBytes bounds its audience, so a request fits one line.
	CLIMaxAudienceBytes = 512
)

// CLIRequest has no selectors for sessions, accounts, apps or deployments.
// The host derives the subject and allowed resource from the vsock channel.
type CLIRequest struct {
	Command string `json:"command"`
	Limit   int    `json:"limit,omitempty"`
	// Audience is who an identity token is for, on that command only.
	Audience string `json:"audience,omitempty"`
}

func (r CLIRequest) Validate() error {
	if r.Command == CLIIdentityToken {
		if r.Limit != 0 || !validCLIAudience(r.Audience) {
			return fmt.Errorf("give --audience: 1-%d printable ASCII characters without spaces, quotes or backslashes", CLIMaxAudienceBytes)
		}
		return nil
	}
	if r.Audience != "" {
		return fmt.Errorf("sandbox CLI command %q takes no audience", r.Command)
	}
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

func validCLIAudience(audience string) bool {
	if audience == "" || len(audience) > CLIMaxAudienceBytes {
		return false
	}
	for i := range len(audience) {
		if c := audience[i]; c <= ' ' || c > '~' || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

// WriteCLIRequest sends a request as one line. It leaves <, > and & as they
// are, so the longest valid audience fits the line ReadCLIRequest accepts.
func WriteCLIRequest(w io.Writer, req CLIRequest) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(req)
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
	// IdentityToken answers CLIIdentityToken.
	IdentityToken *CLIIdentity    `json:"identity_token,omitempty"`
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

// CLIIdentity is a minted OIDC token and its remaining life.
type CLIIdentity struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}
