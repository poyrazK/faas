// Package sandboxdoctor collects evidence for the CLI and MCP sandbox doctor.
package sandboxdoctor

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const ProviderAnthropic = "anthropic"

const recentDenialsMax = 10

type Report struct {
	Session Session `json:"session"`
	Egress  Egress  `json:"egress"`
	// Docker is set only for a session created with docker: true.
	Docker *Docker `json:"docker,omitempty"`
	Probe  *Probe  `json:"probe,omitempty"`
}

type Session struct {
	ID           string              `json:"id"`
	State        string              `json:"state"`
	Preset       string              `json:"preset,omitempty"`
	ExpiresAt    *time.Time          `json:"expires_at,omitempty"`
	Availability string              `json:"availability"`
	Outcome      *api.SandboxOutcome `json:"outcome,omitempty"`
	Next         string              `json:"next,omitempty"`
}

type Egress struct {
	Mode string `json:"mode"`
	api.SandboxEgressPolicy
	LogAvailable  bool                      `json:"log_available"`
	RecentDenials []api.SandboxEgressDomain `json:"recent_denials"`
	Note          string                    `json:"note,omitempty"`
}

type Probe struct {
	Provider   string `json:"provider"`
	Host       string `json:"host"`
	Status     string `json:"status"`
	HTTPStatus int    `json:"http_status,omitempty"`
	Summary    string `json:"summary"`
	Next       string `json:"next,omitempty"`
}

// Ready reports whether the session, its Docker Engine when it asked for
// one, and any requested probe are usable.
func (r Report) Ready() bool {
	return r.Session.Availability == "ready" && (r.Docker == nil || r.Docker.Status != "stopped") &&
		(r.Probe == nil || r.Probe.Status == "reachable")
}

// Inspect reads the control plane first. A session that asked for Docker
// runs one short command in an available guest to read the daemon's state
// and the end of its log. An explicit provider probe may open one HTTPS
// connection from an available guest.
func Inspect(ctx context.Context, client *api.Client, id, provider string) (Report, error) {
	if provider != "" && provider != ProviderAnthropic {
		return Report{}, api.ErrValidation("probe must be anthropic")
	}
	sb, err := client.GetSandbox(ctx, id)
	if err != nil {
		return Report{}, err
	}
	report := Report{Session: sessionStatus(sb), Egress: inspectEgress(ctx, client, sb)}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	if sb.Docker {
		docker := inspectDocker(ctx, client, sb, report.Session)
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		report.Docker = &docker
	}
	if provider == ProviderAnthropic {
		probe := inspectAnthropic(ctx, client, sb, report.Session, report.Egress)
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		report.Probe = &probe
	}
	return report, nil
}

func sessionStatus(sb api.Sandbox) Session {
	report := Session{ID: sb.ID, State: sb.State, Preset: sb.Preset, Outcome: sb.Outcome}
	if !sb.ExpiresAt.IsZero() {
		expires := sb.ExpiresAt.UTC()
		report.ExpiresAt = &expires
	}
	switch {
	case sb.State == "closed" || sb.State == "failed" || sb.State == "expired" ||
		(report.ExpiresAt != nil && !time.Now().Before(*report.ExpiresAt) && sb.State != "paused" && sb.State != "pausing"):
		report.Availability = "ended"
		report.Next = "Create a new sandbox."
	case sb.CloseRequestedAt != nil:
		report.Availability = "closing"
		report.Next = "Create a new sandbox."
	case sb.State == "ready" || sb.State == "frozen":
		report.Availability = "ready"
		if sb.Token == "" {
			report.Availability = "unavailable"
			report.Next = "The control plane did not issue a session token. Check the sandbox again."
		}
	case sb.State == "paused" || sb.State == "pausing":
		report.Availability = "paused"
		report.Next = "Resume the sandbox before probing the guest."
	case sb.State == "queued" || sb.State == "starting" || sb.State == "resuming":
		report.Availability = "starting"
		report.Next = "Wait for the sandbox to become ready and run doctor again."
	default:
		report.Availability = "unknown"
		report.Next = "Check the sandbox state again before probing the guest."
	}
	return report
}

func inspectEgress(ctx context.Context, client *api.Client, sb api.Sandbox) Egress {
	out := Egress{Mode: sb.Network.Mode, SandboxEgressPolicy: api.SandboxEgressPolicy{Allow: sb.Network.Allow, Deny: sb.Network.Deny},
		RecentDenials: []api.SandboxEgressDomain{}}
	egress, err := client.GetSandboxEgress(ctx, sb.ID)
	if err != nil || egress.SandboxID != sb.ID {
		out.Note = "Domain history is unavailable. Policy shown comes from the session record."
		return out
	}
	out.LogAvailable = true
	out.Mode, out.SandboxEgressPolicy = egress.Mode, egress.SandboxEgressPolicy
	// The control plane returns domains in ascending first-seen order.
	for i := len(egress.Domains) - 1; i >= 0 && len(out.RecentDenials) < recentDenialsMax; i-- {
		if row := egress.Domains[i]; row.Refused != "" {
			out.RecentDenials = append(out.RecentDenials, row)
		}
	}
	return out
}

func deniedByPolicy(e Egress, host string) string {
	switch e.Mode {
	case api.SandboxNetworkNone:
		return "Outbound network access is disabled for this sandbox."
	case api.SandboxNetworkRegistries:
		if !api.SandboxRegistryHost(host) {
			return fmt.Sprintf("Registries mode does not allow %s.", host)
		}
	case api.SandboxNetworkWeb:
		if !api.SandboxEgressAllows(e.Allow, e.Deny, host) {
			return fmt.Sprintf("The sandbox's effective egress policy does not allow %s.", host)
		}
	}
	return ""
}
