package main

// `gregale sandbox session update <id>` moves a running session's end or its
// idle timeout; `session create` takes a name, and credentials beyond the
// simple flags from a file (ADR-20261224200000).

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxSessionUpdateUsage = "usage: gregale sandbox session update <id> [--lifetime DURATION] [--idle-timeout DURATION] [--paused-retention DURATION|plan]"

func cmdSandboxSessionUpdate(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox session update", flag.ContinueOnError)
	lifetime := fs.Duration("lifetime", 0, "end the session this long after its start, within the plan's longest")
	idle := fs.Duration("idle-timeout", 0, "end or pause the session after this long without a call")
	retention := fs.String("paused-retention", "", "keep a persistent session this long while paused, such as 180d (1h to 36500d), or plan for the plan's")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *lifetime < 0 || *idle < 0 || (*lifetime == 0 && *idle == 0 && *retention == "") {
		PrintUsage(os.Stderr, sandboxSessionUpdateUsage, "sandbox-sessions")
		return 1
	}
	var req api.UpdateSandboxRequest
	seconds := func(d time.Duration) *int {
		if d == 0 {
			return nil
		}
		n := int((d + time.Second - 1) / time.Second)
		return &n
	}
	req.LifetimeS, req.IdleTimeoutS = seconds(*lifetime), seconds(*idle)
	if *retention != "" {
		keep, err := sandboxPausedRetentionFlag(*retention)
		if err != nil {
			printCommandValidation(os.Stderr, "%v\n", err)
			return 1
		}
		req.PausedRetentionS = &keep
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	s, err := client.UpdateSandbox(context.Background(), positional[0], req)
	if err != nil {
		return printErr("Could not update the sandbox session", err)
	}
	s.Token, s.TokenExpiresAt = "", nil
	if jsonOutput {
		return jsonOut(writeJSON(s))
	}
	if s.Kind == api.SandboxKindPersistent {
		keep := "the plan's days"
		if s.PausedRetentionS > 0 {
			keep = sandboxRetentionText(s.PausedRetentionS)
		}
		line := fmt.Sprintf("%s  kept %s while paused", s.ID, keep)
		if s.PausedAt != nil {
			line += "  deleted " + s.ExpiresAt.UTC().Format(time.RFC3339) + " unless it resumes"
		}
		_, _ = fmt.Fprintln(osStdout, line)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%s  ends %s  idle timeout %s\n", s.ID, s.ExpiresAt.UTC().Format(time.RFC3339), time.Duration(s.IdleTimeoutS)*time.Second)
	return 0
}

// sandboxPausedRetentionFlag reads --paused-retention in seconds: a duration
// (90d, 12h), or plan (0) for the plan's (ADR-20261227171500).
func sandboxPausedRetentionFlag(raw string) (int64, error) {
	if raw == "plan" {
		return 0, nil
	}
	d, err := parseSecretAge(raw)
	if err != nil {
		return 0, fmt.Errorf("--paused-retention: must be a duration such as 90d or 12h, or plan")
	}
	seconds := int64(d / time.Second)
	if seconds < api.SandboxPausedRetentionMinSec || seconds > api.SandboxPausedRetentionMaxSec {
		return 0, fmt.Errorf("--paused-retention: must be from 1h to 36500d (100 years)")
	}
	return seconds, nil
}

// sandboxRetentionText is a paused retention in whole days, or as a duration.
func sandboxRetentionText(seconds int64) string {
	const day = 24 * 60 * 60
	if seconds%day == 0 {
		return fmt.Sprintf("%dd", seconds/day)
	}
	return (time.Duration(seconds) * time.Second).String()
}

// sandboxExtraCredentials reads --npm-credential GROUP/KEY[@HOST],
// --model INTEGRATION=GROUP/KEY and --credentials-file FILE, a JSON array of
// credentials as the API takes them; - reads it from stdin.
func sandboxExtraCredentials(npm, models []string, file string, stdin io.Reader) ([]api.SandboxCredential, error) {
	var out []api.SandboxCredential
	secret := func(ref string) (*api.SandboxCredentialSecret, bool) {
		group, key, ok := strings.Cut(ref, "/")
		return &api.SandboxCredentialSecret{Group: group, Key: key}, ok && group != "" && key != ""
	}
	for _, raw := range npm {
		ref, host, hasHost := strings.Cut(raw, "@")
		s, ok := secret(ref)
		if !ok || hasHost && host == "" {
			return nil, fmt.Errorf("--npm-credential %q: want GROUP/KEY[@REGISTRY_HOST]", raw)
		}
		out = append(out, api.SandboxCredential{Use: api.SandboxCredentialUseNPM, Secret: s, Hosts: splitHosts(host)})
	}
	for _, raw := range models {
		id, ref, _ := strings.Cut(raw, "=")
		s, ok := secret(ref)
		if !ok || id == "" {
			return nil, fmt.Errorf("--model %q: want INTEGRATION_ID=GROUP/KEY, where the secret is an AI gateway access token", raw)
		}
		out = append(out, api.SandboxCredential{Use: api.SandboxCredentialUseModel, Integration: id, Secret: s})
	}
	if file != "" {
		creds, err := readSandboxCredentialsFile(file, stdin)
		if err != nil {
			return nil, err
		}
		out = append(out, creds...)
	}
	return out, nil
}

func readSandboxCredentialsFile(file string, stdin io.Reader) ([]api.SandboxCredential, error) {
	in := stdin
	if file != "-" {
		f, err := openCustomerFile(file)
		if err != nil {
			return nil, fmt.Errorf("--credentials-file: %w", err)
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	limit := api.SandboxCreateRequestMaxBytes // what a create request takes
	raw, err := io.ReadAll(io.LimitReader(in, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("--credentials-file: %w", err)
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("--credentials-file takes at most %d bytes", limit)
	}
	var creds []api.SandboxCredential
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&creds); err != nil {
		return nil, fmt.Errorf("--credentials-file must be a JSON array of credentials: %w", err)
	}
	return creds, nil
}

// allSandboxCredentials joins the simple flags' credentials and the extra
// ones and checks them together.
func allSandboxCredentials(simple, extra []api.SandboxCredential) ([]api.SandboxCredential, error) {
	if len(extra) == 0 {
		return simple, nil
	}
	out := append(simple, extra...)
	if prob := api.ValidateSandboxCredentials(out); prob != nil {
		return nil, fmt.Errorf("%s", prob.Detail)
	}
	return out, nil
}

// sandboxNamesProblem refuses a --name that cannot name count sessions.
func sandboxNamesProblem(name string, count int) string {
	if prob := api.ValidateSandboxNames(name, count); prob != nil {
		return "--" + prob.Detail
	}
	return ""
}

// printStartedSandboxes prints one line per session a fork or a checkpoint
// start made.
func printStartedSandboxes(sessions []api.Sandbox) {
	for _, s := range sessions {
		line := s.ID + "  " + s.State + "  " + s.Kind
		if s.Name != "" {
			line += "  " + s.Name
		}
		_, _ = fmt.Fprintln(osStdout, line)
	}
}

// sandboxNameProblem refuses --name and --get-or-create combinations the API
// would.
func sandboxNameProblem(name string, getOrCreate bool, count int) string {
	switch {
	case name == "" && getOrCreate:
		return "--get-or-create needs --name"
	case name == "":
		return ""
	case getOrCreate && count != 1:
		return "--get-or-create finds one session; it cannot go with --count"
	}
	return sandboxNamesProblem(name, count)
}

// describeSpecialCredential is one line for a credential the guest sees no
// placeholder of, or a model's.
func describeSpecialCredential(c api.SandboxCredentialView) string {
	hosts := strings.Join(c.Hosts, ",")
	switch c.Use {
	case api.SandboxCredentialUseNPM:
		return fmt.Sprintf("  npm credential → %s (%s)  sent with package reads", hosts, c.Source)
	case api.SandboxCredentialUseForward:
		return fmt.Sprintf("  forward %s → %s (%s)", hosts, c.URL, c.Source)
	case api.SandboxCredentialUseRules:
		return fmt.Sprintf("  request rules → %s  %d allowed kinds of request", hosts, len(c.Allow))
	case api.SandboxCredentialUseModel:
		return fmt.Sprintf("  model credential %s → AI integration %s (%s)", c.Env, c.Integration, c.Source)
	}
	return ""
}
