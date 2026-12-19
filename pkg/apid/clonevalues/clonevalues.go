// adr: 590
//
// Package clonevalues decides how a full clone's stage values differ from the
// source's (ADR-590 amendment 2026-12-18): a Gregale Auth app gets fresh
// signing keys and starts without its email and SMS providers, and the URLs
// that tie Auth and the Data API to production apps of the same project are
// rewritten to those apps' stage hosts.
package clonevalues

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/authsettings"
)

// URLKeys name the values whose host is rewritten when it is a production
// host of an app in the project.
var URLKeys = []string{"AUTH_EXTERNAL_URL", "AUTH_SITE_URL", "DATA_API_JWKS_URL", "DATA_API_ISSUER", "DATA_API_AUTH_URL"}

// heldAuthKeys are the delivery settings a stage's Auth starts without, so it
// writes to no real user until its owner configures the stage's provider,
// and the events key, an account API key the stage would otherwise publish
// Auth events with as production (`gregale auth create --workflows --scope`
// mints the stage its own).
var heldAuthKeys = append([]string{"GOTRUE_SMS_PROVIDER", "GOTRUE_EXTERNAL_PHONE_ENABLED", AuthEventsKey}, authsettings.EmailSecrets...)

const (
	// AuthJWTSecret is Auth's HS256 secret (GOTRUE_JWT_SECRET): a token it
	// signs is valid wherever the secret is, so a stage gets its own.
	AuthJWTSecret = "AUTH_JWT_SECRET"
	// AuthEventsKey is the events:publish API key Auth workflows use.
	AuthEventsKey = "AUTH_EVENTS_KEY"
)

const heldSMSPrefix = "GOTRUE_SMS_"

// keptSMSKeys start with heldSMSPrefix but send nothing: test users' fixed
// codes keep phone sign-in working on the stage for test accounts.
var keptSMSKeys = []string{"GOTRUE_SMS_TEST_OTP", "GOTRUE_SMS_TEST_OTP_VALID_UNTIL"}

// App is what Plan reads of one app's captured values: variables in plain
// text and the names of its sealed secrets.
type App struct {
	Variables map[string]string
	Secrets   []string
}

// Change is how the stage's copy of one app differs. Variables and Secrets
// hold new plain-text values (Secrets may name new keys); DropVariables and
// DropSecrets list values the stage does not get.
type Change struct {
	Variables     map[string]string
	Secrets       map[string]string
	DropVariables []string
	DropSecrets   []string
}

// Empty reports a change that leaves the app as captured.
func (c Change) Empty() bool {
	return len(c.Variables) == 0 && len(c.Secrets) == 0 && len(c.DropVariables) == 0 && len(c.DropSecrets) == 0
}

// Options carries what Plan cannot derive from the values.
type Options struct {
	// StageHost maps a lower-case production host of an app in the project
	// to that app's stage host.
	StageHost map[string]string
	// SecretHash returns a captured secret's value fingerprint, and
	// Fingerprint computes one for a candidate value. apid never opens a
	// customer secret (ADR-20261110210000): a URL secret is rewritten only
	// when its fingerprint matches a production URL Plan can name.
	SecretHash  func(key string) string
	Fingerprint func(value string) string
	// NewSigningKey returns a new Auth key ID and private JWK.
	NewSigningKey func() (string, string, error)
	// NewJWTSecret returns a new AUTH_JWT_SECRET value.
	NewJWTSecret func() (string, error)
	Now          time.Time
}

// AuthApp reports an app configured as Gregale Auth: it holds a signing key
// or the HS256 secret every Auth app has, including one made before signing
// keys existed.
func AuthApp(secrets []string) bool {
	for _, name := range secrets {
		if name == AuthJWTSecret || authsettings.SigningKeyName.MatchString(name) {
			return true
		}
	}
	return false
}

// Plan returns the change for one app.
func Plan(app App, opts Options) (Change, error) {
	change := Change{Variables: map[string]string{}, Secrets: map[string]string{}}
	secrets := map[string]bool{}
	for _, name := range app.Secrets {
		secrets[name] = true
	}
	if AuthApp(app.Secrets) {
		if err := planAuth(app.Secrets, opts, &change); err != nil {
			return Change{}, err
		}
		// A delivery setting can be a plain variable too: held the same way,
		// so the stage never keeps half a provider (a phone flag without its
		// provider stops Auth from starting).
		for key := range app.Variables {
			if held(key) {
				change.DropVariables = append(change.DropVariables, key)
			}
		}
		sort.Strings(change.DropVariables)
	}
	for _, key := range URLKeys {
		if value, ok := app.Variables[key]; ok {
			if next, changed := rewriteURL(value, opts.StageHost); changed {
				change.Variables[key] = next
			}
		}
		if !secrets[key] || dropped(change.DropSecrets, key) {
			continue
		}
		if next, ok := matchURLSecret(opts, key); ok {
			change.Secrets[key] = next
		}
	}
	sort.Strings(change.DropSecrets)
	return change, nil
}

// planAuth gives the stage its own AUTH_JWT_SECRET, replaces the signing
// keys (if the source has any) with one fresh key that signs, and holds the
// email and SMS providers and the events key.
func planAuth(secrets []string, opts Options, change *Change) error {
	signing := false
	for _, name := range secrets {
		switch {
		case authsettings.SigningKeyName.MatchString(name), authsettings.SignerName.MatchString(name):
			signing = true
			change.DropSecrets = append(change.DropSecrets, name)
		case held(name):
			change.DropSecrets = append(change.DropSecrets, name)
		case name == AuthJWTSecret:
			if opts.NewJWTSecret == nil {
				return fmt.Errorf("fresh Auth JWT secret: no secret source")
			}
			secret, err := opts.NewJWTSecret()
			if err != nil {
				return err
			}
			if len(secret) < 32 {
				return fmt.Errorf("fresh Auth JWT secret: too short")
			}
			change.Secrets[AuthJWTSecret] = secret
		}
	}
	if !signing {
		return nil
	}
	if opts.NewSigningKey == nil || opts.Now.IsZero() {
		return fmt.Errorf("fresh Auth signing key: no key source")
	}
	id, jwk, err := opts.NewSigningKey()
	if err != nil {
		return err
	}
	if !authsettings.KeyID.MatchString(id) || jwk == "" {
		return fmt.Errorf("fresh Auth signing key: invalid key")
	}
	if dropped(change.DropSecrets, authsettings.SigningKeyPrefix+id) {
		return fmt.Errorf("fresh Auth signing key: ID %s collides with a source key", id)
	}
	change.Secrets[authsettings.SigningKeyPrefix+id] = jwk
	change.Secrets[authsettings.SignerPrefix+id] = strconv.FormatInt(opts.Now.Unix(), 10)
	return nil
}

func held(name string) bool {
	if slices.Contains(heldAuthKeys, name) {
		return true
	}
	return strings.HasPrefix(name, heldSMSPrefix) && !slices.Contains(keptSMSKeys, name)
}

func dropped(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}

// urlPaths are the paths of the production URLs the CLI writes: the app's
// origin, Auth's API base and its JWKS document.
var urlPaths = []string{"", "/", "/auth/v1", "/auth/v1/", "/auth/v1/.well-known/jwks.json", "/.well-known/jwks.json"}

// matchURLSecret finds the production URL whose fingerprint is the secret's
// and returns the same URL on the stage host.
func matchURLSecret(opts Options, key string) (string, bool) {
	if opts.SecretHash == nil || opts.Fingerprint == nil {
		return "", false
	}
	hash := opts.SecretHash(key)
	if hash == "" {
		return "", false
	}
	hosts := make([]string, 0, len(opts.StageHost))
	for host := range opts.StageHost {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	for _, host := range hosts {
		for _, scheme := range []string{"https://", "http://"} {
			for _, path := range urlPaths {
				if opts.Fingerprint(scheme+host+path) == hash {
					return scheme + opts.StageHost[host] + path, true
				}
			}
		}
	}
	return "", false
}

// rewriteURL replaces the host of an absolute http(s) URL when it is a
// production host in stageHost, keeping scheme, path, query and fragment. A
// port or user info leaves the value unchanged: it names something other
// than the app's public URL.
func rewriteURL(value string, stageHost map[string]string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.User != nil || parsed.Port() != "" {
		return value, false
	}
	next, ok := stageHost[strings.ToLower(parsed.Hostname())]
	if !ok || next == "" {
		return value, false
	}
	parsed.Host = next
	return parsed.String(), true
}

// MCPKeyHashSecret and MCPKeyPermissionsSecret are the Data API settings of
// the MCP server key slot: the key's SHA-256 and its permissions.
var (
	MCPKeyHashSecret        = "DATA_API_SERVER_KEY_" + strings.ToUpper(api.DataAPIMCPServerKeySlot) + "_SHA256"
	MCPKeyPermissionsSecret = "DATA_API_SERVER_KEY_" + strings.ToUpper(api.DataAPIMCPServerKeySlot) + "_PERMISSIONS"
)

// PlanMCP gives the stage its own MCP server key (ADR-590 amendment
// 2026-12-18). When the source app's MCP data tools are on, the stage's slot
// holds a new key's hash instead of the source key's, and PlanMCP returns
// the new key for apid to seal to the stage. When they are off, the stage
// gets no slot settings, so no key apid holds for another environment works
// on the stage.
func PlanMCP(change *Change, app App, sourceKey bool, newKey func() (key, hash string, err error)) (string, error) {
	if !sourceKey {
		for _, name := range app.Secrets {
			if (name == MCPKeyHashSecret || name == MCPKeyPermissionsSecret) && !slices.Contains(change.DropSecrets, name) {
				change.DropSecrets = append(change.DropSecrets, name)
			}
		}
		sort.Strings(change.DropSecrets)
		return "", nil
	}
	key, hash, err := newKey()
	if err != nil {
		return "", fmt.Errorf("new MCP key: %w", err)
	}
	if change.Secrets == nil {
		change.Secrets = map[string]string{}
	}
	change.Secrets[MCPKeyHashSecret] = hash
	return key, nil
}

// NewMCPKey makes a Data API server key as gregale data-api configure does:
// the key and the hex SHA-256 the Data API compares.
func NewMCPKey() (string, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	key := "gdsk_" + base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(key))
	return key, hex.EncodeToString(sum[:]), nil
}

// NewJWTSecret returns a fresh AUTH_JWT_SECRET in the form `gregale auth
// create` writes: 48 random bytes, base64url.
func NewJWTSecret() (string, error) {
	raw := make([]byte, 48)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
