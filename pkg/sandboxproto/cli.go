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
	// CLIInfo describes the session to itself (ADR-20270101160500 §2).
	CLIInfo = "info"
	// CLIIdentityToken mints an OIDC token for the session's identity
	// (ADR-20261223213000).
	CLIIdentityToken = "identity-token"
	// CLIMaxAudienceBytes bounds its audience, so a request fits one line.
	CLIMaxAudienceBytes = 512
	// CLISignRequest signs a request to one https authority as Gregale's
	// browser, for a session created with signed_requests
	// (ADR-20261226130000).
	CLISignRequest = "sign-request"
	// CLIMaxAuthorityBytes bounds that authority: a DNS name and a port.
	CLIMaxAuthorityBytes = 260
)

// CLIRequest has no selectors for sessions, accounts, apps or deployments.
// The host derives the subject and allowed resource from the vsock channel.
type CLIRequest struct {
	Command string `json:"command"`
	Limit   int    `json:"limit,omitempty"`
	// Audience is who an identity token is for, on that command only.
	Audience string `json:"audience,omitempty"`
	// Authority is the host a signed request goes to, on that command only.
	Authority string `json:"authority,omitempty"`
}

func (r CLIRequest) Validate() error {
	if r.Command == CLISignRequest {
		if r.Limit != 0 || r.Audience != "" || r.Authority == "" || len(r.Authority) > CLIMaxAuthorityBytes {
			return fmt.Errorf("give --authority: the https host, up to %d bytes", CLIMaxAuthorityBytes)
		}
		return nil
	}
	if r.Authority != "" {
		return fmt.Errorf("sandbox CLI command %q takes no authority", r.Command)
	}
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
	case CLIWhoami, CLIStatus, CLIInfo:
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
	IdentityToken *CLIIdentity `json:"identity_token,omitempty"`
	// SignedRequest answers CLISignRequest.
	SignedRequest *CLISignature `json:"signed_request,omitempty"`
	Error         string        `json:"error,omitempty"`
	// Session answers CLIInfo.
	Session       *CLISession     `json:"session,omitempty"`
	SandboxID     string          `json:"sandbox_id,omitempty"`
	App           *CLIApp         `json:"app,omitempty"`
	Recent        []CLIDeployment `json:"deployments,omitempty"`
	Logs          []CLILog        `json:"logs,omitempty"`
	LogDeployment *CLIDeployment  `json:"log_deployment,omitempty"`
}

// CLISession is what the platform knows about the session. The guest adds
// what only it can see.
type CLISession struct {
	Kind         string    `json:"kind"`
	Preset       string    `json:"preset"`
	RAMMB        int       `json:"ram_mb"`
	VCPU         int       `json:"vcpu,omitempty"`
	VolumeGB     int       `json:"volume_gb,omitempty"`
	Docker       bool      `json:"docker,omitempty"`
	Network      string    `json:"network"`
	EgressAllow  []string  `json:"egress_allow,omitempty"`
	EgressDeny   []string  `json:"egress_deny,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	IdleTimeoutS int       `json:"idle_timeout_s"`
	PrivatePorts []int32   `json:"private_ports,omitempty"`
	PublicPorts  []int32   `json:"public_ports,omitempty"`
	MCPServers   []string  `json:"mcp_servers,omitempty"`
	SelfService  []string  `json:"self_service,omitempty"`
	RefusedHosts []string  `json:"refused_hosts,omitempty"`
	Briefing     bool      `json:"briefing,omitempty"`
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

// CLISignature is the headers that sign a request (RFC 9421, tag
// web-bot-auth) and the seconds they are good for.
type CLISignature struct {
	Agent     string `json:"signature_agent"`
	Input     string `json:"signature_input"`
	Signature string `json:"signature"`
	ExpiresIn int64  `json:"expires_in"`
}
