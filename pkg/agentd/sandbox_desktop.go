package agentd

import (
	"regexp"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// The desktop's commands (ADR-20261124075005 §2): gregale-desktop in the
// desktop base starts Xvfb, Xfce, x11vnc and noVNC at the session's screen;
// its wait polls them. They are agentd's constants and travel as start and
// ready commands; vmmd runs them after the boot or restore, since the
// platform sandbox layer carries no manifest (amendment 2). The resolution
// is the only input, and it is digits.
const (
	sandboxDesktopStartCmd = "gregale-desktop start --resolution "
	sandboxDesktopReadyCmd = "gregale-desktop wait"
)

// desktopResolutionRE is the sandbox_sessions.desktop_resolution check.
var desktopResolutionRE = regexp.MustCompile(`^[1-9][0-9]{2,3}x[1-9][0-9]{2,3}$`)

// desktopCommands returns a desktop session's start and ready commands and
// ready timeout, or ok false for any other session. Only a session that
// boots the desktop base gets them. The start command's environment names
// the session's timezone and locale (ADR-20261204171327 §4), each checked
// against its pattern; a value that fails is left out.
func desktopCommands(claim agentstore.SandboxClaim) (start, ready string, timeout time.Duration, ok bool) {
	if sandboxBase(claim) != api.SandboxPresetDesktop || !desktopResolutionRE.MatchString(claim.DesktopResolution) {
		return "", "", 0, false
	}
	env := ""
	if l := sessionLocaleSettings(claim.Locale); l.Problem() == "" {
		env = l.DesktopEnv()
	}
	return env + sandboxDesktopStartCmd + claim.DesktopResolution, sandboxDesktopReadyCmd,
		time.Duration(api.SandboxDesktopReadyTimeoutSec) * time.Second, true
}

// sessionLocaleSettings is a session's stored settings as they travel.
func sessionLocaleSettings(l agentstore.SessionLocale) api.SandboxLocaleSettings {
	out := api.SandboxLocaleSettings{Locale: l.Locale, Timezone: l.Timezone}
	if l.Geo != nil {
		out.Geo = &api.SandboxGeolocation{Latitude: l.Geo.Latitude, Longitude: l.Geo.Longitude, Accuracy: l.Geo.AccuracyM}
	}
	return out
}

// sandboxLocaleToProto is a browser session's settings on its start, nil
// for any other session or none set (ADR-20261204171327 §3).
func sandboxLocaleToProto(claim agentstore.SandboxClaim) *scheddpb.SandboxLocale {
	if !claim.Browser || claim.Locale.IsZero() {
		return nil
	}
	out := &scheddpb.SandboxLocale{Locale: claim.Locale.Locale, Timezone: claim.Locale.Timezone}
	if g := claim.Locale.Geo; g != nil {
		out.HasGeo, out.Latitude, out.Longitude, out.AccuracyM = true, g.Latitude, g.Longitude, int32(g.AccuracyM) //nolint:gosec // G115: at most 100000.
	}
	return out
}
