package main

// Brokered credentials on `sandbox session create` (ADR-20261208174206 §8):
// --credential ENV=GROUP/KEY@HOST[,HOST] names a secret group value, and
// --credential-value ENV@HOST[,HOST] sends the value of the local
// environment variable ENV, so a value never sits in argv or shell history.
// The guest sees only each one's placeholder.

import (
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxCredentialFlags turns the two repeatable flags into credentials.
// getenv reads --credential-value's values.
func sandboxCredentialFlags(groups, inline []string, getenv func(string) (string, bool)) ([]api.SandboxCredential, error) {
	return sandboxAllCredentialFlags(groups, inline, nil, nil, getenv)
}

// sandboxAllCredentialFlags is sandboxCredentialFlags with a desktop's
// typed credentials too (ADR-20261124075005 amendment 27):
// --type-credential NAME=GROUP/KEY@SITE[,SITE][:totp] and
// --type-credential-value NAME=ENV@SITE[,SITE][:totp], whose value is the
// local variable ENV's. :totp marks a TOTP seed, whose current code is typed.
func sandboxAllCredentialFlags(groups, inline, typed, typedInline []string, getenv func(string) (string, bool)) ([]api.SandboxCredential, error) {
	out, err := sandboxTypedCredentialFlags(typed, typedInline, getenv)
	if err != nil {
		return nil, err
	}
	for _, raw := range groups {
		spec, hosts, ok := strings.Cut(raw, "@")
		env, ref, ok2 := strings.Cut(spec, "=")
		group, key, ok3 := strings.Cut(ref, "/")
		if !ok || !ok2 || !ok3 || env == "" || group == "" || key == "" || hosts == "" {
			return nil, fmt.Errorf("--credential %q: want ENV=GROUP/KEY@HOST[,HOST]", raw)
		}
		out = append(out, api.SandboxCredential{Env: env, Hosts: splitHosts(hosts), Secret: &api.SandboxCredentialSecret{Group: group, Key: key}})
	}
	for _, raw := range inline {
		env, hosts, ok := strings.Cut(raw, "@")
		if !ok || env == "" || hosts == "" || strings.Contains(env, "=") {
			return nil, fmt.Errorf("--credential-value %q: want ENV@HOST[,HOST]; the value is read from the local variable ENV", raw)
		}
		value, set := getenv(env)
		if !set || value == "" {
			return nil, fmt.Errorf("--credential-value %s: the local variable %s is not set", env, env)
		}
		out = append(out, api.SandboxCredential{Env: env, Hosts: splitHosts(hosts), Value: value})
	}
	if prob := api.ValidateSandboxCredentials(out); prob != nil {
		return nil, fmt.Errorf("%s", prob.Detail)
	}
	return out, nil
}

// sandboxTypedCredentialFlags parses --type-credential and
// --type-credential-value.
func sandboxTypedCredentialFlags(typed, typedInline []string, getenv func(string) (string, bool)) ([]api.SandboxCredential, error) {
	var out []api.SandboxCredential
	parse := func(flag, want, raw string) (name, ref, sites string, totp bool, err error) {
		spec, sites, ok := strings.Cut(raw, "@")
		if trimmed, found := strings.CutSuffix(sites, ":totp"); found {
			sites, totp = trimmed, true
		}
		name, ref, ok2 := strings.Cut(spec, "=")
		if !ok || !ok2 || name == "" || ref == "" || sites == "" {
			return "", "", "", false, fmt.Errorf("--%s %q: want %s", flag, raw, want)
		}
		return name, ref, sites, totp, nil
	}
	for _, raw := range typed {
		name, ref, sites, totp, err := parse("type-credential", "NAME=GROUP/KEY@SITE[,SITE][:totp]", raw)
		if err != nil {
			return nil, err
		}
		group, key, ok := strings.Cut(ref, "/")
		if !ok || group == "" || key == "" {
			return nil, fmt.Errorf("--type-credential %q: want NAME=GROUP/KEY@SITE[,SITE][:totp]", raw)
		}
		out = append(out, api.SandboxCredential{Use: api.SandboxCredentialUseType, Name: name, TOTP: totp, Hosts: splitHosts(sites),
			Secret: &api.SandboxCredentialSecret{Group: group, Key: key}})
	}
	for _, raw := range typedInline {
		name, env, sites, totp, err := parse("type-credential-value", "NAME=ENV@SITE[,SITE][:totp]; the value is read from the local variable ENV", raw)
		if err != nil {
			return nil, err
		}
		value, set := getenv(env)
		if !set || value == "" {
			return nil, fmt.Errorf("--type-credential-value %s: the local variable %s is not set", name, env)
		}
		out = append(out, api.SandboxCredential{Use: api.SandboxCredentialUseType, Name: name, TOTP: totp, Hosts: splitHosts(sites), Value: value})
	}
	return out, nil
}

func splitHosts(s string) []string {
	var out []string
	for _, h := range strings.Split(s, ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			out = append(out, h)
		}
	}
	return out
}

// printSandboxCredentials shows a session's brokered credentials, never a
// value.
func printSandboxCredentials(creds []api.SandboxCredentialView) {
	for _, c := range creds {
		if c.Use == api.SandboxCredentialUseType {
			totp := ""
			if c.TOTP {
				totp = ", TOTP code"
			}
			_, _ = fmt.Fprintf(osStdout, "  typed credential %s → %s (%s%s)\n", c.Name, strings.Join(c.Hosts, ","), c.Source, totp)
			continue
		}
		if line := describeSpecialCredential(c); line != "" {
			_, _ = fmt.Fprintln(osStdout, line)
			continue
		}
		_, _ = fmt.Fprintf(osStdout, "  credential %s → %s (%s)  placeholder %s\n", c.Env, strings.Join(c.Hosts, ","), c.Source, c.Placeholder)
	}
}

var lookupEnv = os.LookupEnv
