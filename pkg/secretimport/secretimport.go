// adr: 20261206204353

// Package secretimport reads secrets out of another secret manager through
// that provider's own CLI and the user's own login (ADR-20261206204353).
// It never stores or forwards a provider credential: the CLI runs on the
// user's machine and its JSON output is parsed in memory.
package secretimport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
)

// Provider names one supported secret manager.
type Provider string

const (
	Doppler    Provider = "doppler"
	OnePass    Provider = "1password"
	AWSSM      Provider = "aws-sm"
	HashiVault Provider = "vault"
)

// MaxOutputBytes caps what a provider CLI may print; a larger answer is
// refused rather than read into memory without bound.
const MaxOutputBytes = 8 << 20

// Pair is one imported key and its value.
type Pair struct {
	Key   string
	Value string
}

// Source is a parsed source argument.
type Source struct {
	Provider Provider
	// Ref is the provider-side address as the user wrote it, for receipts.
	Ref string
	// Doppler.
	Project, Config string
	// 1Password.
	Vault, Item string
	// AWS Secrets Manager.
	SecretID string
	// Vault.
	Path string
}

// ParseSource reads `doppler:[project[/config]]`, `op://vault/item`,
// `aws-sm:<id>` or `vault:<path>`.
func ParseSource(ref string) (Source, error) {
	ref = strings.TrimSpace(ref)
	if rest, ok := strings.CutPrefix(ref, "op://"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return Source{}, fmt.Errorf("1Password source %q: want op://<vault>/<item>", ref)
		}
		src := Source{Provider: OnePass, Ref: ref, Vault: parts[0], Item: parts[1]}
		return src, refuseFlagLike(src.Vault, src.Item)
	}
	scheme, rest, ok := strings.Cut(ref, ":")
	if !ok {
		return Source{}, fmt.Errorf("source %q: want doppler:<project>/<config>, op://<vault>/<item>, aws-sm:<secret-id> or vault:<path>", ref)
	}
	switch Provider(scheme) {
	case Doppler:
		src := Source{Provider: Doppler, Ref: ref}
		// A named project needs its config too: without --config Doppler
		// falls back to this directory's `doppler setup`, which may be a
		// different environment than the one meant.
		if rest != "" {
			project, config, _ := strings.Cut(rest, "/")
			if project == "" || config == "" || strings.Contains(config, "/") {
				return Source{}, fmt.Errorf("doppler source %q: want doppler:<project>/<config>, or doppler: for this directory's doppler setup", ref)
			}
			src.Project, src.Config = project, config
		}
		return src, refuseFlagLike(src.Project, src.Config)
	case AWSSM:
		if rest == "" {
			return Source{}, fmt.Errorf("AWS Secrets Manager source %q: want aws-sm:<secret-id or ARN>", ref)
		}
		return Source{Provider: AWSSM, Ref: ref, SecretID: rest}, refuseFlagLike(rest)
	case HashiVault:
		if strings.Trim(rest, "/") == "" {
			return Source{}, fmt.Errorf("vault source %q: want vault:<mount>/<path>", ref)
		}
		return Source{Provider: HashiVault, Ref: ref, Path: rest}, refuseFlagLike(rest)
	}
	return Source{}, fmt.Errorf("source %q: unknown provider %q (want doppler, op://, aws-sm or vault)", ref, scheme)
}

// refuseFlagLike keeps a source part from being read as a provider CLI flag.
func refuseFlagLike(parts ...string) error {
	for _, p := range parts {
		if strings.HasPrefix(p, "-") {
			return fmt.Errorf("source part %q starts with '-'", p)
		}
	}
	return nil
}

// Command is the provider CLI invocation that reads src.
func (src Source) Command() (name string, args []string) {
	switch src.Provider {
	case Doppler:
		args = []string{"secrets", "download", "--no-file", "--format", "json"}
		if src.Project != "" {
			args = append(args, "--project", src.Project)
		}
		if src.Config != "" {
			args = append(args, "--config", src.Config)
		}
		return "doppler", args
	case OnePass:
		return "op", []string{"item", "get", src.Item, "--vault", src.Vault, "--format", "json"}
	case AWSSM:
		return "aws", []string{"secretsmanager", "get-secret-value", "--secret-id", src.SecretID, "--output", "json"}
	case HashiVault:
		return "vault", []string{"kv", "get", "-format=json", src.Path}
	}
	return "", nil
}

// InstallHint says how to get the provider CLI.
func (p Provider) InstallHint() string {
	switch p {
	case Doppler:
		return "install the Doppler CLI (https://docs.doppler.com/docs/cli) and run `doppler login`"
	case OnePass:
		return "install the 1Password CLI (https://developer.1password.com/docs/cli/get-started) and sign in"
	case AWSSM:
		return "install the AWS CLI (https://aws.amazon.com/cli/) and configure a profile with secretsmanager:GetSecretValue"
	case HashiVault:
		return "install the Vault CLI (https://developer.hashicorp.com/vault/install) and set VAULT_ADDR and a token"
	}
	return ""
}

// Runner runs a provider CLI and returns its stdout.
type Runner interface {
	Run(ctx context.Context, name string, args []string) ([]byte, error)
}

// ErrCLIMissing reports that the provider CLI is not on PATH.
var ErrCLIMissing = errors.New("provider CLI not found")

// ExecRunner runs the real binary. Stdin and stderr are the user's terminal,
// so an interactive sign-in works; stdout is captured and never echoed.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, name string, args []string) ([]byte, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrCLIMissing, name)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr
	out := &capped{max: MaxOutputBytes}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%s did not finish in time; it may be waiting at a sign-in prompt: sign in with %s first, then retry", name, name)
		}
		return nil, fmt.Errorf("%s exited: %w", name, err)
	}
	if out.over {
		return nil, fmt.Errorf("%s printed more than %d bytes", name, MaxOutputBytes)
	}
	return out.buf.Bytes(), nil
}

type capped struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > c.max {
		c.over = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

var _ io.Writer = (*capped)(nil)

// Fetch runs the provider CLI for src and parses its output. awsKey names
// the key a plain-string AWS secret is stored under.
func Fetch(ctx context.Context, r Runner, src Source, awsKey string) ([]Pair, error) {
	name, args := src.Command()
	out, err := r.Run(ctx, name, args)
	if err != nil {
		return nil, err
	}
	pairs, err := Parse(src.Provider, out, awsKey)
	if err != nil {
		return nil, fmt.Errorf("could not read %s output: %w", src.Provider, err)
	}
	return pairs, nil
}

// Parse turns one provider's JSON output into pairs, sorted by key.
func Parse(p Provider, out []byte, awsKey string) ([]Pair, error) {
	var (
		m   map[string]string
		err error
	)
	switch p {
	case Doppler:
		m, err = parseDoppler(out)
	case OnePass:
		// A label may repeat across sections; BuildPlan refuses it only if
		// the key would be imported.
		return parseOnePassword(out)
	case AWSSM:
		m, err = parseAWS(out, awsKey)
	case HashiVault:
		m, err = parseVault(out)
	default:
		return nil, fmt.Errorf("unknown provider %q", p)
	}
	if err != nil {
		return nil, err
	}
	pairs := make([]Pair, 0, len(m))
	for k, v := range m {
		pairs = append(pairs, Pair{Key: k, Value: v})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].Key < pairs[j].Key })
	return pairs, nil
}

// dopplerMetaKeys are Doppler's own descriptors of the config, not secrets.
var dopplerMetaKeys = map[string]bool{"DOPPLER_PROJECT": true, "DOPPLER_CONFIG": true, "DOPPLER_ENVIRONMENT": true}

func parseDoppler(out []byte) (map[string]string, error) {
	var raw map[string]string
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("want a JSON object of strings: %w", err)
	}
	for k := range dopplerMetaKeys {
		delete(raw, k)
	}
	return raw, nil
}

func parseOnePassword(out []byte) ([]Pair, error) {
	var item struct {
		Fields []struct {
			Label   string  `json:"label"`
			Value   *string `json:"value"`
			Purpose string  `json:"purpose"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(out, &item); err != nil {
		return nil, fmt.Errorf("want an item with fields: %w", err)
	}
	pairs := make([]Pair, 0, len(item.Fields))
	for _, f := range item.Fields {
		if f.Purpose == "NOTES" || f.Label == "" || f.Value == nil || *f.Value == "" {
			continue
		}
		pairs = append(pairs, Pair{Key: f.Label, Value: *f.Value})
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].Key < pairs[j].Key })
	return pairs, nil
}

func parseAWS(out []byte, awsKey string) (map[string]string, error) {
	var resp struct {
		SecretString *string `json:"SecretString"`
		SecretBinary *string `json:"SecretBinary"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("want get-secret-value JSON: %w", err)
	}
	if resp.SecretString == nil {
		if resp.SecretBinary != nil {
			return nil, errors.New("binary secrets are not supported; store the value as a string")
		}
		return nil, errors.New("the secret has no SecretString")
	}
	// --key stores the whole string under one key, whatever it looks like.
	if awsKey != "" {
		return map[string]string{awsKey: *resp.SecretString}, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(*resp.SecretString)), &obj); err != nil || obj == nil {
		return nil, errors.New("this secret is not a JSON object of key/value pairs; import it as one key with --key NAME")
	}
	return scalarMap(obj)
}

func parseVault(out []byte) (map[string]string, error) {
	var resp struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("want `vault kv get -format=json` output: %w", err)
	}
	if resp.Data == nil {
		return nil, errors.New("the response has no data")
	}
	// KV v2 nests the secret under data.data next to data.metadata, whose
	// object carries version and created_time. A KV v1 secret may have its
	// own keys named data and metadata, so their presence alone is not enough.
	if inner, ok := resp.Data["data"]; ok {
		if isVaultV2Metadata(resp.Data["metadata"]) {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(inner, &obj); err != nil {
				return nil, fmt.Errorf("KV v2 data is not an object: %w", err)
			}
			return scalarMap(obj)
		}
	}
	return scalarMap(resp.Data)
}

// isVaultV2Metadata reports whether raw is a KV v2 metadata object.
func isVaultV2Metadata(raw json.RawMessage) bool {
	var meta map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &meta) != nil {
		return false
	}
	_, hasVersion := meta["version"]
	_, hasCreated := meta["created_time"]
	return hasVersion && hasCreated
}

// scalarMap stringifies string, number and boolean values and refuses
// nested ones, naming the key.
func scalarMap(obj map[string]json.RawMessage) (map[string]string, error) {
	m := make(map[string]string, len(obj))
	for k, raw := range obj {
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, fmt.Errorf("key %s: %w", k, err)
		}
		switch t := v.(type) {
		case string:
			m[k] = t
		case bool:
			m[k] = strconv.FormatBool(t)
		case float64:
			m[k] = string(raw)
		case nil:
			m[k] = ""
		default:
			return nil, fmt.Errorf("key %s holds a nested value; only strings, numbers and booleans can be imported", k)
		}
	}
	return m, nil
}
