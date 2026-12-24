package gregalemanifest

import (
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// RealtimeConfig declares an app's realtime endpoints in gregale.yaml
// (ADR-20261019102657). A deploy reconciles the slugged endpoints of each app
// it names: it creates and updates them, and disables (never deletes) one the
// manifest no longer declares, so its retained history and consumer groups
// survive and a rollback can enable it again.
type RealtimeConfig struct {
	Endpoints []RealtimeEndpoint `yaml:"endpoints" toml:"endpoints"`
}

// RealtimeEndpoint is one managed realtime endpoint, named by slug within
// its app.
type RealtimeEndpoint struct {
	// App is the app the endpoint belongs to; it defaults to the deployed
	// app and is required when the manifest deploys several functions.
	App  string `yaml:"app,omitempty" toml:"app"`
	Slug string `yaml:"slug" toml:"slug"`
	// Auth names a Gregale Auth app whose users connect with their access
	// tokens; the Auth app then authorizes channels. "none" accepts any
	// client. Leave it empty to use OIDC.
	Auth string        `yaml:"auth,omitempty" toml:"auth"`
	OIDC *RealtimeOIDC `yaml:"oidc,omitempty" toml:"oidc"`
	// Callbacks are paths on the app that receive connect, message and
	// disconnect events. Not allowed with Auth, whose callbacks are the
	// Auth app's.
	Callbacks               *RealtimeCallbacks      `yaml:"callbacks,omitempty" toml:"callbacks"`
	AllowedOrigins          []string                `yaml:"allowed_origins,omitempty" toml:"allowed_origins"`
	MaxConnections          int                     `yaml:"max_connections,omitempty" toml:"max_connections"`
	MaxMessageBytes         int64                   `yaml:"max_message_bytes,omitempty" toml:"max_message_bytes"`
	MaxConnectionAgeSeconds int64                   `yaml:"max_connection_age_seconds,omitempty" toml:"max_connection_age_seconds"`
	Enabled                 *bool                   `yaml:"enabled,omitempty" toml:"enabled"`
	ConsumerGroups          []RealtimeConsumerGroup `yaml:"consumer_groups,omitempty" toml:"consumer_groups"`
	// Channels grant channels from verified token claims without the
	// authorize callback; they need auth or oidc that issues tokens.
	Channels []RealtimeChannelRule `yaml:"channels,omitempty" toml:"channels"`
}

// RealtimeChannelRule grants a channel pattern such as "org:{org_id}:room:*"
// to tokens whose claims fill its placeholders. Presence also grants setting
// presence state and sending signals.
type RealtimeChannelRule struct {
	Pattern  string `yaml:"pattern" toml:"pattern"`
	Read     bool   `yaml:"read" toml:"read"`
	Presence bool   `yaml:"presence,omitempty" toml:"presence"`
}

// APIChannelRules converts the declared rules to their API form.
func (e RealtimeEndpoint) APIChannelRules() []api.RealtimeChannelRule {
	out := make([]api.RealtimeChannelRule, 0, len(e.Channels))
	for _, rule := range e.Channels {
		out = append(out, api.RealtimeChannelRule{Pattern: rule.Pattern, Read: rule.Read, Presence: rule.Presence})
	}
	return out
}

// RealtimeOIDC trusts an external identity provider's JWTs.
type RealtimeOIDC struct {
	Issuer     string   `yaml:"issuer" toml:"issuer"`
	JWKSURL    string   `yaml:"jwks_url" toml:"jwks_url"`
	Audience   []string `yaml:"audience,omitempty" toml:"audience"`
	Algorithms []string `yaml:"algorithms,omitempty" toml:"algorithms"`
}

// RealtimeCallbacks are the app paths realtimed calls.
type RealtimeCallbacks struct {
	Connect    string `yaml:"connect,omitempty" toml:"connect"`
	Message    string `yaml:"message,omitempty" toml:"message"`
	Disconnect string `yaml:"disconnect,omitempty" toml:"disconnect"`
}

// RealtimeConsumerGroup is a consumer group on one of the endpoint's
// channels. A deploy creates missing groups and never deletes one, because a
// group holds undelivered messages.
type RealtimeConsumerGroup struct {
	Channel      string `yaml:"channel" toml:"channel"`
	Name         string `yaml:"name" toml:"name"`
	LeaseSeconds *int   `yaml:"lease_seconds,omitempty" toml:"lease_seconds"`
	MaxAttempts  *int   `yaml:"max_attempts,omitempty" toml:"max_attempts"`
	// OrderingMetadataKey delivers the messages that share this metadata
	// key's value one at a time, in order (ADR-1039). An agent inbox orders
	// by thread_id (ADR-20261030125501 §2).
	OrderingMetadataKey *string `yaml:"ordering_metadata_key,omitempty" toml:"ordering_metadata_key"`
	// DeduplicationMetadataKey drops a message whose value of this key the
	// group already saw within its deduplication window.
	DeduplicationMetadataKey *string `yaml:"deduplication_metadata_key,omitempty" toml:"deduplication_metadata_key"`
	// DeadLetterPolicy is block, the default, where a dead-lettered message
	// holds back the later messages of its ordering key, or skip.
	DeadLetterPolicy *string `yaml:"dead_letter_policy,omitempty" toml:"dead_letter_policy"`
}

// validate checks the settings a deploy would otherwise send for the API
// to refuse.
func (g RealtimeConsumerGroup) validate() error {
	for _, key := range []struct {
		name  string
		value *string
	}{{"ordering_metadata_key", g.OrderingMetadataKey}, {"deduplication_metadata_key", g.DeduplicationMetadataKey}} {
		if key.value != nil && (*key.value == "" || len(*key.value) > api.RealtimeConsumerGroupOrderingFieldMaxBytes ||
			api.ValidateRealtimeMetadata(map[string]string{*key.value: ""}) != nil) {
			return fmt.Errorf("%s must be a metadata key of 1-%d bytes", key.name, api.RealtimeConsumerGroupOrderingFieldMaxBytes)
		}
	}
	if g.DeadLetterPolicy != nil && *g.DeadLetterPolicy != "block" && *g.DeadLetterPolicy != "skip" {
		return fmt.Errorf("dead_letter_policy must be block or skip, not %q", *g.DeadLetterPolicy)
	}
	return nil
}

// RealtimeAuthNone declares an endpoint that accepts any client.
const RealtimeAuthNone = "none"

// EndpointsFor returns the endpoints declared for app, and whether the
// manifest manages that app's realtime endpoints at all. defaultApp is the
// app a single-function deploy creates.
func (c *RealtimeConfig) EndpointsFor(app, defaultApp string) ([]RealtimeEndpoint, bool) {
	if c == nil {
		return nil, false
	}
	out := []RealtimeEndpoint{}
	for _, e := range c.Endpoints {
		if e.app(defaultApp) == app {
			out = append(out, e)
		}
	}
	return out, true
}

// Targets reports whether a deploy of app applies the trigger. A realtime
// trigger that names no app belongs to the app being deployed.
func (t Trigger) Targets(app string) bool {
	return t.App == app || t.App == "" && t.Kind == TriggerKindRealtime
}

func (e RealtimeEndpoint) app(defaultApp string) string {
	if e.App != "" {
		return e.App
	}
	return defaultApp
}

// AppRequiredForRealtimeTriggers refuses realtime triggers that name no app.
// Deploys that do not reconcile one app's realtime declarations (Git pushes,
// project deploys) call it, so such a trigger is never dropped silently.
func (m *Manifest) AppRequiredForRealtimeTriggers() error {
	if m == nil {
		return nil
	}
	for i, t := range m.Triggers {
		if t.Kind == TriggerKindRealtime && t.App == "" {
			return fmt.Errorf("trigger[%d]: realtime trigger %q names no app, so only `gregale deploy` of its own folder creates it", i, t.Slug)
		}
	}
	return nil
}

// validateRealtime checks the realtime section and the realtime triggers
// that name an endpoint by slug.
func (m *Manifest) validateRealtime() error {
	declared := map[string]bool{} // app + "/" + slug; app "" is the deployed app
	if m.Realtime != nil {
		if len(m.Functions) > 1 {
			for i, e := range m.Realtime.Endpoints {
				if e.App == "" {
					return fmt.Errorf("realtime.endpoints[%d]: app is required when the manifest deploys several functions", i)
				}
			}
		}
		for i, e := range m.Realtime.Endpoints {
			if err := e.validate(); err != nil {
				return fmt.Errorf("realtime.endpoints[%d]: %w", i, err)
			}
			key := e.App + "/" + e.Slug
			if declared[key] {
				return fmt.Errorf("realtime.endpoints[%d]: slug %q is declared twice for the same app", i, e.Slug)
			}
			declared[key] = true
		}
	}
	for i, t := range m.Triggers {
		if t.Kind != TriggerKindRealtime {
			continue
		}
		ref, ok := t.Config["endpoint"].(string)
		if !ok {
			continue
		}
		if !declared[t.App+"/"+ref] && !declared["/"+ref] {
			owner := "app " + t.App
			if t.App == "" {
				owner = "the deployed app; name the endpoint's app on the trigger too"
			}
			return fmt.Errorf("trigger[%d]: endpoint %q is not declared under realtime.endpoints for %s", i, ref, owner)
		}
	}
	return nil
}

func (e RealtimeEndpoint) validate() error {
	if err := api.ValidateRealtimeEndpointSlug(e.Slug); err != nil {
		return err
	}
	switch {
	case e.Auth != "" && e.OIDC != nil:
		return fmt.Errorf("set auth or oidc, not both")
	case e.Auth != "" && e.Auth != RealtimeAuthNone && e.Callbacks != nil:
		return fmt.Errorf("callbacks are the Auth app's when auth names one; remove callbacks")
	case e.Auth == "" && e.OIDC == nil:
		return fmt.Errorf("set auth (an Auth app, or %q) or oidc", RealtimeAuthNone)
	}
	if e.OIDC != nil {
		if err := api.ValidateRealtimeAuth(api.RealtimeAuthModeOIDCJWT, false, e.OIDC.Issuer, e.OIDC.JWKSURL, e.OIDC.Audience, e.OIDC.Algorithms, nil); err != nil {
			return err
		}
	}
	if e.Callbacks != nil {
		for name, path := range map[string]string{"connect": e.Callbacks.Connect, "message": e.Callbacks.Message, "disconnect": e.Callbacks.Disconnect} {
			if path != "" && !strings.HasPrefix(path, "/") {
				return fmt.Errorf("callbacks.%s must be a path starting with /", name)
			}
		}
	}
	if err := api.ValidateRealtimeOrigins(e.AllowedOrigins); err != nil {
		return err
	}
	if len(e.Channels) > 0 && e.Auth == RealtimeAuthNone {
		return fmt.Errorf("channels need verified tokens; use an Auth app or oidc instead of auth none")
	}
	if err := api.ValidateRealtimeChannelRules(e.APIChannelRules()); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i, g := range e.ConsumerGroups {
		if g.Channel == "" || g.Name == "" {
			return fmt.Errorf("consumer_groups[%d]: channel and name are required", i)
		}
		key := g.Channel + "\x00" + g.Name
		if seen[key] {
			return fmt.Errorf("consumer_groups[%d]: %s/%s is declared twice", i, g.Channel, g.Name)
		}
		if err := g.validate(); err != nil {
			return fmt.Errorf("consumer_groups[%d]: %w", i, err)
		}
		seen[key] = true
	}
	return nil
}
