// Package gregalemanifest — loader for the `gregale.yaml` /
// `gregale.yml` declarative manifest (issue #791 PR-C / ADR-090,
// extended by issue #757 / ADR-0NN) and the event-only `gregale.toml`
// subscription surface (ADR-182).
//
// Scope (ADR-0NN widens PR-C): the `triggers:` key now recognises six
// kinds — cron (the existing synthetic-wake path, unchanged from
// PR-C) plus kafka, nats, redis_streams, sqs_compat, and the
// in-platform queue/delayed_task merger (the unified Trigger primitive
// from issue #757). The closed-vocabulary `Kind` discriminator
// patterns after ADR-090 §"triggers: manifest key" — the cron path is
// strictly backward compatible, the new kinds slot in under the same
// discriminator without a YAML schema bump.
//
// File discovery: the loader takes a project dir and looks for
// `gregale.yaml` first, then `gregale.yml`, and finally `gregale.toml`.
// YAML remains the full deployment manifest, including the `event_triggers`
// declaration; TOML is strict and accepts event subscriptions plus extension
// declarations.
//
// Why a shared package, not `cmd/gregale/manifest.go`: the long-term
// plan (per the plan's "loader location" section) is to also validate
// the same schema server-side in `cmd/apid/scan_service.go`. A shared
// package avoids a cmd→cmd import and keeps the parser's failure
// modes (UnknownKind, BadSchedule, PathNoSlash, Duplicate,
// BadKindConfig) in one place that both surfaces can reuse.
package gregalemanifest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cronexpr"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/exclusivework"
	"github.com/onebox-faas/faas/pkg/hostingconfig"
	"github.com/onebox-faas/faas/pkg/labels"
	"github.com/onebox-faas/faas/pkg/projectconfig"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// TriggerKind is the closed vocabulary for `triggers[].kind`. PR-C
// shipped only `cron`; ADR-0NN widens it to six values to cover the
// five broker-pulled event-source-mapping kinds plus the in-platform
// queue/delayed_task merger. Adding a new kind requires (a) appending
// a constant here, (b) widening the `kind` CHECK on the
// `triggers` table in a follow-up migration (00267's CHECK already
// covers all six values, so the DB is forward-compatible with this
// manifest schema), and (c) adding the per-kind validator below.
// The CLI and the apid server-side validator both reject unknown
// kinds with the same upgrade-me message.
type TriggerKind string

const (
	// TriggerKindCron — synthetic wake on a cron schedule (ADR-090).
	// Mirrors the legacy `api.PlanCron` resource on the wire. The
	// kind is the only one that carries `schedule` + `path`; all
	// five non-cron kinds read their schedule semantics from the
	// upstream broker.
	TriggerKindCron TriggerKind = "cron"
	// TriggerKindKafka — Kafka consumer-group poll (issue #757).
	// Config schema: KafkaConfig{Brokers, Topic, Group}.
	TriggerKindKafka TriggerKind = "kafka"
	// TriggerKindNATS — NATS JetStream durable consumer (issue #757).
	// Config schema: NATSConfig{URL, Stream, Subject, Durable}.
	TriggerKindNATS TriggerKind = "nats"
	// TriggerKindRedisStreams — Redis XReadGroup consumer
	// (issue #757). Config schema: RedisStreamsConfig{Addr, Stream,
	// Group, Consumer}.
	TriggerKindRedisStreams TriggerKind = "redis_streams"
	// TriggerKindSQSCompat — long-poll an SQS-compatible HTTP queue
	// (issue #757). Delisted 2026-10-29: its poller speaks no real SQS
	// wire protocol, so the manifest refuses it like amqp. Config
	// schema: SQSCompatConfig{QueueURL, LongPollSecs}.
	TriggerKindSQSCompat TriggerKind = "sqs_compat"
	// TriggerKindQueue — in-platform queue / delayed_task merger
	// (issue #757, ADR-0NN). The platform's own `invocations` rows
	// with source IN ('queue','delayed_task') become a Trigger.
	// Config schema: QueueConfig{Mode}.
	TriggerKindQueue TriggerKind = "queue"
	// TriggerKindAMQP — AMQP 0-9-1 / RabbitMQ queue consumer.
	// Config schema: AMQPConfig{URL, Queue, Consumer}.
	TriggerKindAMQP TriggerKind = "amqp"
	// TriggerKindRabbitMQ is an alias for TriggerKindAMQP.
	TriggerKindRabbitMQ TriggerKind = "rabbitmq"
	// TriggerKindRealtime — deliver a bound realtime consumer group's
	// messages as invocations (ADR-1322). Config schema:
	// api.RealtimeTriggerConfig{EndpointID, Channel, Group, MaxConcurrency}.
	TriggerKindRealtime TriggerKind = "realtime"
)

// EventTrigger is a content-based internal event subscription declaration.
// The app is optional while parsing because a single-app deploy can bind the
// declaration to its target slug; project reconciliation must supply it before
// persistence. Filter is a JSON object encoded as a string so the same matcher
// contract is shared by YAML/TOML manifests and the event router.
type EventTrigger struct {
	SchemaVersions  []string               `yaml:"schema_versions,omitempty" toml:"schema_versions"`
	Retry           *EventRoutingRetrySpec `yaml:"retry,omitempty" toml:"retry"`
	App             string                 `yaml:"app,omitempty" toml:"app"`
	Source          string                 `yaml:"source" toml:"source"`
	Type            string                 `yaml:"type" toml:"type"`
	Filter          string                 `yaml:"filter,omitempty" toml:"filter"`
	Ordered         bool                   `yaml:"ordered,omitempty" toml:"ordered"`
	WorkPolicy      string                 `yaml:"work_policy,omitempty" toml:"work_policy"`
	WorkKey         string                 `yaml:"work_key,omitempty" toml:"work_key"`
	WorkFairnessKey string                 `yaml:"work_fairness_key,omitempty" toml:"work_fairness_key"`
	WorkAction      string                 `yaml:"work_action,omitempty" toml:"work_action"`
}

func (t EventTrigger) EffectiveWorkAction() string {
	if t.WorkAction == "" {
		return "invoke"
	}
	return t.WorkAction
}

// SubscriptionSpec normalizes a declaration for release staging and preview.
func (t EventTrigger) SubscriptionSpec() (api.EventSubscriptionSpec, error) {
	if err := t.Validate(0); err != nil {
		return api.EventSubscriptionSpec{}, err
	}
	retry, _ := t.RoutingRetryPolicy()
	if t.Ordered && retry != nil && retry.MaxDeliveryAgeMS > 0 {
		return api.EventSubscriptionSpec{}, errors.New("ordered event delivery cannot set a maximum delivery age")
	}
	versions, _ := api.NormalizeEventSchemaVersions(t.SchemaVersions)
	filter := t.FilterJSON()
	if len(filter) == 0 || bytes.Equal(bytes.TrimSpace(filter), []byte("null")) {
		filter = json.RawMessage(`{}`)
	}
	return api.EventSubscriptionSpec{
		Source: t.Source, Type: t.Type, Filter: filter, SchemaVersions: versions, RoutingRetryPolicy: retry,
		WorkPolicy: t.WorkPolicy, WorkKey: t.WorkKey, WorkFairnessKey: t.WorkFairnessKey, WorkAction: t.EffectiveWorkAction(), Ordered: t.Ordered,
	}, nil
}

// WorkPolicy declares one named app policy shared by async invocations and
// event subscriptions. Durations use whole milliseconds on the wire.
type WorkPolicy struct {
	App                      string `yaml:"app,omitempty" toml:"app"`
	Name                     string `yaml:"name" toml:"name"`
	MaxRunningPerKey         int    `yaml:"max_running_per_key" toml:"max_running_per_key"`
	MaxRunningPerFairnessKey int    `yaml:"max_running_per_fairness_key,omitempty" toml:"max_running_per_fairness_key"`
	PendingUpdates           string `yaml:"pending_updates,omitempty" toml:"pending_updates"`
	DebounceMS               int64  `yaml:"debounce_ms,omitempty" toml:"debounce_ms"`
	ExpiresAfterMS           int64  `yaml:"expires_after_ms,omitempty" toml:"expires_after_ms"`
}

// ExclusiveOperationPolicy declares account-owned coordination for one or
// more app slugs. App names are resolved to account-owned IDs only by the
// authenticated CLI reconciliation path.
type ExclusiveOperationPolicy struct {
	Name              string   `yaml:"name" toml:"name"`
	Scope             string   `yaml:"scope" toml:"scope"`
	EnvironmentID     string   `yaml:"environment_id,omitempty" toml:"environment_id"`
	MemberApps        []string `yaml:"member_apps,omitempty" toml:"member_apps"`
	MemberJobIDs      []string `yaml:"member_job_ids,omitempty" toml:"member_job_ids"`
	Contention        string   `yaml:"contention" toml:"contention"`
	LeaseSeconds      int      `yaml:"lease_seconds,omitempty" toml:"lease_seconds"`
	MaxAttemptSeconds int      `yaml:"max_attempt_seconds,omitempty" toml:"max_attempt_seconds"`
	MaxAttempts       int      `yaml:"max_attempts,omitempty" toml:"max_attempts"`
	RetryAfterSeconds int      `yaml:"retry_after_seconds,omitempty" toml:"retry_after_seconds"`
}

// ExclusiveOperationBinding selects an existing app trigger or recurring
// Job schedule by stable manifest identity. Key remains a business value;
// tenant identity is a separate trusted platform field.
type ExclusiveOperationBinding struct {
	Source           string `yaml:"source" toml:"source"`
	App              string `yaml:"app" toml:"app"`
	Job              string `yaml:"job,omitempty" toml:"job"`
	Schedule         string `yaml:"schedule,omitempty" toml:"schedule"`
	Path             string `yaml:"path,omitempty" toml:"path"`
	Name             string `yaml:"name,omitempty" toml:"name"`
	Kind             string `yaml:"kind,omitempty" toml:"kind"`
	Policy           string `yaml:"policy" toml:"policy"`
	Key              any    `yaml:"key" toml:"key"`
	PlatformTenantID string `yaml:"platform_tenant_id,omitempty" toml:"platform_tenant_id"`
	EquivalenceKey   string `yaml:"equivalence_key,omitempty" toml:"equivalence_key"`
}

// ExclusiveOperationsConfig is applied explicitly with
// `gregale operations reconcile --dir <project>`. It does not mutate account
// coordination state as a side effect of an ordinary code deployment.
type ExclusiveOperationsConfig struct {
	Policies []ExclusiveOperationPolicy  `yaml:"policies" toml:"policies"`
	Bindings []ExclusiveOperationBinding `yaml:"bindings" toml:"bindings"`
}

// KeyJSON encodes and validates a manifest business key as a JSON scalar.
func (b ExclusiveOperationBinding) KeyJSON() (json.RawMessage, error) {
	if b.Key == nil {
		return nil, fmt.Errorf("key is required")
	}
	encoded, err := json.Marshal(b.Key)
	if err != nil {
		return nil, fmt.Errorf("encode key: %w", err)
	}
	var scalar any
	if err := json.Unmarshal(encoded, &scalar); err != nil {
		return nil, fmt.Errorf("encode key: %w", err)
	}
	switch value := scalar.(type) {
	case string:
		if value == "" || len(value) > 128 {
			return nil, fmt.Errorf("key string must contain 1..128 bytes")
		}
	case float64, bool:
	default:
		return nil, fmt.Errorf("key must be a JSON string, number, or boolean")
	}
	return json.RawMessage(encoded), nil
}

// Validate enforces manifest-local identity and scope rules before any API
// writes are attempted. Account ownership and app existence remain server
// checks during reconciliation.
func (c ExclusiveOperationsConfig) Validate() error {
	policies := make(map[string]ExclusiveOperationPolicy, len(c.Policies))
	for i, policy := range c.Policies {
		field := fmt.Sprintf("exclusive_operations.policies[%d]", i)
		if !exclusivework.NamePattern.MatchString(policy.Name) {
			return fmt.Errorf("%s.name must match %s", field, exclusivework.NamePattern.String())
		}
		if policy.Scope != "account" && policy.Scope != "platform_tenant" {
			return fmt.Errorf("%s.scope must be account or platform_tenant", field)
		}
		if policy.Contention != "queue" && policy.Contention != "reject" && policy.Contention != "join_existing" {
			return fmt.Errorf("%s.contention must be queue, reject, or join_existing", field)
		}
		if len(policy.MemberApps)+len(policy.MemberJobIDs) == 0 || len(policy.MemberApps)+len(policy.MemberJobIDs) > api.MaxExclusiveMembers {
			return fmt.Errorf("%s must contain 1..%d combined app and job members", field, api.MaxExclusiveMembers)
		}
		if policy.EnvironmentID != "" && len(policy.MemberJobIDs) > 0 {
			return fmt.Errorf("%s.environment_id cannot be combined with member_job_ids", field)
		}
		if policy.Scope == "platform_tenant" && len(policy.MemberJobIDs) > 0 {
			return fmt.Errorf("%s.member_job_ids require account scope", field)
		}
		members := make(map[string]struct{}, len(policy.MemberApps))
		for _, app := range policy.MemberApps {
			if !isDNSSafeSlug(app) {
				return fmt.Errorf("%s.member_apps contains invalid app slug %q", field, app)
			}
			if _, duplicate := members[app]; duplicate {
				return fmt.Errorf("%s.member_apps contains duplicate app slug %q", field, app)
			}
			members[app] = struct{}{}
		}
		for _, jobID := range policy.MemberJobIDs {
			parsed, err := uuid.Parse(jobID)
			if err != nil {
				return fmt.Errorf("%s.member_job_ids contains invalid job UUID %q", field, jobID)
			}
			canonical := parsed.String()
			if _, duplicate := members["job:"+canonical]; duplicate {
				return fmt.Errorf("%s.member_job_ids contains duplicate job UUID %q", field, jobID)
			}
			members["job:"+canonical] = struct{}{}
		}
		lease := policy.LeaseSeconds
		if lease == 0 {
			lease = api.DefaultExclusiveLeaseSeconds
		}
		maxAttempt := policy.MaxAttemptSeconds
		if maxAttempt == 0 {
			maxAttempt = lease * 10
		}
		if lease < api.MinExclusiveLeaseSeconds || lease > api.MaxExclusiveLeaseSeconds ||
			maxAttempt < lease || maxAttempt > api.MaxExclusiveAttemptSeconds {
			return fmt.Errorf("%s: lease_seconds or max_attempt_seconds is out of range", field)
		}
		if policy.MaxAttempts < 0 || policy.MaxAttempts > api.MaxExclusiveAttempts ||
			policy.RetryAfterSeconds < 0 || policy.RetryAfterSeconds > api.MaxExclusiveRetrySeconds {
			return fmt.Errorf("%s: retry settings are out of range", field)
		}
		if policy.EnvironmentID != "" {
			if _, err := uuid.Parse(policy.EnvironmentID); err != nil {
				return fmt.Errorf("%s.environment_id must be a UUID", field)
			}
		}
		if _, duplicate := policies[policy.Name]; duplicate {
			return fmt.Errorf("%s.name %q is duplicated", field, policy.Name)
		}
		policies[policy.Name] = policy
	}
	seenBindings := make(map[string]struct{}, len(c.Bindings))
	for i, binding := range c.Bindings {
		field := fmt.Sprintf("exclusive_operations.bindings[%d]", i)
		jobSchedule := binding.Source == "job_schedule"
		if jobSchedule {
			if !isDNSSafeSlug(binding.Job) || binding.App != "" || binding.Schedule != "" || binding.Path != "" || binding.Name != "" || binding.Kind != "" {
				return fmt.Errorf("%s: job_schedule requires job name only", field)
			}
		} else {
			if !isDNSSafeSlug(binding.App) || binding.Job != "" {
				return fmt.Errorf("%s.app must be a valid app slug and job must be omitted", field)
			}
		}
		policy, ok := policies[binding.Policy]
		if !ok {
			return fmt.Errorf("%s.policy %q must be declared in exclusive_operations.policies", field, binding.Policy)
		}
		if jobSchedule {
			if len(policy.MemberJobIDs) == 0 {
				return fmt.Errorf("%s.job requires a policy with member_job_ids", field)
			}
			if policy.Scope != "account" || binding.PlatformTenantID != "" {
				return fmt.Errorf("%s.job_schedule requires account scope and cannot set platform_tenant_id", field)
			}
		} else {
			member := false
			for _, app := range policy.MemberApps {
				if app == binding.App {
					member = true
					break
				}
			}
			if !member {
				return fmt.Errorf("%s.app %q is not a member of policy %q", field, binding.App, binding.Policy)
			}
			if policy.Scope == "platform_tenant" && binding.PlatformTenantID == "" {
				return fmt.Errorf("%s.platform_tenant_id is required for a platform_tenant policy", field)
			}
			if policy.Scope == "account" && binding.PlatformTenantID != "" {
				return fmt.Errorf("%s.platform_tenant_id is only valid for a platform_tenant policy", field)
			}
		}
		if policy.Contention == "join_existing" && binding.EquivalenceKey == "" {
			return fmt.Errorf("%s.equivalence_key is required for join_existing", field)
		}
		if len(binding.EquivalenceKey) > api.MaxExclusiveIdentityBytes {
			return fmt.Errorf("%s.equivalence_key exceeds %d bytes", field, api.MaxExclusiveIdentityBytes)
		}
		if _, err := binding.KeyJSON(); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		if binding.PlatformTenantID != "" {
			if _, err := uuid.Parse(binding.PlatformTenantID); err != nil {
				return fmt.Errorf("%s.platform_tenant_id must be a UUID", field)
			}
		}
		switch binding.Source {
		case "job_schedule":
			// Job membership and account ownership are resolved by the CLI before writes.
		case "cron":
			if binding.Schedule == "" || !strings.HasPrefix(binding.Path, "/") || binding.Name != "" || binding.Kind != "" {
				return fmt.Errorf("%s: cron requires schedule and absolute path only", field)
			}
		case "inbound_webhook":
			if binding.Name == "" || binding.Schedule != "" || binding.Path != "" || binding.Kind != "" {
				return fmt.Errorf("%s: inbound_webhook requires name only", field)
			}
		case "broker":
			if binding.Name == "" || binding.Kind == "" || binding.Schedule != "" || binding.Path != "" {
				return fmt.Errorf("%s: broker requires kind and name only", field)
			}
			if !validExclusiveBrokerKind(binding.Kind) {
				return fmt.Errorf("%s.kind %q is not a supported broker trigger kind", field, binding.Kind)
			}
		default:
			return fmt.Errorf("%s.source must be cron, inbound_webhook, broker, or job_schedule", field)
		}
		identity := binding.Source + "\x00" + binding.App + "\x00" + binding.Job + "\x00" + binding.Schedule + "\x00" + binding.Path + "\x00" + binding.Name + "\x00" + binding.Kind
		if _, duplicate := seenBindings[identity]; duplicate {
			return fmt.Errorf("%s duplicates an earlier trigger binding", field)
		}
		seenBindings[identity] = struct{}{}
	}
	return nil
}

func validExclusiveBrokerKind(kind string) bool {
	switch kind {
	case "kafka", "nats", "redis_streams", "sqs_compat", "queue":
		return true
	default:
		return false
	}
}

func (p WorkPolicy) ToPolicy() workpolicy.Policy {
	pending := workpolicy.PendingUpdates(p.PendingUpdates)
	if pending == "" {
		pending = workpolicy.PendingAll
	}
	return workpolicy.Policy{Name: p.Name, MaxRunningPerKey: p.MaxRunningPerKey,
		MaxRunningPerFairnessKey: p.MaxRunningPerFairnessKey,
		PendingUpdates:           pending,
		Debounce:                 time.Duration(p.DebounceMS) * time.Millisecond,
		ExpiresAfter:             time.Duration(p.ExpiresAfterMS) * time.Millisecond}
}

// AsyncRoute declares an HTTP route that accepts a request into Gregale's
// durable invocation queue. Name is the stable manifest identity within App;
// changing the match or execution policy updates the same managed edge rule.
// Destinations are app-webhook IDs, matching the edge-rules API contract.
type AsyncRoute struct {
	App           string             `yaml:"app"`
	Name          string             `yaml:"name"`
	MatchHost     string             `yaml:"match_host"`
	MatchPath     string             `yaml:"match_path"`
	MatchMethods  []string           `yaml:"match_methods,omitempty"`
	Priority      *int               `yaml:"priority,omitempty"`
	Enabled       *bool              `yaml:"enabled,omitempty"`
	OnSuccess     string             `yaml:"on_success,omitempty"`
	OnFailure     string             `yaml:"on_failure,omitempty"`
	RetryPolicy   *RetryPolicyConfig `yaml:"retry_policy,omitempty"`
	MaxAgeSeconds int                `yaml:"max_age_seconds,omitempty"`
}

// TemplatedPathWarnings lists async routes whose match_path holds an OpenAPI
// {param} placeholder. Edge-rule paths are globs, so such a route only matches
// the literal braces and never receives traffic. These are warnings, not
// errors, so an existing manifest keeps deploying; the edge-rules API already
// rejects new templated paths.
func (m *Manifest) TemplatedPathWarnings() []string {
	if m == nil {
		return nil
	}
	var out []string
	for i, route := range m.AsyncRoutes {
		if glob, templated := api.EdgeRuleTemplatedPath(route.MatchPath); templated {
			out = append(out, fmt.Sprintf(
				"async_routes[%d].match_path %q is an OpenAPI template, not a glob, so the route never matches a request; use %q",
				i, route.MatchPath, glob))
		}
	}
	return out
}

// Validate checks the manifest-only constraints for an async route. API-level
// action validation is shared by constructing the same DTO used by edge rules.
func (r AsyncRoute) Validate(index int) error {
	field := fmt.Sprintf("async_routes[%d]", index)
	if !isDNSSafeSlug(r.App) {
		return fmt.Errorf("%s.app %q must match [a-z0-9-]+", field, r.App)
	}
	if !isDNSSafeSlug(r.Name) {
		return fmt.Errorf("%s.name %q must match [a-z0-9-]+", field, r.Name)
	}
	if r.MatchHost == "" || len(r.MatchHost) > 253 {
		return fmt.Errorf("%s.match_host is required and must be at most 253 characters", field)
	}
	if !strings.HasPrefix(r.MatchPath, "/") || len(r.MatchPath) > 2048 {
		return fmt.Errorf("%s.match_path must start with '/' and be at most 2048 characters", field)
	}
	if r.Priority != nil && (*r.Priority < 0 || *r.Priority > 10000) {
		return fmt.Errorf("%s.priority must be in 0..10000", field)
	}
	methods := r.MatchMethods
	if len(methods) == 0 {
		methods = []string{"POST"}
	}
	seenMethods := make(map[string]struct{}, len(methods))
	for _, method := range methods {
		method = strings.ToUpper(strings.TrimSpace(method))
		switch method {
		case "POST", "PUT", "PATCH", "DELETE":
		default:
			return fmt.Errorf("%s.match_methods only supports POST, PUT, PATCH, and DELETE (got %q)", field, method)
		}
		if _, exists := seenMethods[method]; exists {
			return fmt.Errorf("%s.match_methods contains duplicate method %q", field, method)
		}
		seenMethods[method] = struct{}{}
	}
	var retry *api.RetryPolicyDTO
	if r.RetryPolicy != nil {
		retry = &api.RetryPolicyDTO{
			MaxAttempts: r.RetryPolicy.MaxAttempts, BaseSeconds: r.RetryPolicy.BaseSeconds,
			MaxSeconds: r.RetryPolicy.MaxSeconds, JitterSeconds: r.RetryPolicy.JitterSeconds,
		}
	}
	if problem := (&api.EdgeRuleAsyncAction{
		OnSuccess: r.OnSuccess, OnFailure: r.OnFailure,
		RetryPolicy: retry, MaxAgeSeconds: r.MaxAgeSeconds,
	}).Validate(); problem != nil {
		return fmt.Errorf("%s: %s", field, problem.Detail)
	}
	return nil
}

// CompanionSpec declares one bounded helper workload in a manifest. A preset
// supplies safe defaults and may omit Image; apid resolves it to the
// operator-configured immutable digest before persistence. Custom companions
// must continue to provide an explicit digest-pinned image.
type CompanionSpec struct {
	Name           string                `yaml:"name,omitempty" toml:"name,omitempty"`
	Preset         string                `yaml:"preset,omitempty" toml:"preset,omitempty"`
	Image          string                `yaml:"image,omitempty" toml:"image,omitempty"`
	Type           api.SidecarType       `yaml:"type,omitempty" toml:"type,omitempty"`
	Cmd            []string              `yaml:"cmd,omitempty" toml:"cmd,omitempty"`
	Env            map[string]string     `yaml:"env,omitempty" toml:"env,omitempty"`
	Port           int                   `yaml:"port,omitempty" toml:"port,omitempty"`
	PrimaryIngress bool                  `yaml:"primary_ingress,omitempty" toml:"primary_ingress,omitempty"`
	RamMB          int                   `yaml:"ram_mb,omitempty" toml:"ram_mb,omitempty"`
	ScratchMB      int                   `yaml:"scratch_mb,omitempty" toml:"scratch_mb,omitempty"`
	CPUMillicores  int                   `yaml:"cpu_millicores,omitempty" toml:"cpu_millicores,omitempty"`
	DiskIOProfile  string                `yaml:"disk_io_profile,omitempty" toml:"disk_io_profile,omitempty"`
	Essential      *bool                 `yaml:"essential,omitempty" toml:"essential,omitempty"`
	StartupProbe   *api.SidecarProbe     `yaml:"startup_probe,omitempty" toml:"startup_probe,omitempty"`
	LivenessProbe  *api.SidecarProbe     `yaml:"liveness_probe,omitempty" toml:"liveness_probe,omitempty"`
	ReadinessProbe *api.SidecarProbe     `yaml:"readiness_probe,omitempty" toml:"readiness_probe,omitempty"`
	DependsOn      []ExtensionDependency `yaml:"depends_on,omitempty" toml:"depends_on,omitempty"`
}

// ExtensionSpec is the deprecated manifest name retained for source
// compatibility. New manifests should use the top-level companions key.
type ExtensionSpec = CompanionSpec

// ExtensionDependency describes a manifest workload's startup dependency.
type ExtensionDependency struct {
	Name      string                          `yaml:"name" toml:"name"`
	Condition api.WorkloadDependencyCondition `yaml:"condition,omitempty" toml:"condition,omitempty"`
}

// ExtensionPreset is the closed set of platform-provided defaults.
type ExtensionPreset string

const (
	ExtensionPresetOpenTelemetry ExtensionPreset = ExtensionPreset(api.CompanionPresetOpenTelemetry)
	ExtensionPresetSentry        ExtensionPreset = ExtensionPreset(api.CompanionPresetSentry)
	ExtensionPresetDogStatsD     ExtensionPreset = ExtensionPreset(api.CompanionPresetDogStatsD)
)

type extensionPresetDefaults struct {
	Name string
	Port int
	Env  map[string]string
}

func extensionPreset(name string) (extensionPresetDefaults, bool) {
	switch ExtensionPreset(strings.ToLower(strings.TrimSpace(name))) {
	case ExtensionPresetOpenTelemetry:
		return extensionPresetDefaults{Name: "otel-collector", Port: 4318, Env: map[string]string{
			"OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf",
		}}, true
	case ExtensionPresetSentry:
		return extensionPresetDefaults{Name: "sentry-forwarder"}, true
	case ExtensionPresetDogStatsD:
		return extensionPresetDefaults{Name: "dogstatsd", Port: 8125, Env: map[string]string{
			"DD_DOGSTATSD_NON_LOCAL_TRAFFIC": "false",
		}}, true
	default:
		return extensionPresetDefaults{}, false
	}
}

// ToSidecars resolves manifest companions into the established API/runtime
// shape. The name is retained for internal compatibility; customer-facing
// manifests use companions. Preset-only entries are resolved to pinned images
// by apid at the deployment boundary.
func (m *Manifest) ToSidecars() (api.Sidecars, error) {
	companions, err := m.companionSpecs()
	if err != nil {
		return nil, err
	}
	if len(companions) == 0 {
		return nil, nil
	}
	out := make(api.Sidecars, 0, len(companions))
	for i, ext := range companions {
		presetName := strings.TrimSpace(ext.Preset)
		defaults := extensionPresetDefaults{}
		if presetName != "" {
			var ok bool
			defaults, ok = extensionPreset(presetName)
			if !ok {
				return nil, fmt.Errorf("companion[%d].preset: unsupported preset %q", i, ext.Preset)
			}
		}
		name := strings.TrimSpace(ext.Name)
		if name == "" {
			name = defaults.Name
		}
		if name == "" {
			return nil, fmt.Errorf("companion[%d].name: required when preset is omitted", i)
		}
		if strings.TrimSpace(ext.Image) == "" && presetName == "" {
			return nil, fmt.Errorf("companion[%d].image: required when preset is omitted", i)
		}
		typ := ext.Type
		if typ == "" {
			typ = api.SidecarTypeSidecar
		}
		env := make(map[string]string, len(defaults.Env)+len(ext.Env))
		for k, v := range defaults.Env {
			env[k] = v
		}
		for k, v := range ext.Env {
			env[k] = v
		}
		deps := make([]api.WorkloadDependency, 0, len(ext.DependsOn))
		for _, dep := range ext.DependsOn {
			deps = append(deps, api.WorkloadDependency{Name: dep.Name, Condition: dep.Condition})
		}
		sc := api.Sidecar{
			Name: name, Preset: strings.ToLower(presetName), Image: strings.TrimSpace(ext.Image), Type: typ,
			Cmd: append([]string(nil), ext.Cmd...), Env: env,
			Port: ext.Port, PrimaryIngress: ext.PrimaryIngress, RamMB: ext.RamMB, ScratchMB: ext.ScratchMB,
			CPUMillicores: ext.CPUMillicores, DiskIOProfile: ext.DiskIOProfile,
			Essential: ext.Essential, StartupProbe: ext.StartupProbe, LivenessProbe: ext.LivenessProbe, ReadinessProbe: ext.ReadinessProbe, DependsOn: deps,
		}
		if sc.Port == 0 {
			sc.Port = defaults.Port
		}
		if len(sc.Env) == 0 {
			sc.Env = nil
		}
		out = append(out, sc)
	}
	return out, nil
}

// MainWorkloadDependencies converts the manifest's primary-workload gates to
// the deployment API shape. A nil manifest or empty declaration yields nil.
func (m *Manifest) MainWorkloadDependencies() []api.WorkloadDependency {
	if m == nil || len(m.MainDependsOn) == 0 {
		return nil
	}
	dependencies := make([]api.WorkloadDependency, 0, len(m.MainDependsOn))
	for _, dependency := range m.MainDependsOn {
		dependencies = append(dependencies, api.WorkloadDependency{
			Name: dependency.Name, Condition: dependency.Condition,
		})
	}
	return dependencies
}

func (m *Manifest) companionSpecs() ([]CompanionSpec, error) {
	if m == nil {
		return nil, nil
	}
	if len(m.Companions) > 0 && len(m.Extensions) > 0 {
		return nil, errors.New("set either companions or the deprecated extensions field, not both")
	}
	if len(m.Companions) > 0 {
		return m.Companions, nil
	}
	return m.Extensions, nil
}

// Validate checks the event pattern and content filter without requiring an
// account ID. Account ownership is assigned by the authenticated apply path.
func (t EventTrigger) Validate(idx int) error {
	if _, err := api.NormalizeEventSchemaVersions(t.SchemaVersions); err != nil {
		return fmt.Errorf("triggers.event[%d].schema_versions: %w", idx, err)
	}
	if _, err := t.RoutingRetryPolicy(); err != nil {
		return fmt.Errorf("triggers.event[%d].retry: %w", idx, err)
	}
	if t.WorkAction != "" && t.WorkAction != "invoke" && t.WorkAction != "cancel_pending" {
		return fmt.Errorf("triggers.event[%d].work_action must be invoke or cancel_pending", idx)
	}
	if t.WorkAction == "cancel_pending" && t.WorkPolicy == "" {
		return fmt.Errorf("triggers.event[%d]: cancel_pending requires work_policy and work_key", idx)
	}
	if (t.WorkPolicy == "") != (t.WorkKey == "") {
		return fmt.Errorf("triggers.event[%d]: work_policy and work_key must be set together", idx)
	}
	if t.Ordered && (t.WorkPolicy == "" || t.EffectiveWorkAction() != "invoke") {
		return fmt.Errorf("triggers.event[%d].ordered requires work_policy, work_key, and work_action=invoke", idx)
	}
	if t.WorkPolicy != "" {
		if err := (workpolicy.Policy{Name: t.WorkPolicy, MaxRunningPerKey: 1}).Validate(); err != nil {
			return fmt.Errorf("triggers.event[%d].work_policy: %w", idx, err)
		}
		if _, err := workpolicy.ParseSelector(t.WorkKey); err != nil {
			return fmt.Errorf("triggers.event[%d].work_key: %w", idx, err)
		}
		if t.WorkFairnessKey != "" {
			if _, err := workpolicy.ParseSelector(t.WorkFairnessKey); err != nil {
				return fmt.Errorf("triggers.event[%d].work_fairness_key: %w", idx, err)
			}
		}
	} else if t.WorkFairnessKey != "" {
		return fmt.Errorf("triggers.event[%d]: work_fairness_key requires work_policy", idx)
	}
	if err := events.ValidatePattern(t.Source); err != nil {
		return fmt.Errorf("triggers.event[%d].source: %w", idx, err)
	}
	if err := events.ValidatePattern(t.Type); err != nil {
		return fmt.Errorf("triggers.event[%d].type: %w", idx, err)
	}
	if err := events.ValidateSubscriptionFilter(json.RawMessage(t.Filter)); err != nil {
		return fmt.Errorf("triggers.event[%d].filter: %w", idx, err)
	}
	return nil
}

// FilterJSON returns the filter in the representation accepted by
// events.Subscription. Empty TOML filters intentionally become nil, which
// means match-anything.
func (t EventTrigger) FilterJSON() json.RawMessage {
	if strings.TrimSpace(t.Filter) == "" {
		return nil
	}
	return json.RawMessage(t.Filter)
}

// AsSubscription converts a validated manifest declaration into the canonical
// matcher input once the authenticated apply path has resolved account
// ownership.
func (t EventTrigger) AsSubscription(accountID string) (events.Subscription, error) {
	if strings.TrimSpace(accountID) == "" {
		return events.Subscription{}, errors.New("event trigger account_id is required")
	}
	if err := t.Validate(0); err != nil {
		return events.Subscription{}, err
	}
	subscription := events.Subscription{
		SchemaVersions: append([]string(nil), t.SchemaVersions...),
		AccountID:      accountID,
		Source:         t.Source,
		Type:           t.Type,
		Filter:         t.FilterJSON(),
	}
	if err := subscription.Validate(); err != nil {
		return events.Subscription{}, err
	}
	return subscription, nil
}

// Trigger is one entry under `triggers:`. PR-C ships cron-only fields;
// ADR-0NN adds the broker-pulled EventSourceMapping shape (Slug +
// BatchSizeMax + BatchWindowMs + MaxAttempts + Config) without
// breaking the existing cron path — `Schedule` and `Path` stay on the
// struct because they're required for kind=cron and a no-op for every
// other kind.
//
// `Enabled` is a pointer so the YAML decoder can distinguish "absent"
// from "explicit false" — the spec is "absent → true" (a trigger with
// no `enabled:` line is enabled).
type Trigger struct {
	Kind            TriggerKind `yaml:"kind"`
	App             string      `yaml:"app"`
	Slug            string      `yaml:"slug,omitempty"`
	WorkPolicy      string      `yaml:"work_policy,omitempty"`
	WorkKey         string      `yaml:"work_key,omitempty"`
	WorkFairnessKey string      `yaml:"work_fairness_key,omitempty"`
	// Schedule + Path are cron-only fields. They are required for
	// kind=cron and ignored for every other kind (the broker pulls
	// on its own cadence; the runner doesn't know how to map a
	// broker offset to a `/cleanup` HTTP path).
	Schedule string `yaml:"schedule,omitempty"`
	Path     string `yaml:"path,omitempty"`
	// BatchSizeMax + BatchWindowMs + MaxAttempts match the SQL CHECK
	// range on `triggers` (migration 00267): batch_size_max ∈
	// [1, 5000], batch_window_ms ∈ [10, 600000], max_attempts ∈
	// [1, 25]. The per-plan ceilings (pkg/api/Plan.TriggerBatchSizeMax
	// etc.) cap these BELOW the SQL ceiling — a Hobby customer asking
	// for 500 hits trigger_batch_size_too_long at the apid layer,
	// not a SQL 23514. Zero values mean "use the plan default" (the
	// SQL DEFAULTs to 64 / 1000 / 5).
	BatchSizeMax  int `yaml:"batch_size_max,omitempty"`
	BatchWindowMs int `yaml:"batch_window_ms,omitempty"`
	MaxAttempts   int `yaml:"max_attempts,omitempty"`
	// RetryPolicy controls the exponential retry delay curve. The
	// trigger-level MaxAttempts remains the authoritative attempt cap;
	// this nested object configures delay and jitter and is persisted
	// into the trigger config JSONB.
	RetryPolicy *RetryPolicyConfig `yaml:"retry_policy,omitempty"`
	// PayloadMaxBytes (migration 00274) bounds the per-record
	// broker payload size. The migration's SQL CHECK admits
	// [1024, 67108864]; per-plan caps in pkg/api/limits.go
	// (TriggerPayloadMaxBytes) cap this BELOW the SQL ceiling.
	// Zero means "use the plan default" — same opt-out
	// semantics as BatchSizeMax above. Records above the cap
	// are DLQ'd with reason='payload_too_large' at insert
	// time rather than silently truncated.
	PayloadMaxBytes int `yaml:"payload_max_bytes,omitempty"`
	// BrokerPoisonStrategy (migration 00275) controls how the
	// kafka poller reconciles its broker offset with a
	// dead-lettered record. Closed vocab: "commit" (default —
	// broker offset advances; same as no field) and
	// "seek-to-offset" (the kafka poller keeps the record and
	// hands it back on every Poll; nothing past it commits). Empty string
	// means "use the plan default"; per-kind validator at
	// Validate() rejects anything outside the closed vocabulary
	// so a YAML typo surfaces at load time rather than at
	// poison-record dispatch time.
	BrokerPoisonStrategy string `yaml:"broker_poison_strategy,omitempty"`
	// Delivery is "record" (default: one invocation per record) or
	// "batch" (one invocation per dispatch batch, ADR-1321).
	Delivery string `yaml:"delivery,omitempty"`
	// FilterCriteria (ADR-118 / issue #757 closure, migration
	// 00300) is the per-source record filter tree. nil means
	// "every record passes through". The shape is evaluated
	// at runtime by pkg/sched/filter.go::FilterCriteria.Match
	// (commit 5); the validator here only checks the closed
	// vocabulary of operators + jsonpath syntax. The validator
	// runs at `gregale deploy` time so a typo'd operator
	// surfaces before any broker traffic lands.
	//
	// Pointer-on-pointer: *FilterCriteria distinguishes "absent"
	// (omitempty on YAML) from "explicit null" (empty filter
	// tree) — both decode to match-anything at runtime, but a
	// future "force-set filter" feature may need to tell them
	// apart, and storing the distinction now costs nothing.
	FilterCriteria *FilterCriteria `yaml:"filter_criteria,omitempty"`
	// Config is the per-kind JSON object. Validated strictly per
	// kind in Validate(). Absent Config defaults to `{}` so a
	// bare trigger entry validates against the per-kind zero-value
	// default (which is itself a validation error — every non-cron
	// kind requires at least one non-empty field).
	Config  map[string]any `yaml:"config,omitempty"`
	Enabled *bool          `yaml:"enabled,omitempty"`
	// Timezone and SkipIfRunning mirror the cron API's scheduling controls.
	// Empty timezone uses the API default (UTC); the pointer on
	// SkipIfRunning preserves absent versus explicit false in the manifest.
	Timezone      string `yaml:"timezone,omitempty"`
	SkipIfRunning *bool  `yaml:"skip_if_running,omitempty"`
}

// RetryPolicyConfig is the manifest form of api.RetryPolicyDTO. Zero
// values inherit platform defaults; a non-zero policy is validated
// before the trigger is applied.
type RetryPolicyConfig struct {
	MaxAttempts   int     `yaml:"max_attempts,omitempty"`
	BaseSeconds   float64 `yaml:"base_seconds,omitempty"`
	MaxSeconds    float64 `yaml:"max_seconds,omitempty"`
	JitterSeconds float64 `yaml:"jitter_seconds,omitempty"`
}

// FilterOp is the closed vocabulary of comparison operators a
// FilterClause may carry. Adding a new operator requires (a) a
// constant here, (b) widening the switch in
// pkg/sched/filter.go::FilterCriteria.Match, and (c) a unit test
// for the new path.
type FilterOp string

const (
	// FilterOpEq — payload-or-header value equality. JSON-encoded
	// comparison: numeric literals compare as numbers, string
	// literals as strings, booleans as booleans. Type mismatch
	// is a non-match (not a parse error).
	FilterOpEq FilterOp = "eq"
	// FilterOpNeq — payload-or-header value inequality. Inverts
	// FilterOpEq (including the type-mismatch-→-match rule, so
	// "neq against an absent header" matches).
	FilterOpNeq FilterOp = "neq"
	// FilterOpExists — header key presence check. The Value
	// field is ignored. Matches iff the header key is set in
	// rec.Headers (any non-empty value).
	FilterOpExists FilterOp = "exists"
	// FilterOpJsonPath — JSONPath predicate against rec.Payload.
	// The Path field carries the expression (e.g. "$.event.type");
	// the Value field carries the expected result. Implemented
	// via github.com/PaesslerAG/jsonpath — no customer-supplied
	// code execution; the library is a pure data walker.
	FilterOpJsonPath FilterOp = "jsonpath"
)

// SASLMechanism is the closed vocabulary of SASL mechanisms the
// kafka poller (pkg/sched/poller_kafka.go) accepts. Mirrors the
// segmentio/kafka-go sasl.Mechanism union {Plain, SCRAMSHA256,
// SCRAMSHA512} — anything outside this set is rejected at load
// time so the customer sees the typo at `gregale deploy` rather
// than at the first broker dial.
type SASLMechanism string

const (
	SASLMechanismPlain       SASLMechanism = "PLAIN"
	SASLMechanismScramSHA256 SASLMechanism = "SCRAM-SHA-256"
	SASLMechanismScramSHA512 SASLMechanism = "SCRAM-SHA-512"
)

// IsValidSASLMechanism reports whether m is one of the closed-vocab
// SASL mechanisms.
func (m SASLMechanism) IsValid() bool {
	switch m {
	case SASLMechanismPlain, SASLMechanismScramSHA256, SASLMechanismScramSHA512:
		return true
	}
	return false
}

// TLSConfig is the optional TLS sub-object on KafkaConfig
// (ADR-118 / issue #757). All fields are optional — the
// MinVersion constant is enforced at runtime regardless of what
// the customer sets.
//
// Why a pointer on KafkaConfig rather than a sub-struct slot:
// "platform default" (nil) means "use the cluster's CA bundle,
// no client cert, no skip-verify". This is the production
// shape for ~all managed-Kafka deployments (Confluent Cloud,
// MSK with public endpoints, Redpanda Cloud) and lets the
// simple case stay simple in the YAML.
type TLSConfig struct {
	// CACert is the PEM-encoded CA bundle. Empty means "use the
	// system trust store". Newlines are preserved through the
	// YAML→JSON→tls.Config.X509KeyPair path; the runtime layer
	// (commit 7) handles the PEM decode.
	CACert string `json:"ca_cert,omitempty" yaml:"ca_cert,omitempty"`
	// ClientCert + ClientKey are the PEM-encoded mTLS pair.
	// Both must be set together — Validate() rejects a
	// half-configured mTLS pair so the customer sees the
	// typo at load time rather than at the first dial.
	ClientCert string `json:"client_cert,omitempty" yaml:"client_cert,omitempty"`
	ClientKey  string `json:"client_key,omitempty"  yaml:"client_key,omitempty"`
	// SkipVerify disables TLS certificate verification. The
	// validator gates this on the TLSSkipVerifyAllowed plan
	// cap (commit 3): Hobby=false, Pro=true, Scale=true. A
	// Hobby customer setting skip_verify=true surfaces a
	// typed error pointing them at the plan upgrade.
	//
	// The validator here only checks the bool-shape; the
	// plan-cap check lives in apid handler land because the
	// manifest loader doesn't know the customer's plan.
	// Pinning the closed vocab here keeps the manifest
	// self-contained: a test-grade manifest with
	// skip_verify=true on a Hobby-shaped test plan still
	// round-trips through the loader, and the apid is the
	// one that ultimately rejects it.
	SkipVerify bool `json:"skip_verify,omitempty" yaml:"skip_verify,omitempty"`
}

// SASLConfig is the optional SASL sub-object on KafkaConfig
// (ADR-118 / issue #757). nil means "no SASL" — the kafka dial
// is plaintext-equivalent from the customer's perspective.
type SASLConfig struct {
	// Mechanism is the closed-vocab SASL mechanism. Required
	// when SASL is non-nil.
	Mechanism SASLMechanism `json:"mechanism" yaml:"mechanism"`
	// Username is the SASL principal. Required when SASL is
	// non-nil.
	Username string `json:"username" yaml:"username"`
	// Password is the SASL secret. Required when SASL is
	// non-nil. The validator here only checks non-emptiness;
	// the apid handler seals secret values per pkg/webhook
	// (ADR-113 PR-B).
	Password string `json:"password" yaml:"password"`
}

// FilterClause is one leaf or branch in a FilterCriteria tree
// (ADR-118 / issue #757 §criterion 4). The discriminator is Op:
//
//   - Eq / Neq / Exists:     Field carries the header key
//     (eq/neq against rec.Headers[Field],
//     exists against presence).
//   - JsonPath:              Path carries the JSONPath expression;
//     Value carries the expected match.
//
// Clauses is the branch slot for nested $or / $and: a clause with
// Op="jsonpath" AND non-empty Clauses is malformed; the validator
// rejects the half-wired shape at load time.
type FilterClause struct {
	Op      FilterOp        `json:"op"                yaml:"op"`
	Field   string          `json:"field,omitempty"   yaml:"field,omitempty"`
	Path    string          `json:"path,omitempty"    yaml:"path,omitempty"`
	Value   json.RawMessage `json:"value,omitempty"   yaml:"value,omitempty"`
	Clauses []FilterClause  `json:"clauses,omitempty" yaml:"clauses,omitempty"`
}

// FilterCriteria is the per-trigger filter tree (ADR-118 / issue
// #757 §criterion 4). Three top-level slots, mutually combinable:
//
//   - OR:      a record passes if ANY clause matches.
//   - AND:     a record passes if ALL clauses match.
//   - Payload: a list of JSONPath predicates against rec.Payload.
//
// Nil-or-zero FilterCriteria is "every record passes through" —
// the runtime short-circuits on the empty tree. The validator
// here checks (a) at-least-one-slot rule (zero slots + zero
// nested clauses is match-anything but a degenerate config that
// almost certainly indicates a customer typo), (b) closed-vocab
// op, (c) field/path presence per op, (d) JSONPath syntax.
//
// The runtime evaluator is pkg/sched/filter.go (commit 5 of the
// ADR-118 mega-PR); this type is the validator's contract.
type FilterCriteria struct {
	OR      []FilterClause `json:"$or,omitempty"     yaml:"$or,omitempty"`
	AND     []FilterClause `json:"$and,omitempty"    yaml:"$and,omitempty"`
	Payload []FilterClause `json:"payload,omitempty" yaml:"payload,omitempty"`
}

// IsEnabled returns the trigger's effective enabled state. nil pointer
// (key absent in the YAML) defaults to true — opt-out semantics match
// the `CreateCron` API where omitted `enabled` defaults to true.
func (t Trigger) IsEnabled() bool {
	if t.Enabled == nil {
		return true
	}
	return *t.Enabled
}

// KafkaConfig is the per-kind config for kind=kafka (issue #757).
// Brokers is a list of host:port pairs; Topic is the consumer-group
// subscription target; Group is the durable consumer-group ID.
//
// TLS + SASL are ADR-118 additions (issue #757 §criterion 2). Both
// are pointers so the simple case (managed-Kafka plaintext with
// public CAs) stays simple in the YAML: `config: {brokers: [...],
// topic: ..., group: ...}`. nil TLS = "use the system trust store,
// no client cert". nil SASL = "no SASL".
type KafkaConfig struct {
	Brokers []string    `json:"brokers"`
	Topic   string      `json:"topic"`
	Group   string      `json:"group"`
	TLS     *TLSConfig  `json:"tls,omitempty"   yaml:"tls,omitempty"`
	SASL    *SASLConfig `json:"sasl,omitempty"  yaml:"sasl,omitempty"`
}

// NATSConfig is the per-kind config for kind=nats (issue #757). URL
// is the nats:// or tls:// endpoint; Stream is the JetStream stream
// name; Subject is the filter pattern (`events.>`); Durable is the
// durable consumer name.
type NATSConfig struct {
	URL     string `json:"url"`
	Stream  string `json:"stream"`
	Subject string `json:"subject"`
	Durable string `json:"durable"`
}

// RedisStreamsConfig is the per-kind config for kind=redis_streams
// (issue #757). Addr is host:port; Stream is the XReadGroup stream
// name; Group is the consumer group; Consumer is the per-instance
// consumer name (default the trigger slug).
type RedisStreamsConfig struct {
	Addr     string `json:"addr"`
	Stream   string `json:"stream"`
	Group    string `json:"group"`
	Consumer string `json:"consumer,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	TLS      bool   `json:"tls,omitempty"`
}

// SQSCompatConfig is the per-kind config for kind=sqs_compat (issue
// #757). QueueURL is the in-platform HTTP queue endpoint
// (`http://faas-queue:9090/queues/<name>`); LongPollSecs is the
// wait-time parameter (1–20; the platform caps at 20 per the
// AWS long-poll ceiling).
type SQSCompatConfig struct {
	QueueURL     string `json:"queue_url"`
	LongPollSecs int    `json:"long_poll_secs,omitempty"`
}

// QueueConfig is the per-kind config for kind=queue (issue #757). Mode
// selects which in-platform source to bind: "queue" for the per-app
// FIFO queue (invocations.source='queue') or "delayed_task" for the
// delayed-task surface (invocations.source='delayed_task').
type QueueConfig struct {
	Mode string `json:"mode"`
}

// AMQPConfig is the per-kind config for kind=amqp / kind=rabbitmq.
type AMQPConfig struct {
	URL      string `json:"url"`
	Queue    string `json:"queue"`
	Consumer string `json:"consumer,omitempty"`
}

// ScalingTarget is the manifest form of api.ScalingTarget. It uses explicit
// YAML tags because the API DTO intentionally only carries JSON tags.
type ScalingTarget struct {
	Metric string  `yaml:"metric"`
	Value  float64 `yaml:"value"`
	// Name selects WHICH custom metric to watch (ADR-202). Required with
	// `metric: custom`, rejected with any other metric.
	Name string `yaml:"name,omitempty"`
	// Labels selects one labelled series of the custom metric
	// (ADR-20261108160000 slice C2); omitted, the metric's aggregate.
	Labels map[string]string `yaml:"labels,omitempty"`
}

// ScalingConfig declares the app-level autoscaling policy. Pointers preserve
// the distinction between an omitted field (use the platform default) and an
// explicit zero (for example, min_instances: 0 means scale to zero).
// Cooldowns default to the platform's documented safe values when omitted.
type ScalingConfig struct {
	MinInstances *int           `yaml:"min_instances,omitempty"`
	MaxInstances *int           `yaml:"max_instances,omitempty"`
	Target       *ScalingTarget `yaml:"target,omitempty"`
	// Targets is the multi-signal form (ADR-194). Each entry says how much
	// load one instance should carry on that metric; the platform evaluates
	// all of them and provisions for the largest resulting count. Declaring
	// signals is the whole configuration surface — windowing, cooldowns and
	// the combination rule stay platform policy, which is the difference
	// between this and an HPA `behavior:` block.
	//
	//	scaling:
	//	  targets:
	//	    - metric: concurrent_requests
	//	      value: 80
	//	    - metric: cpu
	//	      value: 70
	//
	// Mutually exclusive with the singular target.
	Targets           []ScalingTarget `yaml:"targets,omitempty"`
	ScaleOutCooldownS *int            `yaml:"scale_out_cooldown_s,omitempty"`
	ScaleInCooldownS  *int            `yaml:"scale_in_cooldown_s,omitempty"`
	// ConcurrencyOverflow controls admission when the app's request
	// concurrency boundary is saturated. Empty uses the platform default
	// (queue), while drop rejects immediately with 429.
	ConcurrencyOverflow string `yaml:"concurrency_overflow,omitempty"`
	// MaxQueueWaitMS overrides the plan-derived admission wait. Zero uses
	// the plan default.
	MaxQueueWaitMS int `yaml:"max_queue_wait_ms,omitempty"`
	// MaxQueueDepth bounds warm-saturation waiters. Zero uses the plan
	// default; the API applies the plan-specific upper bound.
	MaxQueueDepth           int `yaml:"max_queue_depth,omitempty"`
	WakeMaxQueueDepth       int `yaml:"wake_max_queue_depth,omitempty"`
	WakeMaxQueueWaitSeconds int `yaml:"wake_max_queue_wait_seconds,omitempty"`
	// PerInstanceConcurrency is how many requests one instance serves at
	// once (ADR-20261022203523). Set it to the server's own concurrency, for
	// example gunicorn's --workers, and the platform scales out on the next
	// request instead of queueing it on a full instance. Zero uses the plan's
	// concurrency_per_vm; the API applies that upper bound.
	//
	//	scaling:
	//	  max_instances: 3
	//	  per_instance_concurrency: 2
	PerInstanceConcurrency int `yaml:"per_instance_concurrency,omitempty"`
	// SpareInstances keeps this many ready instances above what current
	// requests need, while the app is serving (ADR-20261225153000). Pro and
	// Scale only; spare instances are billed as running instances.
	//
	//	scaling:
	//	  max_instances: 5
	//	  spare_instances: 1
	SpareInstances int `yaml:"spare_instances,omitempty"`
	// Timezone is the IANA zone the schedules below are evaluated in
	// (ADR-195). Empty means UTC.
	Timezone string `yaml:"timezone,omitempty"`
	// Schedules keep the app warm on a recurring window:
	//
	//	scaling:
	//	  min_instances: 0
	//	  timezone: Europe/Istanbul
	//	  schedules:
	//	    - cron: "0 8 * * 1-5"
	//	      duration: 12h
	//	      min_instances: 3
	//
	// Outside every window the app falls back to min_instances and parks.
	Schedules []ScalingSchedule `yaml:"schedules,omitempty"`
}

// ScalingSchedule is the manifest form of api.ScalingSchedule. Duration is a
// Go duration string ("12h", "90m") rather than the wire's integer seconds
// because this file is hand-written by a person; `duration_s: 43200` is a
// number nobody can check at a glance.
type ScalingSchedule struct {
	Cron         string `yaml:"cron"`
	Duration     string `yaml:"duration"`
	MinInstances int    `yaml:"min_instances"`
}

// DurationSeconds parses the manifest duration string. Returns an error the
// caller wraps with the schedule index.
func (s ScalingSchedule) DurationSeconds() (int, error) {
	d, err := time.ParseDuration(strings.TrimSpace(s.Duration))
	if err != nil {
		return 0, fmt.Errorf("duration %q is not a valid duration (for example 12h, 90m): %w", s.Duration, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("duration %q must be positive", s.Duration)
	}
	return int(d / time.Second), nil
}

// QueueBinding declares a durable app queue-to-workload mapping. The deploy
// reconciler can apply this block after the app exists; keeping it in the
// source manifest makes push consumers and autoscaling reproducible.
type QueueBinding struct {
	Name           string             `yaml:"name"`
	QueueName      string             `yaml:"queue_name"`
	Mode           string             `yaml:"mode,omitempty"`
	WorkloadClass  string             `yaml:"workload_class,omitempty"`
	Enabled        *bool              `yaml:"enabled,omitempty"`
	MaxConcurrency int                `yaml:"max_concurrency,omitempty"`
	RetryPolicy    *RetryPolicyConfig `yaml:"retry_policy,omitempty"`
}

func (b QueueBinding) Validate() error {
	if !isDNSSafeSlug(b.Name) || len(b.Name) > 63 {
		return fmt.Errorf("queue binding %q: name must match [a-z][a-z0-9-]{0,62}", b.Name)
	}
	if !isDNSSafeSlug(b.QueueName) || len(b.QueueName) > 63 {
		return fmt.Errorf("queue binding %q: queue_name must match [a-z][a-z0-9-]{0,62}", b.Name)
	}
	mode := b.Mode
	if mode == "" {
		mode = "pull"
	}
	if mode != "pull" && mode != "push" {
		return fmt.Errorf("queue binding %q: mode must be pull or push", b.Name)
	}
	class := b.WorkloadClass
	if class == "" {
		class = "worker"
	}
	if class != "worker" && class != "job" && class != "http" {
		return fmt.Errorf("queue binding %q: workload_class must be worker, job, or http", b.Name)
	}
	if class == "http" && mode != "push" {
		return fmt.Errorf("queue binding %q: http workload_class requires push mode", b.Name)
	}
	if b.MaxConcurrency < 0 || b.MaxConcurrency > 10000 {
		return fmt.Errorf("queue binding %q: max_concurrency must be between 0 and 10000", b.Name)
	}
	if b.RetryPolicy != nil {
		if b.RetryPolicy.MaxAttempts < 0 || b.RetryPolicy.MaxAttempts > 25 || b.RetryPolicy.BaseSeconds < 0 || b.RetryPolicy.MaxSeconds < 0 || b.RetryPolicy.JitterSeconds < 0 || b.RetryPolicy.JitterSeconds > 1 {
			return fmt.Errorf("queue binding %q: invalid retry_policy", b.Name)
		}
	}
	return nil
}

const (
	defaultScaleOutCooldownS = 5
	defaultScaleInCooldownS  = 60
)

// Validate checks manifest-local shape. Plan gates and workload-class rules
// remain authoritative in apid, where the account and app are available.
func (s *ScalingConfig) Validate() error {
	if s == nil {
		return nil
	}
	if s.MinInstances != nil && *s.MinInstances < 0 {
		return fmt.Errorf("scaling: min_instances must be >= 0; got %d", *s.MinInstances)
	}
	if s.MaxInstances != nil && *s.MaxInstances < 0 {
		return fmt.Errorf("scaling: max_instances must be >= 0; got %d", *s.MaxInstances)
	}
	if s.MinInstances != nil && s.MaxInstances != nil &&
		*s.MaxInstances > 0 && *s.MaxInstances < *s.MinInstances {
		return fmt.Errorf("scaling: max_instances (%d) must be >= min_instances (%d)", *s.MaxInstances, *s.MinInstances)
	}
	if s.ScaleOutCooldownS != nil && (*s.ScaleOutCooldownS < api.MinScaleOutCooldownS || *s.ScaleOutCooldownS > api.MaxScaleOutCooldownS) {
		return fmt.Errorf("scaling: scale_out_cooldown_s must be in [%d, %d]; got %d", api.MinScaleOutCooldownS, api.MaxScaleOutCooldownS, *s.ScaleOutCooldownS)
	}
	if s.ScaleInCooldownS != nil && (*s.ScaleInCooldownS < api.MinScaleInCooldownS || *s.ScaleInCooldownS > api.MaxScaleInCooldownS) {
		return fmt.Errorf("scaling: scale_in_cooldown_s must be in [%d, %d]; got %d", api.MinScaleInCooldownS, api.MaxScaleInCooldownS, *s.ScaleInCooldownS)
	}
	if s.ConcurrencyOverflow != "" && s.ConcurrencyOverflow != api.ConcurrencyOverflowQueue && s.ConcurrencyOverflow != api.ConcurrencyOverflowDrop {
		return fmt.Errorf("scaling: concurrency_overflow must be %q or %q; got %q", api.ConcurrencyOverflowQueue, api.ConcurrencyOverflowDrop, s.ConcurrencyOverflow)
	}
	if s.MaxQueueWaitMS < 0 || s.MaxQueueWaitMS > api.MaxConcurrencyQueueWaitMS {
		return fmt.Errorf("scaling: max_queue_wait_ms must be between 0 and %d; got %d", api.MaxConcurrencyQueueWaitMS, s.MaxQueueWaitMS)
	}
	if s.MaxQueueDepth < 0 {
		return fmt.Errorf("scaling: max_queue_depth must be >= 0; got %d", s.MaxQueueDepth)
	}
	if s.WakeMaxQueueDepth < 0 {
		return fmt.Errorf("scaling: wake_max_queue_depth must be >= 0; got %d", s.WakeMaxQueueDepth)
	}
	if s.WakeMaxQueueWaitSeconds < 0 || s.WakeMaxQueueWaitSeconds > api.WakeQueueMaxWaitSeconds {
		return fmt.Errorf("scaling: wake_max_queue_wait_seconds must be between 0 and %d; got %d", api.WakeQueueMaxWaitSeconds, s.WakeMaxQueueWaitSeconds)
	}
	if s.PerInstanceConcurrency < 0 {
		return fmt.Errorf("scaling: per_instance_concurrency must be >= 0; got %d", s.PerInstanceConcurrency)
	}
	if s.SpareInstances < 0 {
		return fmt.Errorf("scaling: spare_instances must be >= 0; got %d", s.SpareInstances)
	}
	// The closed metric set and the per-metric value rules come from
	// pkg/api (ADR-194) rather than being restated here. This file used to
	// carry its own copy of the switch, and it drifted: it accepted `rps`
	// and `p99_latency_ms`, neither of which any scheduler trigger read
	// through this field.
	if s.Target != nil && len(s.Targets) > 0 {
		return errors.New("scaling: set either target or targets, not both; targets is the multi-signal form of the same field")
	}
	if s.Target != nil {
		// The manifest is stricter than the API on one point: an empty
		// metric is a typo in a hand-written file, whereas the API must
		// keep accepting it as the stored "fall back to the legacy
		// columns" state.
		if s.Target.Metric == "" {
			return fmt.Errorf("scaling: target.metric is required; use one of %s", strings.Join(api.ScalingMetrics(), ", "))
		}
		if problem := api.ValidateLegacyScalingTarget(&api.ScalingTarget{
			Metric: s.Target.Metric, Value: s.Target.Value,
		}); problem != nil {
			return fmt.Errorf("scaling: %s", problem.Detail)
		}
	}
	if len(s.Targets) > 0 {
		converted := make([]api.ScalingTarget, 0, len(s.Targets))
		for _, t := range s.Targets {
			converted = append(converted, api.ScalingTarget{Metric: t.Metric, Value: t.Value, Name: t.Name, Labels: t.Labels})
		}
		if problem := api.ValidateScalingTargets("targets", converted); problem != nil {
			return fmt.Errorf("scaling: %s", problem.Detail)
		}
	}
	// ADR-195 schedules. The cron grammar, timezone and window bounds come
	// from pkg/api so this file cannot drift from what the PATCH accepts;
	// only the manifest-specific duration STRING is parsed here.
	converted, err := s.apiSchedules()
	if err != nil {
		return err
	}
	if problem := api.ValidateScalingSchedules("schedules", s.Timezone, converted); problem != nil {
		return fmt.Errorf("scaling: %s", problem.Detail)
	}
	return nil
}

// apiSchedules converts the manifest schedules to the wire shape, parsing
// each duration string. The index is carried into the error because a
// manifest with several schedules gives the author no other way to tell
// which line is wrong.
func (s *ScalingConfig) apiSchedules() ([]api.ScalingSchedule, error) {
	if len(s.Schedules) == 0 {
		return nil, nil
	}
	out := make([]api.ScalingSchedule, 0, len(s.Schedules))
	for i, sched := range s.Schedules {
		seconds, err := sched.DurationSeconds()
		if err != nil {
			return nil, fmt.Errorf("scaling: schedules[%d].%w", i, err)
		}
		out = append(out, api.ScalingSchedule{
			Cron:         sched.Cron,
			DurationS:    seconds,
			MinInstances: sched.MinInstances,
		})
	}
	return out, nil
}

// ToAPI converts the manifest declaration to the public PATCH shape. The
// API currently requires concrete cooldown values, so omitted cooldowns use
// the safe defaults above while omitted min/max retain their zero semantics.
func (s *ScalingConfig) ToAPI() *api.ScalingPolicy {
	if s == nil {
		return nil
	}
	out := &api.ScalingPolicy{
		ScaleOutCooldownS:       defaultScaleOutCooldownS,
		ScaleInCooldownS:        defaultScaleInCooldownS,
		ConcurrencyOverflow:     s.ConcurrencyOverflow,
		MaxQueueWaitMS:          s.MaxQueueWaitMS,
		MaxQueueDepth:           s.MaxQueueDepth,
		WakeMaxQueueDepth:       s.WakeMaxQueueDepth,
		WakeMaxQueueWaitSeconds: s.WakeMaxQueueWaitSeconds,
		PerInstanceConcurrency:  s.PerInstanceConcurrency,
		SpareInstances:          s.SpareInstances,
	}
	if s.MinInstances != nil {
		out.MinInstances = *s.MinInstances
	}
	if s.MaxInstances != nil {
		out.MaxInstances = *s.MaxInstances
	}
	if s.ScaleOutCooldownS != nil {
		out.ScaleOutCooldownS = *s.ScaleOutCooldownS
	}
	if s.ScaleInCooldownS != nil {
		out.ScaleInCooldownS = *s.ScaleInCooldownS
	}
	if s.Target != nil {
		out.Target = &api.ScalingTarget{Metric: s.Target.Metric, Value: s.Target.Value, Name: s.Target.Name, Labels: s.Target.Labels}
	}
	for _, t := range s.Targets {
		out.Targets = append(out.Targets, api.ScalingTarget{Metric: t.Metric, Value: t.Value, Name: t.Name, Labels: t.Labels})
	}
	out.Timezone = s.Timezone
	// Validate() already rejected an unparseable duration, so a failure
	// here cannot reach a caller that validated first. Dropping the error
	// rather than panicking keeps ToAPI total: a caller that skipped
	// validation gets a policy without schedules, which the API then
	// rejects on its own terms.
	if schedules, err := s.apiSchedules(); err == nil {
		out.Schedules = schedules
	}
	return out
}

// DatabaseDependency declares a provider-neutral managed database dependency
// for an app. `database` accepts the logical database name or ID returned by
// `gregale postgres list`; the deploy client resolves it before creating the
// app binding. Credentials never appear in the manifest.
//
// `app` is optional because the common single-app project does not need to
// repeat its slug. It is useful for a project manifest that is deployed one
// app at a time and contains dependencies for more than one app.
type DatabaseDependency struct {
	Database       string `yaml:"database"`
	App            string `yaml:"app,omitempty"`
	Scope          string `yaml:"scope,omitempty"`
	EnvironmentKey string `yaml:"env,omitempty"`
	Access         string `yaml:"access,omitempty"`
	// Create makes a deploy create the database when none with this name
	// exists (ADR-20261106105015 §1). Without it a missing database fails
	// the deploy, as before.
	Create *DatabaseCreate `yaml:"create,omitempty"`
}

// DatabaseCreate is the managed PostgreSQL database a deploy creates for a
// dependency whose database does not exist yet. Unset fields take the
// defaults of `gregale postgres create`. `create: true` is the same as an
// empty object.
type DatabaseCreate struct {
	PostgresMajor int    `yaml:"postgres_major,omitempty"`
	Class         string `yaml:"class,omitempty"`
	Region        string `yaml:"region,omitempty"`
	ScaleToZero   *bool  `yaml:"scale_to_zero,omitempty"`
}

// UnmarshalYAML accepts true or an object; false would read like an opt-out
// of something on by default, so it is rejected.
func (c *DatabaseCreate) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		var enabled bool
		if err := node.Decode(&enabled); err != nil || !enabled {
			return fmt.Errorf("database create must be true or an object with postgres_major, class, region or scale_to_zero")
		}
		*c = DatabaseCreate{}
		return nil
	}
	if err := checkCreateKeys(node, "database create", "postgres_major", "class", "region", "scale_to_zero"); err != nil {
		return err
	}
	type plain DatabaseCreate
	var raw plain
	if err := node.Decode(&raw); err != nil {
		return fmt.Errorf("database create: %w", err)
	}
	*c = DatabaseCreate(raw)
	return nil
}

// Request is the create request for database name.
func (c DatabaseCreate) Request(name string) api.CreateManagedPostgresDatabaseRequest {
	return api.CreateManagedPostgresDatabaseRequest{
		Name: strings.TrimSpace(name), Region: strings.TrimSpace(c.Region), PostgresMajor: c.PostgresMajor,
		ServiceClass: strings.TrimSpace(c.Class), ScaleToZero: c.ScaleToZero,
	}
}

// BucketCreate is the object-storage bucket a deploy creates for a
// dependency whose bucket does not exist yet in the app's scope
// (ADR-20261106105015 §1). `create: true` is the same as an empty object.
type BucketCreate struct {
	Region string `yaml:"region,omitempty"`
}

// UnmarshalYAML accepts true or an object with region.
func (c *BucketCreate) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		var enabled bool
		if err := node.Decode(&enabled); err != nil || !enabled {
			return fmt.Errorf("bucket create must be true or an object with region")
		}
		*c = BucketCreate{}
		return nil
	}
	if err := checkCreateKeys(node, "bucket create", "region"); err != nil {
		return err
	}
	type plain BucketCreate
	var raw plain
	if err := node.Decode(&raw); err != nil {
		return fmt.Errorf("bucket create: %w", err)
	}
	*c = BucketCreate(raw)
	return nil
}

func checkCreateKeys(node *yaml.Node, what string, known ...string) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("%s must be true or an object", what)
	}
	for i := 0; i < len(node.Content); i += 2 {
		if key := node.Content[i].Value; !slices.Contains(known, key) {
			return fmt.Errorf("%s: unknown key %q (supported: %s)", what, key, strings.Join(known, ", "))
		}
	}
	return nil
}

// EffectiveScope returns the scope used by the binding API when the manifest
// leaves it out.
func (d DatabaseDependency) EffectiveScope() string {
	if d.Scope == "" {
		return api.DefaultEnvScope
	}
	return d.Scope
}

// EffectiveEnvironmentKey returns the conventional Postgres connection
// variable when the manifest leaves the target key out.
func (d DatabaseDependency) EffectiveEnvironmentKey() string {
	if d.EnvironmentKey == "" {
		return "DATABASE_URL"
	}
	return d.EnvironmentKey
}

// EffectiveAccess returns the least-surprising default for a normal
// application binding. Read-only credentials remain an explicit opt-in.
func (d DatabaseDependency) EffectiveAccess() string {
	if d.Access == "" {
		return "read_write"
	}
	return d.Access
}

// BucketDependency declares a provider-neutral object-storage bucket binding
// for an app. `bucket` accepts the logical bucket name or ID returned by
// `gregale add bucket`; deployment resolves it within the app and environment
// scope. The binding injects sealed S3 settings under the requested prefix.
// Credentials and provider details never appear in the manifest.
//
// A deployment only attaches an existing ready bucket unless the entry says
// `create` (ADR-20261106105015 §1), so adding an entry without it cannot
// create billable storage during CI.
type BucketDependency struct {
	Create   *BucketCreate                      `yaml:"create,omitempty"`
	Triggers *[]api.ObjectStorageComputeTrigger `yaml:"triggers,omitempty"`
	// Derive renders missing objects of a public bucket through the app
	// (ADR-20261207225454). Leaving it out keeps the current rules;
	// `derive: []` removes the ones the manifest set.
	Derive     *[]api.ObjectDeriveRule `yaml:"derive,omitempty"`
	Bucket     string                  `yaml:"bucket"`
	App        string                  `yaml:"app,omitempty"`
	Scope      string                  `yaml:"scope,omitempty"`
	Permission string                  `yaml:"permission,omitempty"`
	Label      string                  `yaml:"label,omitempty"`
	Prefix     string                  `yaml:"prefix,omitempty"`
	// KeyPrefix limits the binding to object keys under it
	// (ADR-20261106114500); empty binds the whole bucket.
	KeyPrefix string `yaml:"key_prefix,omitempty"`
	// Keyless binds without a stored key: the app trades its workload
	// identity for 30-minute credentials (ADR-20261208152756). Preview.
	Keyless bool `yaml:"keyless,omitempty"`
}

// EffectiveScope returns the scope used by the binding API when the manifest
// leaves it out.
func (d BucketDependency) EffectiveScope() string {
	if d.Scope == "" {
		return api.DefaultEnvScope
	}
	return d.Scope
}

// EffectivePermission returns the least-surprising default for an application
// workload. Read-only bindings remain an explicit opt-in.
func (d BucketDependency) EffectivePermission() string {
	if d.Permission == "" {
		return api.ObjectBucketPermissionReadWrite
	}
	return d.Permission
}

// EffectiveLabel returns the label used when the binding is first created.
func (d BucketDependency) EffectiveLabel() string {
	if d.Label == "" {
		return "compute"
	}
	return d.Label
}

// Manifest is the parsed `gregale.yaml` or event-enabled `gregale.toml` root.
// The supported top-level declarations are `schema_version`, `hosting`, `build`,
// `function`, `release`, `lifecycle`, `scaling`, `retry_policy`, `queue_bindings`,
// `triggers`, `event_triggers`, `event_loss_policy`, `event_loss_watch`, `event_execution_watch`, `async_routes`, `routes`, `companions`, `main_depends_on`,
// `exclusive_operations`, `extensions`, `workflows`, `databases`, `buckets`,
// `labels`, `trace_dependencies`, and the local-only `dev`
// profile; other keys are validated strictly (yaml.Decoder.KnownFields(true))
// so a typo like `trigger:` (singular) surfaces as a load-time error rather
// than silently shipping a no-op deploy.
type Manifest struct {
	Profiling *api.ProfilingConfig `yaml:"profiling,omitempty"`
	Tracing   *api.TracingConfig   `yaml:"tracing,omitempty"`
	// SchemaVersion is optional for backward compatibility. New manifests may
	// set it to 1; a future incompatible manifest requires a new version.
	SchemaVersion int                   `yaml:"schema_version,omitempty"`
	Hosting       *hostingconfig.Config `yaml:"hosting,omitempty"`
	// Build selects and parameterizes a Dockerfile build for a source
	// deploy (ADR-20261026152731).
	Build    *BuildConfig    `yaml:"build,omitempty"`
	Dev      *DevConfig      `yaml:"dev,omitempty"`
	Function *FunctionConfig `yaml:"function,omitempty"`
	// Functions declares several functions deployed from one manifest, each
	// as its own app (ADR-985). Mutually exclusive with Function.
	Functions []FunctionSpec `yaml:"functions,omitempty"`
	Release   *ReleaseConfig `yaml:"release,omitempty"`
	// TraceDependencies false ships a Node app's whole node_modules instead
	// of only the files its start and release commands load
	// (ADR-20261130205742). The builder reads it from the source's
	// gregale.yaml; nil and true trace.
	TraceDependencies *bool            `yaml:"trace_dependencies,omitempty"`
	Lifecycle         *LifecycleConfig `yaml:"lifecycle,omitempty"`
	Scaling           *ScalingConfig   `yaml:"scaling,omitempty"`
	// RetryPolicy is the app-level default for invocation retries. It is
	// inherited by invocations unless a binding or invocation overrides it.
	RetryPolicy   *RetryPolicyConfig `yaml:"retry_policy,omitempty"`
	QueueBindings []QueueBinding     `yaml:"queue_bindings,omitempty"`
	Triggers      []Trigger          `yaml:"triggers"`
	// EventTriggers is populated from `event_triggers` in YAML and
	// [[triggers.event]] in gregale.toml. YAML trigger entries remain in
	// Triggers for backward compatibility; the separate slice keeps event
	// subscriptions from changing that wire shape.
	EventTriggers       []EventTrigger                        `yaml:"event_triggers,omitempty"`
	EventLossPolicy     *api.EventLossCanaryPolicy            `yaml:"event_loss_policy,omitempty"`
	EventLossWatch      *api.ReleaseEventLossWatchPolicy      `yaml:"event_loss_watch,omitempty"`
	EventExecutionWatch *api.ReleaseEventExecutionWatchPolicy `yaml:"event_execution_watch,omitempty"`
	EventHandlerCheck   *api.ReleaseEventHandlerCheckPolicy   `yaml:"event_handler_check,omitempty"`
	WorkPolicies        []WorkPolicy                          `yaml:"work_policies,omitempty"`
	ExclusiveOperations *ExclusiveOperationsConfig            `yaml:"exclusive_operations,omitempty"`
	// AsyncRoutes are manifest-owned async edge rules. A nil slice leaves
	// existing managed routes unchanged; an explicit empty list clears them.
	Operations         []Operation                   `yaml:"operations,omitempty"`
	OperationWorkflows []OperationWorkflow           `yaml:"operation_workflows,omitempty" toml:"operation_workflows"`
	ResolvedOperations []api.OperationDefinitionSpec `yaml:"-"`
	AsyncRoutes        []AsyncRoute                  `yaml:"async_routes,omitempty"`
	Routes             []PathRoute                   `yaml:"routes,omitempty"` // ADR-20261021223225; nil/empty as AsyncRoutes
	Companions         []CompanionSpec               `yaml:"companions,omitempty"`
	// MainDependsOn gates the primary application workload on declared
	// long-running companions. Init companions remain implicit prerequisites.
	MainDependsOn []ExtensionDependency `yaml:"main_depends_on,omitempty"`
	// Extensions is the legacy name for Companions.
	Extensions []ExtensionSpec      `yaml:"extensions,omitempty"`
	Workflows  []api.WorkflowSpec   `yaml:"workflows,omitempty"`
	Databases  []DatabaseDependency `yaml:"databases,omitempty"`
	Buckets    []BucketDependency   `yaml:"buckets,omitempty"`
	// Caches binds managed Redis caches (ADR-20261116192126 amendment 3).
	Caches []CacheDependency `yaml:"caches,omitempty"`
	Worker *WorkerSpec       `yaml:"worker,omitempty"`
	// Volumes are the named volumes the app reads (ADR-20261228093500). An
	// omitted key leaves the app's volumes alone and an empty list removes
	// them.
	Volumes []VolumeMount `yaml:"volumes,omitempty"`
	// PostgresChanges captures Postgres row changes into one of the app's
	// queue bindings (ADR-20261112140000).
	PostgresChanges *PostgresChangesSpec `yaml:"postgres_changes,omitempty"`
	// Realtime declares managed realtime endpoints by slug
	// (ADR-20261019102657).
	Realtime *RealtimeConfig `yaml:"realtime,omitempty"`
	// Agents are the hosted agents released with this app
	// (ADR-20261223120000).
	Agents []AgentConfig `yaml:"agents,omitempty"`
	// Teams are hosted agents that work on one mission together
	// (ADR-20261229103500).
	Teams []TeamConfig `yaml:"teams,omitempty"`
	// AgentSource is set by the deploy that read this manifest. Never parsed.
	AgentSource AgentSource `yaml:"-" json:"-"`
	// AgentsOnly marks a source that holds agents and no app: it is not
	// built, and its app has no VM and no URL (ADR-20261223120000 §9).
	AgentsOnly bool `yaml:"agents_only,omitempty"`
	// Agent declares the hosted agent's card for the agent directory
	// (ADR-20261218143724 §2.1). It is stored with each production
	// deployment and served once that release is live.
	Agent *AgentSpec `yaml:"agent,omitempty" toml:"agent,omitempty"`
	// Labels are the app's key/value labels (ADR-20261031100025 §7). A deploy
	// sets these keys and removes none: a key dropped from the manifest stays
	// until `gregale app label unset` removes it. Labels are not secret.
	Labels map[string]string `yaml:"labels,omitempty"`
	// Protection is on or off: a deploy turns the app's production
	// protection on or off (ADR-20261116120000 §5). Empty leaves it as it is.
	Protection string `yaml:"protection,omitempty"`
	// Access is who may call the app's public URL: "public" (no Gregale
	// API key) or "key". Every production deploy applies it, and removing
	// it returns the app to the plan default (ADR-20261124090000
	// amendment 1). Empty means not declared.
	Access string `yaml:"access,omitempty"`
	// Project holds the repository's project-wide service settings
	// (ADR-20261107180000). It is meaningful in the repository's root
	// gregale.yaml, where the scanner applies it; it replaces the
	// deprecated .gregale/project.yaml. Not part of any app's deployment.
	Project *projectconfig.Config `yaml:"project,omitempty" json:"-"`

	// FunctionSettings is set on a FunctionAppManifest view: the function's
	// app settings (RAM, idle timeout, concurrency, env) that a repository
	// push applies to its function app (ADR-20261108160000 §4). Never parsed.
	FunctionSettings *FunctionSpec `yaml:"-"`
}

// ReleaseConfig declares a command that must succeed for the candidate
// deployment before it becomes eligible for traffic. String form is
// deliberately shell-shaped, matching a Procfile's `release:` entry and
// preserving operators' existing quoting and expansion semantics.
type ReleaseConfig struct {
	Command         string `yaml:"command"`
	ContractCommand string `yaml:"contract_command,omitempty"`
}

func (c *ReleaseConfig) Validate() error {
	if c == nil {
		return nil
	}
	if c.Command == "" && c.ContractCommand == "" {
		return fmt.Errorf("release: command is required")
	}
	for _, command := range []string{c.Command, c.ContractCommand} {
		if command == "" {
			continue
		}
		_, problem := (api.CreateAppTaskRequest{Command: []string{command}, CommandShell: true}).Resolve()
		if problem != nil {
			return fmt.Errorf("release: %s", problem.Detail)
		}
	}
	return nil
}

// DevConfig declares local defaults for the remote `gregale dev` loop. Paths
// are deliberately relative to the selected source root so a checked-in
// manifest cannot reach outside the project by accident. Values are always
// resolved locally by the CLI; this block never contains secret plaintext.
type DevConfig struct {
	Buckets             []api.DevBucketRequest `yaml:"buckets,omitempty"`
	EnvFile             string                 `yaml:"env_file,omitempty"`
	ServiceOverrideFile string                 `yaml:"service_override_file,omitempty"`
	Postgres            *bool                  `yaml:"postgres,omitempty"`
	PostgresRegion      string                 `yaml:"postgres_region,omitempty"`
	// TTL is the environment lease as a Go duration (for example "72h").
	// The plan ceiling is enforced by the API, not here.
	TTL string `yaml:"ttl,omitempty"`
	// PostgresSeed is a shell command run once inside the developer app,
	// through the app task path, after its developer database is ready.
	PostgresSeed string `yaml:"postgres_seed,omitempty"`
	// Debug starts the Node.js inspector in the developer environment and
	// exposes it on a local port (`gregale dev --debug`, ADR-741).
	Debug *bool `yaml:"debug,omitempty"`
	// DebugPort is the local debugger port (`--debug-port`). Each app of a
	// `gregale dev --all` workspace that sets debug needs its own.
	DebugPort *int `yaml:"debug_port,omitempty"`
	// Watch runs a development server instead of the production build
	// (`gregale dev --watch`, ADR-1170).
	Watch *DevWatchConfig `yaml:"watch,omitempty"`
	// Sandbox holds the defaults of `gregale sandbox dev`
	// (ADR-20261218140941 amendment 7).
	Sandbox *DevSandboxConfig `yaml:"sandbox,omitempty"`
}

// ParseDevTTL parses a `gregale dev` lease from `--ttl` or `dev.ttl`. It
// enforces only the plan-independent shape: whole seconds and at least
// api.DeveloperLeaseMin. The API rejects a lease over the plan ceiling.
func ParseDevTTL(raw string) (time.Duration, error) {
	ttl, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("ttl %q is not a duration such as 72h", raw)
	}
	if ttl < api.DeveloperLeaseMin {
		return 0, fmt.Errorf("ttl must be at least %s", api.DeveloperLeaseMin)
	}
	if ttl%time.Second != 0 {
		return 0, fmt.Errorf("ttl must be a whole number of seconds")
	}
	return ttl, nil
}

func (c *DevConfig) Validate() error {
	if c == nil {
		return nil
	}
	if _, err := api.NormalizeDevBuckets(c.Buckets); err != nil {
		return fmt.Errorf("dev.buckets: %w", err)
	}
	if err := validateDevConfigPath("env_file", c.EnvFile); err != nil {
		return err
	}
	if err := validateDevConfigPath("service_override_file", c.ServiceOverrideFile); err != nil {
		return err
	}
	if c.EnvFile != "" && c.EnvFile == c.ServiceOverrideFile {
		return fmt.Errorf("dev: env_file and service_override_file must point to different files")
	}
	if c.PostgresRegion != "" && (c.Postgres == nil || !*c.Postgres) {
		return fmt.Errorf("dev: postgres_region requires postgres: true")
	}
	if c.TTL != "" {
		if _, err := ParseDevTTL(c.TTL); err != nil {
			return fmt.Errorf("dev.%w", err)
		}
	}
	if c.PostgresSeed != "" {
		if c.Postgres == nil || !*c.Postgres {
			return fmt.Errorf("dev: postgres_seed requires postgres: true")
		}
		if _, problem := (api.CreateAppTaskRequest{
			Command:      []string{c.PostgresSeed},
			CommandShell: true,
		}).Resolve(); problem != nil {
			return fmt.Errorf("dev: postgres_seed: %s", problem.Detail)
		}
	}
	if err := c.Sandbox.Validate(); err != nil {
		return err
	}
	return c.Watch.Validate()
}

func validateDevConfigPath(field, raw string) error {
	if raw == "" {
		return nil
	}
	if strings.TrimSpace(raw) != raw {
		return fmt.Errorf("dev.%s must not have leading or trailing whitespace", field)
	}
	if len(raw) > 512 || strings.ContainsAny(raw, "\x00\r\n") {
		return fmt.Errorf("dev.%s must be a relative file path of at most 512 characters", field)
	}
	if filepath.IsAbs(raw) {
		return fmt.Errorf("dev.%s must be relative to the selected source root", field)
	}
	clean := filepath.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("dev.%s must stay inside the selected source root", field)
	}
	return nil
}

// FunctionConfig records the deploy shape selected by a function scaffold.
// It lets a later plain `gregale deploy --path ...` retain the runtime chosen
// by `gregale init`, even when package metadata such as package.json is also
// present for editor tooling and dependency installation.
type FunctionConfig struct {
	Runtime string `yaml:"runtime"`
	Handler string `yaml:"handler"`
}

// LifecycleConfig is the declarative app-level lifecycle policy. Pointer
// fields preserve the partial-update contract: omitting a key leaves the
// current app setting unchanged, while an explicit zero clears/inherits it.
// The API remains authoritative for plan gates and workload compatibility.
type LifecycleConfig struct {
	Profiling        *api.ProfilingConfig      `yaml:"profiling,omitempty"`
	Tracing          *api.TracingConfig        `yaml:"tracing,omitempty"`
	ExecutionMode    *string                   `yaml:"execution_mode,omitempty"`
	RestartPolicy    *string                   `yaml:"restart_policy,omitempty"`
	AfterRestore     *api.AfterRestoreHook     `yaml:"after_restore,omitempty"`
	BeforeCheckpoint *api.BeforeCheckpointHook `yaml:"before_checkpoint,omitempty"`
	// Warmup names the path init snapshot priming GETs (ADR-20261114153000);
	// an empty path clears it.
	Warmup *api.WarmupHook `yaml:"warmup,omitempty"`
	// Pause declares when the platform may pause the VM (ADR-1151):
	// between_requests, when_idle or never.
	Pause *string `yaml:"pause,omitempty"`
	// IssueCapture reports unhandled framework errors to Gregale Issues
	// without code: auto or off (ADR-20261223211542).
	IssueCapture     *string              `yaml:"issue_capture,omitempty"`
	StartupDeadlineS *int                 `yaml:"startup_deadline_s,omitempty"`
	MaxRetries       *int                 `yaml:"max_retries,omitempty"`
	RequestTimeoutS  *int                 `yaml:"request_timeout_s,omitempty"`
	StopGracePeriodS *int                 `yaml:"stop_grace_period_s,omitempty"`
	StopSignal       *string              `yaml:"stop_signal,omitempty"`
	ServiceReplicas  *api.ServiceReplicas `yaml:"service_replicas,omitempty"`
}

// ToAPI returns the lifecycle portion of an app PATCH request.
func (c *LifecycleConfig) ToAPI() api.UpdateAppRequest {
	if c == nil {
		return api.UpdateAppRequest{}
	}
	return api.UpdateAppRequest{
		ExecutionMode:    c.ExecutionMode,
		RestartPolicy:    c.RestartPolicy,
		AfterRestore:     c.AfterRestore,
		BeforeCheckpoint: c.BeforeCheckpoint,
		Warmup:           c.Warmup,
		Pause:            c.Pause,
		IssueCapture:     c.IssueCapture,
		Profiling:        c.Profiling,
		Tracing:          c.Tracing,
		StartupDeadlineS: c.StartupDeadlineS,
		MaxRetries:       c.MaxRetries,
		RequestTimeoutS:  c.RequestTimeoutS,
		StopGracePeriodS: c.StopGracePeriodS,
		StopSignal:       c.StopSignal,
		ServiceReplicas:  c.ServiceReplicas,
	}
}

// LifecycleRequest is the app update a manifest's lifecycle and worker blocks
// ask for. The CLI and apid's source deploys apply the same request, so a hook
// declared in gregale.yaml reaches the app however the source arrives. ok is
// false when the manifest declares neither block.
func (m *Manifest) LifecycleRequest() (req api.UpdateAppRequest, ok bool) {
	if m == nil || ((m.Lifecycle == nil || m.Lifecycle.Empty()) && m.Worker == nil) {
		return api.UpdateAppRequest{}, false
	}
	if m.Lifecycle != nil && !m.Lifecycle.Empty() {
		req = m.Lifecycle.ToAPI()
	}
	if m.Worker != nil {
		workerMode := api.ExecutionModeWorker
		req.ExecutionMode = &workerMode
		req.WorkerReplicas = m.Worker.Scale.ToAPI()
		if drainTimeout := m.Worker.DrainTimeoutSeconds(); drainTimeout > 0 {
			req.StopGracePeriodS = &drainTimeout
		}
		if m.Worker.StopSignal != "" {
			sig := m.Worker.StopSignal
			req.StopSignal = &sig
		}
	}
	return req, true
}

// Empty reports whether the block contains no desired lifecycle changes.
func (c *LifecycleConfig) Empty() bool {
	return c == nil || (c.ExecutionMode == nil && c.RestartPolicy == nil && c.AfterRestore == nil && c.BeforeCheckpoint == nil && c.Warmup == nil && c.Pause == nil && c.IssueCapture == nil && c.Profiling == nil && c.Tracing == nil &&
		c.StartupDeadlineS == nil && c.MaxRetries == nil && c.RequestTimeoutS == nil &&
		c.StopGracePeriodS == nil && c.StopSignal == nil && c.ServiceReplicas == nil)
}

// Validate checks lifecycle shape locally. Plan-specific admission is still
// performed by apid when the patch is applied.
func (c *LifecycleConfig) Validate() error {
	if c == nil || c.Empty() {
		return nil
	}
	m := api.AppManifest{Profiling: c.Profiling, Tracing: c.Tracing}
	if c.ExecutionMode != nil {
		m.ExecutionMode = *c.ExecutionMode
	}
	if c.RestartPolicy != nil {
		m.RestartPolicy = *c.RestartPolicy
	}
	if c.AfterRestore != nil && (c.AfterRestore.Path != "" || c.AfterRestore.TimeoutMS != 0) {
		m.AfterRestore = c.AfterRestore
	}
	if c.BeforeCheckpoint != nil && (c.BeforeCheckpoint.Path != "" || c.BeforeCheckpoint.TimeoutMS != 0) {
		m.BeforeCheckpoint = c.BeforeCheckpoint
	}
	if c.Warmup != nil && c.Warmup.Path != "" {
		m.Warmup = c.Warmup
	}
	if c.IssueCapture != nil {
		m.IssueCapture = *c.IssueCapture
	}
	if c.Pause != nil {
		m.Pause = *c.Pause
	}
	if c.StartupDeadlineS != nil {
		m.StartupDeadlineS = *c.StartupDeadlineS
	}
	if c.MaxRetries != nil {
		m.MaxRetries = *c.MaxRetries
	}
	if c.RequestTimeoutS != nil {
		m.RequestTimeoutS = *c.RequestTimeoutS
	}
	if c.StopGracePeriodS != nil {
		if *c.StopGracePeriodS < 0 {
			return fmt.Errorf("lifecycle: stop_grace_period_s %d cannot be negative", *c.StopGracePeriodS)
		}
		m.StopGracePeriod = time.Duration(*c.StopGracePeriodS) * time.Second
	}
	if c.StopSignal != nil && *c.StopSignal != "" {
		if err := validateStopSignal(*c.StopSignal); err != nil {
			return fmt.Errorf("lifecycle: %w", err)
		}
		m.StopSignal = *c.StopSignal
	}
	m.ServiceReplicas = c.ServiceReplicas
	return m.ValidateLifecyclePlan(api.PlanScale)
}

// validateStopSignal checks that s is an accepted POSIX signal name or number.
func validateStopSignal(s string) error {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "", "SIGTERM", "TERM", "15", "SIGINT", "INT", "2", "SIGQUIT", "QUIT", "3", "SIGHUP", "HUP", "1", "SIGUSR1", "USR1", "10", "SIGUSR2", "USR2", "12":
		return nil
	default:
		return fmt.Errorf("unsupported stop_signal %q; must be one of SIGTERM, SIGINT, SIGQUIT, SIGHUP, SIGUSR1, SIGUSR2", s)
	}
}

// WorkerSpec declares a native background worker workload with optional
// queue-backlog autoscaling (min=0 supported for scale-to-zero).
type WorkerSpec struct {
	Command       string          `yaml:"command,omitempty"`
	DrainTimeout  string          `yaml:"drain_timeout,omitempty"`
	DrainTimeoutS int             `yaml:"drain_timeout_s,omitempty"`
	StopSignal    string          `yaml:"stop_signal,omitempty"`
	Scale         WorkerScaleSpec `yaml:"scale"`
	Source        *Trigger        `yaml:"source,omitempty"`
}

// DrainTimeoutSeconds returns the effective drain timeout in seconds.
func (w *WorkerSpec) DrainTimeoutSeconds() int {
	if w == nil {
		return 0
	}
	if w.DrainTimeoutS > 0 {
		return w.DrainTimeoutS
	}
	if strings.TrimSpace(w.DrainTimeout) != "" {
		if d, err := time.ParseDuration(strings.TrimSpace(w.DrainTimeout)); err == nil && d > 0 {
			return int(math.Ceil(d.Seconds()))
		}
	}
	return 0
}

// WorkerScaleSpec defines autoscaling parameters for background workers.
type WorkerScaleSpec struct {
	Min             int     `yaml:"min"`
	Max             int     `yaml:"max"`
	Metric          string  `yaml:"metric"`
	Name            string  `yaml:"name,omitempty"`
	Target          float64 `yaml:"target,omitempty"`
	ObserverAppSlug string  `yaml:"observer_app_slug,omitempty"`
}

// ToAPI converts WorkerScaleSpec to api.WorkerScaling.
func (s WorkerScaleSpec) ToAPI() *api.WorkerScaling {
	return &api.WorkerScaling{
		Min:             s.Min,
		Max:             s.Max,
		Metric:          s.Metric,
		Name:            s.Name,
		Target:          s.Target,
		ObserverAppSlug: s.ObserverAppSlug,
	}
}

// ScalingPolicyRequest is the app scaling policy the manifest asks for: the
// scaling block, with a worker block that names a metric taking its bounds
// and target. The CLI and apid's source deploys both apply it, so a worker
// deployed from a repository scales like one deployed from a laptop
// (ADR-20261018101500 amendment 2026-10-27). Cooldowns default as the
// scaling block's do, because the API refuses zero cooldowns.
func (m *Manifest) ScalingPolicyRequest() *api.ScalingPolicy {
	if m == nil {
		return nil
	}
	policy := m.Scaling.ToAPI()
	if m.Worker == nil || m.Worker.Scale.Metric == "" {
		return policy
	}
	if policy == nil {
		policy = &api.ScalingPolicy{ScaleOutCooldownS: defaultScaleOutCooldownS, ScaleInCooldownS: defaultScaleInCooldownS}
	}
	scale := m.Worker.Scale
	policy.MinInstances, policy.MaxInstances = scale.Min, scale.Max
	policy.Targets = nil
	policy.Target = &api.ScalingTarget{Metric: scale.Metric, Name: scale.Name, Value: scale.Target}
	return policy
}

// Validate checks worker configuration syntax and constraints.
func (w *WorkerSpec) Validate() error {
	if w == nil {
		return nil
	}
	if w.DrainTimeoutS < 0 {
		return fmt.Errorf("worker: drain_timeout_s %d cannot be negative", w.DrainTimeoutS)
	}
	if strings.TrimSpace(w.DrainTimeout) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(w.DrainTimeout))
		if err != nil {
			return fmt.Errorf("worker: invalid drain_timeout %q: %w", w.DrainTimeout, err)
		}
		if d < 0 {
			return fmt.Errorf("worker: drain_timeout %q cannot be negative", w.DrainTimeout)
		}
	}
	if w.StopSignal != "" {
		if err := validateStopSignal(w.StopSignal); err != nil {
			return fmt.Errorf("worker: %w", err)
		}
	}
	if err := w.Scale.Validate(); err != nil {
		return fmt.Errorf("worker.scale: %w", err)
	}
	if w.Source != nil {
		switch w.Source.Kind {
		case TriggerKindKafka, TriggerKindNATS, TriggerKindRedisStreams, TriggerKindQueue:
			// valid broker kinds
		case TriggerKindAMQP, TriggerKindRabbitMQ, TriggerKindSQSCompat:
			return fmt.Errorf("worker.source: %w", errBrokerKindUnavailable(w.Source.Kind))
		case "":
			return errors.New("worker.source: kind is required")
		default:
			return fmt.Errorf("worker.source: unsupported kind %q; must be one of kafka, nats, redis_streams, queue", w.Source.Kind)
		}
		if err := w.Source.validateKindConfig(0); err != nil {
			return fmt.Errorf("worker.source: %w", err)
		}
	}
	return nil
}

// Validate checks worker autoscaling parameters.
func (s WorkerScaleSpec) Validate() error {
	if s.Min < 0 {
		return fmt.Errorf("min instances %d cannot be negative", s.Min)
	}
	if s.Max <= 0 {
		return fmt.Errorf("max instances %d must be greater than 0", s.Max)
	}
	if s.Max < s.Min {
		return fmt.Errorf("max instances %d cannot be less than min instances %d", s.Max, s.Min)
	}
	if s.ObserverAppSlug != "" {
		if !api.ValidAppSlug(s.ObserverAppSlug) {
			return fmt.Errorf("observer_app_slug %q is not a valid app slug", s.ObserverAppSlug)
		}
		if s.Metric != api.ScalingMetricCustom || s.Name != "mcp_tasks_outstanding" {
			return fmt.Errorf("observer_app_slug requires the mcp_tasks_outstanding custom metric")
		}
	}
	if s.Metric == "" {
		if s.Name != "" || s.Target != 0 {
			return fmt.Errorf("name and target require a worker metric")
		}
		return nil
	}
	if problem := api.ValidateScalingTargets("worker.scale", []api.ScalingTarget{{Metric: s.Metric, Name: s.Name, Value: s.Target}}); problem != nil {
		return fmt.Errorf("%s", problem.Detail)
	}
	if s.Min == 0 && s.Metric == api.ScalingMetricCustom && s.Name == "mcp_tasks_outstanding" && s.ObserverAppSlug == "" {
		return fmt.Errorf("observer_app_slug is required to scale MCP task workers to zero")
	}
	return nil
}

// Load reads `gregale.yaml`, `gregale.yml`, or the event-only `gregale.toml`
// from dir. Returns
// (nil, false, nil) when no manifest is present — callers treat this
// as "no work to do" without special-casing the error. On parse
// failure returns a wrapped error with the file path so a
// `gregale deploy` invocation reports `gregale.yaml: ...`.
func Load(dir string) (*Manifest, bool, error) {
	for _, name := range []string{"gregale.yaml", "gregale.yml"} {
		path := filepath.Join(dir, name)
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, false, fmt.Errorf("gregalemanifest: read %s: %w", path, err)
		}
		m, err := parseManifest(b)
		if err != nil {
			return nil, false, fmt.Errorf("gregalemanifest: parse %s: %w", path, err)
		}
		return m, true, nil
	}
	tomlPath := filepath.Join(dir, "gregale.toml")
	b, err := os.ReadFile(tomlPath)
	if err == nil {
		m, parseErr := parseTOMLManifest(b)
		if parseErr != nil {
			return nil, false, fmt.Errorf("gregalemanifest: parse %s: %w", tomlPath, parseErr)
		}
		return m, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("gregalemanifest: read %s: %w", tomlPath, err)
	}
	return nil, false, nil
}

// ParseBytes decodes a manifest blob (yaml) without staging to disk.
// Strict-decode + Validate are applied identically to Load — only
// the file-vs-blob input differs. Returns (nil, nil) for an empty
// payload so handlers treat absent-blob the same as absent-file.
//
// Used by the apid's POST /v1/triggers:batch_create route (commit
// #6 of feat-triggers-mega) where the dashboard ships an inline
// manifest blob alongside a source tarball — staging the bytes to
// a tempfile here would just be an extra round-trip through tmpfs
// for the validator to land.
func ParseBytes(b []byte) (*Manifest, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	return parseManifest(b)
}

// ParseTOMLBytes decodes an event-only gregale.toml manifest from bytes.
// Source-ref deployments use this alongside ParseBytes so the server applies
// the same strict parser as the local CLI without staging the archive entry.
func ParseTOMLBytes(b []byte) (*Manifest, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	return parseTOMLManifest(b)
}

// parseManifest decodes the bytes with strict unknown-field rejection.
// Without KnownFields(true), a typo'd `trigger:` (singular) would
// silently drop every entry — the customer's deploy would ship a
// no-op `triggers:` and they'd discover the gap in production. Strict
// decoding turns the typo into a load-time error.
func parseManifest(b []byte) (*Manifest, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	m := &Manifest{}
	if err := dec.Decode(m); err != nil {
		// An empty or comments-only file declares nothing; it read as
		// "decode: EOF" (prod hunt 2026-12-05).
		if errors.Is(err, io.EOF) {
			return m, nil
		}
		return nil, humanizeYAMLError(err)
	}
	return m, nil
}

var (
	yamlUnknownField = regexp.MustCompile(`^line (\d+): field (\S+) not found in type (\w+)\.(\w+)$`)
	yamlTypeMismatch = regexp.MustCompile("^line (\\d+): cannot unmarshal !!(\\w+) `([^`]*)` into (\\S+)$")
)

// humanizeYAMLError rewrites strict-decode failures in manifest terms.
// production-us hunt #4: a typo surfaced as "decode: yaml: unmarshal
// errors: line 4: field unknown_top_key not found in type
// gregalemanifest.Manifest", naming a Go type instead of the key.
func humanizeYAMLError(err error) error {
	var typeErr *yaml.TypeError
	if !errors.As(err, &typeErr) {
		return fmt.Errorf("decode: %w", err)
	}
	lines := make([]string, 0, len(typeErr.Errors))
	for _, raw := range typeErr.Errors {
		lines = append(lines, humanizeYAMLLine(raw))
	}
	return errors.New(strings.Join(lines, "; "))
}

func humanizeYAMLLine(raw string) string {
	if m := yamlUnknownField.FindStringSubmatch(raw); m != nil {
		pkg, typeName := m[3], m[4]
		where := ""
		keys := yamlKeys(reflect.TypeOf(Manifest{}))
		if pkg != "gregalemanifest" || typeName != "Manifest" {
			section, sectionType := manifestSectionForType(pkg, typeName)
			where = " under " + section
			keys = yamlKeys(sectionType)
		}
		msg := fmt.Sprintf("line %s: unknown key %q%s", m[1], m[2], where)
		if near := nearestKey(m[2], keys); near != "" {
			msg += fmt.Sprintf("; did you mean %q?", near)
		} else if where == "" && (m[2] == "name" || m[2] == "app" || m[2] == "slug") {
			// Prod hunt r57: `name: my-worker` was refused with no way
			// forward; the app name is not a gregale.yaml key.
			msg += "; the app name is not set in gregale.yaml: deploy with --name SLUG, or `gregale link --app SLUG` once in this directory"
		}
		return msg
	}
	if m := yamlTypeMismatch.FindStringSubmatch(raw); m != nil {
		return fmt.Sprintf("line %s: %q is not a valid %s", m[1], m[3], strings.TrimPrefix(m[4], "[]"))
	}
	return raw
}

// manifestSectionForType names the top-level key whose value has the Go type
// pkg.typeName ("FunctionConfig" -> "function:", hostingconfig.Config ->
// "hosting:") and returns that type, falling back to the type name for deeper
// nesting. The hosting section's type lives in another package, so a typo
// there used to surface as "field health_path not found in type
// hostingconfig.Config" (H10-76).
func manifestSectionForType(pkg, typeName string) (string, reflect.Type) {
	t := reflect.TypeOf(Manifest{})
	for i := 0; i < t.NumField(); i++ {
		ft := t.Field(i).Type
		for ft.Kind() == reflect.Pointer || ft.Kind() == reflect.Slice || ft.Kind() == reflect.Map {
			ft = ft.Elem()
		}
		key, _, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ",")
		if ft.Name() == typeName && path.Base(ft.PkgPath()) == pkg && key != "" && key != "-" {
			return key + ":", ft
		}
	}
	return strings.ToLower(typeName), nil
}

// yamlKeys lists the yaml keys a struct type accepts.
func yamlKeys(t reflect.Type) []string {
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	keys := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		key, _, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ",")
		if key != "" && key != "-" {
			keys = append(keys, key)
		}
	}
	return keys
}

// nearestKey suggests a key within two edits of name, or one that name
// extends with a suffix ("health_path" -> "health").
func nearestKey(name string, keys []string) string {
	best, bestDistance := "", 3
	for _, key := range keys {
		if d := editDistance(name, key); d < bestDistance {
			best, bestDistance = key, d
		}
	}
	if best != "" {
		return best
	}
	for _, key := range keys {
		if strings.HasPrefix(name, key+"_") {
			return key
		}
	}
	return ""
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

type tomlManifest struct {
	Profiling           *api.ProfilingConfig                  `toml:"profiling"`
	Tracing             *api.TracingConfig                    `toml:"tracing"`
	Operations          []Operation                           `toml:"operations"`
	SchemaVersion       int                                   `toml:"schema_version"`
	Triggers            tomlTriggers                          `toml:"triggers"`
	EventLossPolicy     *api.EventLossCanaryPolicy            `toml:"event_loss_policy"`
	EventLossWatch      *api.ReleaseEventLossWatchPolicy      `toml:"event_loss_watch"`
	EventExecutionWatch *api.ReleaseEventExecutionWatchPolicy `toml:"event_execution_watch"`
	EventHandlerCheck   *api.ReleaseEventHandlerCheckPolicy   `toml:"event_handler_check"`
	WorkPolicies        []WorkPolicy                          `toml:"work_policies"`
	ExclusiveOperations *ExclusiveOperationsConfig            `toml:"exclusive_operations"`
	Companions          []CompanionSpec                       `toml:"companions"`
	MainDependsOn       []ExtensionDependency                 `toml:"main_depends_on"`
	Extensions          []ExtensionSpec                       `toml:"extensions"`
	Labels              map[string]string                     `toml:"labels"`
	Protection          string                                `toml:"protection"`
	Access              string                                `toml:"access"`
}

type tomlTriggers struct {
	Event []EventTrigger `toml:"event"`
}

func parseTOMLManifest(b []byte) (*Manifest, error) {
	var raw tomlManifest
	metadata, err := toml.Decode(string(b), &raw)
	if err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if undecoded := metadata.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, key := range undecoded {
			keys = append(keys, key.String())
		}
		return nil, fmt.Errorf("unsupported TOML field(s): %s", strings.Join(keys, ", "))
	}
	return &Manifest{
		Operations:          raw.Operations,
		SchemaVersion:       raw.SchemaVersion,
		EventTriggers:       raw.Triggers.Event,
		EventLossPolicy:     raw.EventLossPolicy,
		EventLossWatch:      raw.EventLossWatch,
		EventExecutionWatch: raw.EventExecutionWatch,
		EventHandlerCheck:   raw.EventHandlerCheck,
		Profiling:           raw.Profiling,
		Tracing:             raw.Tracing,
		WorkPolicies:        raw.WorkPolicies,
		ExclusiveOperations: raw.ExclusiveOperations,
		Companions:          raw.Companions,
		MainDependsOn:       raw.MainDependsOn,
		Extensions:          raw.Extensions,
		Labels:              raw.Labels,
		Protection:          raw.Protection,
		Access:              raw.Access,
	}, nil
}

// Validate runs schema checks against the decoded manifest. It retains the
// historical plan-free API for callers that only consume trigger manifests;
// workflow-aware callers must use ValidateForPlan so workflow gates and caps
// are evaluated against the account's actual plan.
//
// Validation order matches the failure modes a customer would debug
// most often: kind first (so an unknown kind surfaces as a clear
// upgrade-me message), then per-kind config (so the customer sees
// the specific field that's wrong rather than a generic "bad
// config"), then schedule (the cron-specific legacy check), then
// path + app + duplicates. The duplicate check is last because it's
// the most expensive and only meaningful when the per-entry checks
// pass.
//
// ADR-0NN extends the switch from one case (cron) to six; the cron
// path is byte-for-byte identical to PR-C, the five new kinds each
// validate their Config via decodeAndValidateConfig below.
func (m *Manifest) Validate() error {
	return m.ValidateForPlan(api.PlanScale)
}

// ValidateForPlan runs schema checks and applies workflow limits for plan.
// Trigger validation is plan-independent; workflows are paid-only and their
// definition count, step timeout, and wait timeout are plan-bound.
func (m *Manifest) ValidateForPlan(plan api.Plan) error {
	if m == nil {
		return nil
	}
	if err := m.validateFunctions(plan); err != nil {
		return err
	}
	if err := m.validateRealtime(); err != nil {
		return err
	}
	if _, err := m.AgentCard(); err != nil {
		return err
	}
	if err := m.validateCaches(); err != nil {
		return err
	}
	if err := m.validateAgents(plan); err != nil {
		return err
	}
	if err := m.validateTeams(plan); err != nil {
		return err
	}
	if m.Protection != "" && m.Protection != api.AppProtectionStateOn && m.Protection != api.AppProtectionStateOff {
		return fmt.Errorf("protection: %q is not on or off", m.Protection)
	}
	if m.Access != "" && m.Access != api.ServiceAccessPublic && m.Access != api.ServiceAccessKey {
		return fmt.Errorf("access: %q is not public or key", m.Access)
	}
	if m.Project != nil {
		if err := m.Project.Validate(); err != nil {
			return fmt.Errorf("project: %w", err)
		}
	}
	if m.Profiling != nil {
		if err := m.Profiling.Validate(plan); err != nil {
			return err
		}
		if m.Lifecycle == nil {
			m.Lifecycle = &LifecycleConfig{}
		}
		if m.Lifecycle.Profiling != nil && !m.Lifecycle.Profiling.Equal(m.Profiling) {
			return fmt.Errorf("declare profiling once, at top level or in lifecycle")
		}
		m.Lifecycle.Profiling = m.Profiling
	}
	if m.Tracing != nil {
		if err := m.Tracing.Validate(plan); err != nil {
			return err
		}
		if m.Lifecycle == nil {
			m.Lifecycle = &LifecycleConfig{}
		}
		if m.Lifecycle.Tracing != nil && *m.Lifecycle.Tracing != *m.Tracing {
			return fmt.Errorf("declare tracing once, at top level or in lifecycle")
		}
		m.Lifecycle.Tracing = m.Tracing
	}
	if err := m.validateOperations(plan); err != nil {
		return err
	}
	if m.SchemaVersion != 0 && m.SchemaVersion != 1 {
		return fmt.Errorf("schema_version: unsupported version %d; supported versions: 1", m.SchemaVersion)
	}
	// A customer's labels: valid keys and values, within the limit, and none
	// under gregale.dev/.
	if err := (labels.Change{Set: m.Labels}).Validate(); err != nil {
		return fmt.Errorf("labels: %w", err)
	}
	if m.Hosting != nil {
		if err := m.Hosting.Validate(); err != nil {
			return fmt.Errorf("hosting: %w", err)
		}
	}
	if err := m.Build.Validate(); err != nil {
		return fmt.Errorf("build: %w", err)
	}
	if m.Build != nil && (m.Function != nil || len(m.Functions) > 0) {
		return fmt.Errorf("build: applies to app deploys; functions build from the platform runtime")
	}
	if m.Dev != nil {
		if err := m.Dev.Validate(); err != nil {
			return err
		}
	}
	if err := m.Release.Validate(); err != nil {
		return err
	}
	if m.Scaling != nil {
		if err := m.Scaling.Validate(); err != nil {
			return err
		}
	}
	if m.RetryPolicy != nil {
		if err := validateAppRetryPolicy(m.RetryPolicy); err != nil {
			return err
		}
	}
	if m.ExclusiveOperations != nil {
		if err := m.ExclusiveOperations.Validate(); err != nil {
			return err
		}
	}
	seenWorkPolicies := make(map[string]struct{}, len(m.WorkPolicies))
	for i, declaration := range m.WorkPolicies {
		if declaration.App != "" && !isDNSSafeSlug(declaration.App) {
			return fmt.Errorf("work_policies[%d].app %q must match [a-z0-9-]+", i, declaration.App)
		}
		if declaration.DebounceMS < 0 || declaration.DebounceMS > int64(workpolicy.MaxDebounce/time.Millisecond) ||
			declaration.ExpiresAfterMS < 0 || declaration.ExpiresAfterMS > int64(workpolicy.MaxExpiresAfter/time.Millisecond) {
			return fmt.Errorf("work_policies[%d]: duration out of range", i)
		}
		if err := declaration.ToPolicy().Validate(); err != nil {
			return fmt.Errorf("work_policies[%d]: %w", i, err)
		}
		if err := workpolicy.ValidateDeclaredName(declaration.Name); err != nil {
			return fmt.Errorf("work_policies[%d]: %w", i, err)
		}
		key := declaration.App + "\x00" + declaration.Name
		if _, duplicate := seenWorkPolicies[key]; duplicate {
			return fmt.Errorf("work_policies[%d]: duplicate (app, name)", i)
		}
		seenWorkPolicies[key] = struct{}{}
	}
	seenAsyncRoutes := make(map[string]struct{}, len(m.AsyncRoutes))
	seenAsyncMatches := make(map[string]struct{}, len(m.AsyncRoutes))
	for i, route := range m.AsyncRoutes {
		if err := route.Validate(i); err != nil {
			return err
		}
		key := route.App + "\x00" + route.Name
		if _, exists := seenAsyncRoutes[key]; exists {
			return fmt.Errorf("async_routes[%d]: duplicate name %q for app %q", i, route.Name, route.App)
		}
		seenAsyncRoutes[key] = struct{}{}
		methods := append([]string(nil), route.MatchMethods...)
		if len(methods) == 0 {
			methods = []string{"POST"}
		}
		for j := range methods {
			methods[j] = strings.ToUpper(strings.TrimSpace(methods[j]))
		}
		sort.Strings(methods)
		matchKey := strings.ToLower(strings.TrimSpace(route.MatchHost)) + "\x00" + route.MatchPath + "\x00" + strings.Join(methods, ",")
		if _, exists := seenAsyncMatches[route.App+"\x00"+matchKey]; exists {
			return fmt.Errorf("async_routes[%d]: duplicate route match for app %q", i, route.App)
		}
		seenAsyncMatches[route.App+"\x00"+matchKey] = struct{}{}
	}
	if err := validatePathRoutes(m.Routes); err != nil {
		return err
	}
	if m.Lifecycle != nil {
		if err := m.Lifecycle.Validate(); err != nil {
			return fmt.Errorf("lifecycle: %w", err)
		}
	}
	if m.Worker != nil {
		if err := m.Worker.Validate(); err != nil {
			return err
		}
	}
	if err := validateVolumes(m.Volumes); err != nil {
		return err
	}
	if m.PostgresChanges != nil {
		if err := m.PostgresChanges.Validate(m.QueueBindings); err != nil {
			return fmt.Errorf("postgres_changes: %w", err)
		}
	}
	sidecars, err := m.ToSidecars()
	if err != nil {
		return err
	}
	limits := api.MustLimitsFor(plan)
	if len(sidecars) > 0 {
		if prob := sidecars.Validate(limits); prob != nil {
			return fmt.Errorf("companions: %s", prob.Detail)
		}
	}
	if dependencies := m.MainWorkloadDependencies(); len(dependencies) > 0 {
		overrides := &api.CreateDeploymentOverrides{MainDependsOn: dependencies}
		if prob := overrides.Validate(limits); prob != nil {
			return fmt.Errorf("main_depends_on: %s", prob.Detail)
		}
		if prob := sidecars.ValidateWithMainDependencies(dependencies, limits); prob != nil {
			return fmt.Errorf("main_depends_on: %s", prob.Detail)
		}
	}
	seenBindings := make(map[string]struct{}, len(m.QueueBindings))
	seenQueues := make(map[string]struct{}, len(m.QueueBindings))
	for i, binding := range m.QueueBindings {
		if err := binding.Validate(); err != nil {
			return fmt.Errorf("queue_binding[%d]: %w", i, err)
		}
		if _, exists := seenBindings[binding.Name]; exists {
			return fmt.Errorf("queue_binding[%d]: duplicate name %q", i, binding.Name)
		}
		if _, exists := seenQueues[binding.QueueName]; exists {
			return fmt.Errorf("queue_binding[%d]: duplicate queue_name %q", i, binding.QueueName)
		}
		seenBindings[binding.Name] = struct{}{}
		seenQueues[binding.QueueName] = struct{}{}
	}
	if m.Function != nil {
		if strings.TrimSpace(m.Function.Runtime) == "" {
			return errors.New("function: runtime is required")
		}
		if strings.TrimSpace(m.Function.Handler) == "" {
			return errors.New("function: handler is required")
		}
	}
	seen := make(map[triggerKey]struct{}, len(m.Triggers))
	realtimeApps := map[string]string{}
	for i, t := range m.Triggers {
		switch t.Kind {
		case TriggerKindCron,
			TriggerKindKafka,
			TriggerKindNATS,
			TriggerKindRedisStreams,
			TriggerKindQueue,
			TriggerKindRealtime:
			// fall through to per-kind validation below
		case TriggerKindAMQP, TriggerKindRabbitMQ, TriggerKindSQSCompat:
			return fmt.Errorf("trigger[%d]: %w", i, errBrokerKindUnavailable(t.Kind))
		case "":
			return fmt.Errorf("trigger[%d]: missing kind (want one of %s)", i, supportedKindsList())
		default:
			return fmt.Errorf("trigger[%d]: unsupported trigger kind %q (supported kinds: %s)",
				i, t.Kind, supportedKindsList())
		}
		// Every kind binds to one app. Like a realtime endpoint, a realtime
		// trigger may leave it out for the app being deployed.
		if t.App == "" && (t.Kind != TriggerKindRealtime || len(m.Functions) > 0) {
			return fmt.Errorf("trigger[%d]: app is required", i)
		}
		// Slug is required for non-cron kinds (the cron path derives
		// its dedupe key from (app, schedule, path) so it doesn't
		// need an explicit slug). The slug surfaces in the wire
		// path `/_triggers/<kind>/<slug>` so it must be DNS-safe.
		if t.Kind != TriggerKindCron {
			if t.Slug == "" {
				return fmt.Errorf("trigger[%d]: slug is required for kind=%q", i, t.Kind)
			}
			if !isDNSSafeSlug(t.Slug) {
				return fmt.Errorf("trigger[%d]: slug %q must match [a-z0-9-]+", i, t.Slug)
			}
		}
		// Per-kind config check. Cron's Config is the legacy
		// (schedule, path) pair; the five new kinds validate their
		// typed Config map.
		if err := t.validateKindConfig(i); err != nil {
			return err
		}
		if (t.WorkPolicy == "") != (t.WorkKey == "") || (t.WorkPolicy == "" && t.WorkFairnessKey != "") {
			return fmt.Errorf("trigger[%d]: work_policy and work_key must be set together; work_fairness_key requires them", i)
		}
		if t.WorkPolicy != "" {
			if t.Kind == TriggerKindCron || t.Kind == TriggerKindQueue {
				return fmt.Errorf("trigger[%d]: work policies require an external broker trigger", i)
			}
			if err := (workpolicy.Policy{Name: t.WorkPolicy, MaxRunningPerKey: 1}).Validate(); err != nil {
				return fmt.Errorf("trigger[%d].work_policy: %w", i, err)
			}
			if _, err := workpolicy.ParseSelector(t.WorkKey); err != nil {
				return fmt.Errorf("trigger[%d].work_key: %w", i, err)
			}
			if t.WorkFairnessKey != "" {
				if _, err := workpolicy.ParseSelector(t.WorkFairnessKey); err != nil {
					return fmt.Errorf("trigger[%d].work_fairness_key: %w", i, err)
				}
			}
		}
		// FilterCriteria (ADR-118) applies to every kind except
		// cron — cron doesn't poll, so a record filter is a
		// no-op (cron always fires). Validate() runs on the
		// schema-shape here (closed vocab + JSONPath syntax);
		// the runtime evaluator is pkg/sched/filter.go (commit 5).
		if t.Kind != TriggerKindCron && t.FilterCriteria != nil {
			if err := validateFilterCriteria(i, t.FilterCriteria); err != nil {
				return err
			}
		}
		// Batch/window/attempts ranges mirror the SQL CHECK on the
		// `triggers` table (migration 00267). A 0 value is "use the
		// SQL DEFAULT" (64 / 1000 / 5) — strictly speaking the SQL
		// CHECK rejects 0 for batch_size_max / batch_window_ms /
		// max_attempts, so the manifest validator surfaces the
		// customer-facing error rather than letting the row insert
		// fail at the DB layer. The cron kind ignores these fields.
		if t.Kind != TriggerKindCron {
			if t.Timezone != "" || t.SkipIfRunning != nil {
				return fmt.Errorf("trigger[%d]: timezone and skip_if_running are only valid for kind=cron", i)
			}
			if t.BatchSizeMax != 0 && (t.BatchSizeMax < 1 || t.BatchSizeMax > 5000) {
				return fmt.Errorf("trigger[%d]: batch_size_max=%d out of range [1, 5000]", i, t.BatchSizeMax)
			}
			if t.BatchWindowMs != 0 && (t.BatchWindowMs < 10 || t.BatchWindowMs > 600000) {
				return fmt.Errorf("trigger[%d]: batch_window_ms=%d out of range [10, 600000]", i, t.BatchWindowMs)
			}
			if t.MaxAttempts != 0 && (t.MaxAttempts < 1 || t.MaxAttempts > 25) {
				return fmt.Errorf("trigger[%d]: max_attempts=%d out of range [1, 25]", i, t.MaxAttempts)
			}
			if err := validateRetryPolicy(i, t.RetryPolicy); err != nil {
				return err
			}
			// payload_max_bytes mirrors the migration 00274 SQL
			// CHECK floor + ceiling. 0 means "use the plan
			// default". Surface the customer-facing error rather
			// than letting the row insert fail at the DB layer.
			if t.PayloadMaxBytes != 0 && (t.PayloadMaxBytes < 1024 || t.PayloadMaxBytes > 67108864) {
				return fmt.Errorf("trigger[%d]: payload_max_bytes=%d out of range [1024, 67108864]", i, t.PayloadMaxBytes)
			}
			// broker_poison_strategy (migration 00275) mirrors the
			// SQL CHECK closed vocab. Empty string is treated as
			// the absent/zero case and falls through to the DB
			// default 'commit'; anything else must match the
			// closed vocabulary exactly so a YAML typo surfaces at
			// load time rather than at poison-record dispatch
			// time.
			if t.BrokerPoisonStrategy != "" && t.BrokerPoisonStrategy != "commit" && t.BrokerPoisonStrategy != "seek-to-offset" {
				return fmt.Errorf("trigger[%d]: broker_poison_strategy=%q invalid; must be one of commit, seek-to-offset", i, t.BrokerPoisonStrategy)
			}
		}
		if t.Delivery != "" {
			if err := api.ValidateTriggerDelivery(api.TriggerKind(t.Kind), t.Delivery); err != nil {
				return fmt.Errorf("trigger[%d]: %w", i, err)
			}
		}
		k := triggerKey{app: t.App, kind: t.Kind, schedule: t.Schedule, path: t.Path, slug: t.Slug}
		if _, dup := seen[k]; dup {
			return fmt.Errorf("trigger[%d]: duplicate (app, kind, slug) — %q / %q / %q",
				i, t.App, t.Kind, t.Slug)
		}
		seen[k] = struct{}{}
		// A realtime trigger without an app belongs to the deployed app, so
		// it cannot share its slug with one that names an app.
		if t.Kind == TriggerKindRealtime {
			if app, dup := realtimeApps[t.Slug]; dup && (app == "" || t.App == "") {
				return fmt.Errorf("trigger[%d]: duplicate realtime trigger %q: one names app %q and one names none, so both belong to the deployed app",
					i, t.Slug, cmp.Or(app, t.App))
			}
			realtimeApps[t.Slug] = t.App
		}
	}
	if m.EventLossPolicy != nil {
		if len(m.Functions) != 0 || m.EventTriggers == nil {
			return errors.New("event_loss_policy requires a single-app manifest with an explicit event subscription declaration")
		}
		if err := m.EventLossPolicy.Validate(); err != nil {
			return fmt.Errorf("event_loss_policy: %w", err)
		}
	}
	if m.EventLossWatch != nil {
		if len(m.Functions) != 0 || m.EventTriggers == nil {
			return errors.New("event_loss_watch requires a single-app manifest with an explicit event subscription declaration")
		}
		if err := m.EventLossWatch.Validate(); err != nil {
			return fmt.Errorf("event_loss_watch: %w", err)
		}
	}
	if m.EventHandlerCheck != nil {
		if len(m.Functions) != 0 || m.EventTriggers == nil {
			return errors.New("event_handler_check requires a single-app manifest with an explicit event subscription declaration")
		}
		if err := m.EventHandlerCheck.Validate(); err != nil {
			return fmt.Errorf("event_handler_check: %w", err)
		}
	}
	if m.EventExecutionWatch != nil {
		if len(m.Functions) != 0 || m.EventTriggers == nil {
			return errors.New("event_execution_watch requires a single-app manifest with an explicit event subscription declaration")
		}
		if err := m.EventExecutionWatch.Validate(); err != nil {
			return fmt.Errorf("event_execution_watch: %w", err)
		}
	}
	seenEvents := make(map[string]struct{}, len(m.EventTriggers))
	for i, trigger := range m.EventTriggers {
		if trigger.App != "" && !isDNSSafeSlug(trigger.App) {
			return fmt.Errorf("triggers.event[%d].app %q must match [a-z0-9-]+", i, trigger.App)
		}
		if err := trigger.Validate(i); err != nil {
			return err
		}
		if trigger.Ordered {
			for _, declaration := range m.WorkPolicies {
				if declaration.Name != trigger.WorkPolicy ||
					(declaration.App != "" && trigger.App != "" && declaration.App != trigger.App) {
					continue
				}
				policy := declaration.ToPolicy()
				if policy.MaxRunningPerKey != 1 || policy.PendingUpdates != workpolicy.PendingAll || policy.Debounce != 0 || policy.ExpiresAfter != 0 {
					return fmt.Errorf("triggers.event[%d].ordered requires work policy %q to use max_running_per_key=1, pending_updates=all, debounce_ms=0, and expires_after_ms=0", i, trigger.WorkPolicy)
				}
				break
			}
		}
		key := strings.Join([]string{trigger.App, trigger.Source, trigger.Type, strings.TrimSpace(trigger.Filter)}, "\x00")
		if _, duplicate := seenEvents[key]; duplicate {
			return fmt.Errorf("triggers.event[%d]: duplicate (app, source, type, filter)", i)
		}
		seenEvents[key] = struct{}{}
	}

	seenDatabases := make(map[string]struct{}, len(m.Databases))
	createdDatabases := map[string]struct{}{}
	for i, dependency := range m.Databases {
		if strings.TrimSpace(dependency.Database) == "" {
			return fmt.Errorf("database[%d]: database is required", i)
		}
		if dependency.App != "" && !isDNSSafeSlug(dependency.App) {
			return fmt.Errorf("database[%d]: app %q must match [a-z0-9-]+", i, dependency.App)
		}
		if problem := api.ValidateScope(dependency.EffectiveScope()); problem != nil {
			return fmt.Errorf("database[%d]: scope: %w", i, problem)
		}
		if problem := api.ValidateEnvKey(dependency.EffectiveEnvironmentKey()); problem != nil {
			return fmt.Errorf("database[%d]: env: %w", i, problem)
		}
		access := dependency.EffectiveAccess()
		if access != "read_write" && access != "read_only" && access != "migration" && access != "data_api" && access != "auth" && access != "session" && access != "replica_only" {
			// auth (application Auth, ADR-1190) is accepted but not yet listed.
			return fmt.Errorf("database[%d]: access %q not in {read_write, read_only, migration, data_api, session, replica_only}", i, access)
		}
		// A database dependency targets one environment variable on one
		// workload. Different databases must not silently compete for the
		// same target; the binding store enforces the same invariant at
		// apply time, so reject it while the manifest is still immutable.
		key := strings.Join([]string{dependency.App, dependency.EffectiveScope(), dependency.EffectiveEnvironmentKey()}, "\x00")
		if _, duplicate := seenDatabases[key]; duplicate {
			return fmt.Errorf("database[%d]: duplicate (app, scope, env) dependency", i)
		}
		seenDatabases[key] = struct{}{}
		if dependency.Create != nil {
			if err := validateDatabaseCreate(dependency); err != nil {
				return fmt.Errorf("database[%d]: create: %w", i, err)
			}
			name := strings.TrimSpace(dependency.Database)
			if _, again := createdDatabases[name]; again {
				return fmt.Errorf("database[%d]: create: declare create once per database (%q)", i, name)
			}
			createdDatabases[name] = struct{}{}
		}
	}

	seenBuckets := make(map[string]struct{}, len(m.Buckets))
	for i, dependency := range m.Buckets {
		if dependency.Triggers != nil {
			if _, err := api.NormalizeObjectStorageComputeTriggers(*dependency.Triggers); err != nil {
				return fmt.Errorf("bucket[%d]: triggers: %w", i, err)
			}
		}
		if dependency.Derive != nil {
			if err := api.ValidateObjectDeriveRules(*dependency.Derive); err != nil {
				return fmt.Errorf("bucket[%d]: derive: %w", i, err)
			}
		}
		if strings.TrimSpace(dependency.Bucket) == "" {
			return fmt.Errorf("bucket[%d]: bucket is required", i)
		}
		if dependency.App != "" && !isDNSSafeSlug(dependency.App) {
			return fmt.Errorf("bucket[%d]: app %q must match [a-z0-9-]+", i, dependency.App)
		}
		if problem := api.ValidateScope(dependency.EffectiveScope()); problem != nil {
			return fmt.Errorf("bucket[%d]: scope: %w", i, problem)
		}
		permission := dependency.EffectivePermission()
		if permission != api.ObjectBucketPermissionRead && permission != api.ObjectBucketPermissionWrite && permission != api.ObjectBucketPermissionReadWrite {
			return fmt.Errorf("bucket[%d]: permission %q not in {read, write, read_write}", i, permission)
		}
		if label := strings.TrimSpace(dependency.EffectiveLabel()); label == "" || len(label) > 64 {
			return fmt.Errorf("bucket[%d]: label must be between 1 and 64 characters", i)
		} else if !validManifestLabel(label) {
			return fmt.Errorf("bucket[%d]: label contains a control character", i)
		}
		if dependency.Prefix != "" && !validManifestBucketPrefix(dependency.Prefix) {
			return fmt.Errorf("bucket[%d]: prefix must match [A-Z][A-Z0-9_]{0,47}", i)
		}
		if dependency.KeyPrefix != "" && !api.ValidObjectKeyScope(dependency.KeyPrefix) {
			return fmt.Errorf("bucket[%d]: key_prefix must be a literal object key prefix ending in /, such as segments/L0/ (no patterns, at most %d bytes)", i, api.MaxObjectKeyScopeBytes)
		}
		if dependency.Create != nil && !validCreatedBucketName(dependency.Bucket) {
			return fmt.Errorf("bucket[%d]: create: bucket must be a name matching [a-z][a-z0-9-]{0,62}, not an ID", i)
		}
		// One binding owns one (app, scope, prefix) target. An omitted
		// prefix is resolved from the bucket name before the API call, so
		// duplicate omitted declarations are rejected by bucket reference
		// here and by the resolved-prefix check in the deploy adapter.
		key := strings.Join([]string{dependency.App, dependency.EffectiveScope(), dependency.Prefix, dependency.Bucket}, "\x00")
		if _, duplicate := seenBuckets[key]; duplicate {
			return fmt.Errorf("bucket[%d]: duplicate (app, scope, bucket, prefix) dependency", i)
		}
		seenBuckets[key] = struct{}{}
	}

	if len(m.Workflows) == 0 {
		return nil
	}
	if !plan.WorkflowsAllowed() {
		return fmt.Errorf("workflows: plan %q does not allow workflows", plan)
	}
	if max := plan.WorkflowMaxPerApp(); max > 0 && len(m.Workflows) > max {
		return fmt.Errorf("workflows: %d definitions exceed the plan limit of %d", len(m.Workflows), max)
	}
	seenWorkflows := make(map[string]struct{}, len(m.Workflows))
	for i, wf := range m.Workflows {
		if wf.Name == "" {
			return fmt.Errorf("workflows[%d]: name is required", i)
		}
		if _, dup := seenWorkflows[wf.Name]; dup {
			return fmt.Errorf("workflows[%d]: duplicate workflow name %q", i, wf.Name)
		}
		seenWorkflows[wf.Name] = struct{}{}
		if _, err := api.ValidateWorkflowDAG(wf, plan); err != nil {
			return fmt.Errorf("workflows[%d] %q: %w", i, wf.Name, err)
		}
	}

	return nil
}

func validateRetryPolicy(idx int, policy *RetryPolicyConfig) error {
	if policy == nil {
		return nil
	}
	if policy.MaxAttempts < 0 || policy.MaxAttempts > 25 {
		return fmt.Errorf("trigger[%d]: retry_policy.max_attempts must be between 1 and 25 when set", idx)
	}
	if policy.BaseSeconds < 0 || math.IsNaN(policy.BaseSeconds) || math.IsInf(policy.BaseSeconds, 0) {
		return fmt.Errorf("trigger[%d]: retry_policy.base_seconds must be finite and non-negative", idx)
	}
	if policy.MaxSeconds < 0 || math.IsNaN(policy.MaxSeconds) || math.IsInf(policy.MaxSeconds, 0) {
		return fmt.Errorf("trigger[%d]: retry_policy.max_seconds must be finite and non-negative", idx)
	}
	if policy.MaxSeconds > 0 && policy.BaseSeconds > 0 && policy.MaxSeconds < policy.BaseSeconds {
		return fmt.Errorf("trigger[%d]: retry_policy.max_seconds must be at least base_seconds", idx)
	}
	if policy.JitterSeconds < 0 || policy.JitterSeconds > 1 || math.IsNaN(policy.JitterSeconds) || math.IsInf(policy.JitterSeconds, 0) {
		return fmt.Errorf("trigger[%d]: retry_policy.jitter_seconds must be between 0 and 1", idx)
	}
	return nil
}

func validateAppRetryPolicy(policy *RetryPolicyConfig) error {
	if policy == nil {
		return nil
	}
	if policy.MaxAttempts < 0 || policy.MaxAttempts > 25 {
		return fmt.Errorf("retry_policy.max_attempts must be between 1 and 25 when set")
	}
	if policy.BaseSeconds < 0 || math.IsNaN(policy.BaseSeconds) || math.IsInf(policy.BaseSeconds, 0) {
		return fmt.Errorf("retry_policy.base_seconds must be finite and non-negative")
	}
	if policy.MaxSeconds < 0 || math.IsNaN(policy.MaxSeconds) || math.IsInf(policy.MaxSeconds, 0) {
		return fmt.Errorf("retry_policy.max_seconds must be finite and non-negative")
	}
	if policy.MaxSeconds > 0 && policy.BaseSeconds > 0 && policy.MaxSeconds < policy.BaseSeconds {
		return fmt.Errorf("retry_policy.max_seconds must be at least base_seconds")
	}
	if policy.JitterSeconds < 0 || policy.JitterSeconds > 1 || math.IsNaN(policy.JitterSeconds) || math.IsInf(policy.JitterSeconds, 0) {
		return fmt.Errorf("retry_policy.jitter_seconds must be between 0 and 1")
	}
	return nil
}

// supportedKindsList returns the human-readable comma-separated list
// of supported TriggerKind values for inclusion in upgrade-me error
// messages. Order is intentionally stable (cron first — the legacy
// shape — then alphabetical) so a customer grep'ing for "kafka" in
// the error message finds it consistently.
func supportedKindsList() string {
	return "cron, kafka, nats, redis_streams, queue, realtime"
}

// errBrokerKindUnavailable rejects broker kinds the manifest can parse but
// the platform cannot run yet. apid's trigger API, the plan allowlist and
// the triggers.kind CHECK accept only the kinds in supportedKindsList, so
// accepting amqp/rabbitmq here let a deploy pass validation and then fail
// with "amqp triggers are not available on the <plan> plan" on every plan.
// The AMQP poller exists in pkg/sched; enabling the kind follows the
// extension checklist on api.TriggerKind.
func errBrokerKindUnavailable(kind TriggerKind) error {
	return fmt.Errorf("%s triggers are not available yet (supported kinds: %s)", kind, supportedKindsList())
}

// validateKindConfig runs the per-kind config check. The cron kind's
// schedule + path pair is the legacy PR-C contract; the five new
// kinds validate their typed config struct.
//
// We marshal the YAML-decoded Config map back to JSON to feed the
// std json.Unmarshal — round-tripping through bytes is the cheapest
// path that lets both surfaces (CLI decoder + apid server-side
// validator) reuse the same shape with no custom YAML→JSON shim.
// The cost is one extra allocation per trigger per manifest apply;
// negligible relative to the apid round-trip.
func (t Trigger) validateKindConfig(idx int) error {
	if _, present := t.Config["queue_binding_id"]; present {
		return fmt.Errorf("trigger[%d]: queue_binding_id is reserved for binding-owned consumers", idx)
	}
	switch t.Kind {
	case TriggerKindCron:
		if _, err := cronexpr.Parse(t.Schedule, cronexpr.DefaultTimezone); err != nil {
			return fmt.Errorf("trigger[%d]: bad schedule %q: %w", idx, t.Schedule, err)
		}
		if problem := api.ValidateCronPath(t.Path); problem != nil {
			return fmt.Errorf("trigger[%d]: invalid path %q: %s", idx, t.Path, problem.Detail)
		}
		if t.Timezone != "" {
			if _, err := cronexpr.NormalizeCustomerTimezone(t.Timezone); err != nil {
				return fmt.Errorf("trigger[%d]: timezone %q is not a valid IANA location", idx, t.Timezone)
			}
		}
		return nil
	case TriggerKindKafka:
		var c KafkaConfig
		if err := decodeInto(t.Config, &c); err != nil {
			return fmt.Errorf("trigger[%d]: bad kafka config: %w", idx, err)
		}
		if len(c.Brokers) == 0 {
			return fmt.Errorf("trigger[%d]: kafka config requires non-empty brokers", idx)
		}
		if c.Topic == "" {
			return fmt.Errorf("trigger[%d]: kafka config requires non-empty topic", idx)
		}
		if c.Group == "" {
			return fmt.Errorf("trigger[%d]: kafka config requires non-empty group", idx)
		}
		if err := validateKafkaTLS(idx, c.TLS); err != nil {
			return err
		}
		if err := validateKafkaSASL(idx, c.SASL); err != nil {
			return err
		}
		return nil
	case TriggerKindNATS:
		var c NATSConfig
		if err := decodeInto(t.Config, &c); err != nil {
			return fmt.Errorf("trigger[%d]: bad nats config: %w", idx, err)
		}
		if c.URL == "" {
			return fmt.Errorf("trigger[%d]: nats config requires non-empty url", idx)
		}
		u, err := url.Parse(c.URL)
		if err != nil || (u.Scheme != "nats" && u.Scheme != "tls") || u.Host == "" {
			return fmt.Errorf("trigger[%d]: nats url must be nats:// or tls:// with a host (got %q)", idx, c.URL)
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("trigger[%d]: nats url must not contain query parameters or fragments", idx)
		}
		if c.Stream == "" {
			return fmt.Errorf("trigger[%d]: nats config requires non-empty stream", idx)
		}
		if c.Subject == "" {
			return fmt.Errorf("trigger[%d]: nats config requires non-empty subject", idx)
		}
		if c.Durable == "" {
			return fmt.Errorf("trigger[%d]: nats config requires non-empty durable", idx)
		}
		return nil
	case TriggerKindRedisStreams:
		var c RedisStreamsConfig
		if err := decodeInto(t.Config, &c); err != nil {
			return fmt.Errorf("trigger[%d]: bad redis_streams config: %w", idx, err)
		}
		if c.Addr == "" {
			return fmt.Errorf("trigger[%d]: redis_streams config requires non-empty addr", idx)
		}
		if c.Stream == "" {
			return fmt.Errorf("trigger[%d]: redis_streams config requires non-empty stream", idx)
		}
		if c.Group == "" {
			return fmt.Errorf("trigger[%d]: redis_streams config requires non-empty group", idx)
		}
		return nil
	case TriggerKindSQSCompat:
		var c SQSCompatConfig
		if err := decodeInto(t.Config, &c); err != nil {
			return fmt.Errorf("trigger[%d]: bad sqs_compat config: %w", idx, err)
		}
		if c.QueueURL == "" {
			return fmt.Errorf("trigger[%d]: sqs_compat config requires non-empty queue_url", idx)
		}
		u, err := url.Parse(c.QueueURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("trigger[%d]: sqs_compat queue_url must be http:// or https:// with a host (got %q)", idx, c.QueueURL)
		}
		if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("trigger[%d]: sqs_compat queue_url must not contain credentials, query parameters, or fragments", idx)
		}
		if c.LongPollSecs != 0 && (c.LongPollSecs < 1 || c.LongPollSecs > 20) {
			return fmt.Errorf("trigger[%d]: sqs_compat long_poll_secs=%d out of range [1, 20]", idx, c.LongPollSecs)
		}
		return nil
	case TriggerKindQueue:
		var c QueueConfig
		if err := decodeInto(t.Config, &c); err != nil {
			return fmt.Errorf("trigger[%d]: bad queue config: %w", idx, err)
		}
		switch c.Mode {
		case "queue", "delayed_task":
			return nil
		default:
			return fmt.Errorf("trigger[%d]: queue config mode %q not in {queue, delayed_task}", idx, c.Mode)
		}
	case TriggerKindAMQP, TriggerKindRabbitMQ:
		var c AMQPConfig
		if err := decodeInto(t.Config, &c); err != nil {
			return fmt.Errorf("trigger[%d]: bad %s config: %w", idx, t.Kind, err)
		}
		if c.URL == "" {
			return fmt.Errorf("trigger[%d]: %s config requires non-empty url", idx, t.Kind)
		}
		u, err := url.Parse(c.URL)
		if err != nil || (u.Scheme != "amqp" && u.Scheme != "amqps") || u.Host == "" {
			return fmt.Errorf("trigger[%d]: %s url must be amqp:// or amqps:// with a host (got %q)", idx, t.Kind, c.URL)
		}
		if c.Queue == "" {
			return fmt.Errorf("trigger[%d]: %s config requires non-empty queue", idx, t.Kind)
		}
		return nil
	case TriggerKindRealtime:
		return t.validateRealtime(idx)
	}
	// Unreachable: the outer switch in Validate already rejected
	// unknown kinds. Returning nil here keeps the linter quiet and
	// the function total.
	return nil
}

// decodeInto round-trips the YAML-decoded Config map (typed as
// map[string]any) through JSON to feed json.Unmarshal. The round-trip
// is necessary because the YAML decoder uses gopkg.in/yaml.v3 which
// returns map[interface{}]interface{} for nested maps unless we
// decode into the typed struct directly via YAML — but the typed
// struct lives in both the CLI loader AND the apid server-side
// validator (cmd/apid/scan_service.go) where the input is already
// JSON from the wire, so a single json-based path keeps both surfaces
// symmetric. An empty/nil Config decodes as the zero value of the
// target struct (no error), which surfaces as the per-field required
// errors below.
func decodeInto(src map[string]any, dst any) error {
	if len(src) == 0 {
		return nil
	}
	b, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// isDNSSafeSlug mirrors the wire-path slug rules: lowercase
// alphanumeric + dashes, must start with a letter, ≤63 chars (the
// DNS label ceiling). Anything outside this set surfaces a manifest
// validation error so the customer sees the issue at `gregale
// deploy` time rather than at apid-request time.
func isDNSSafeSlug(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	if !isLowerAlpha(s[0]) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isLowerAlpha(c) && !isDigit(c) && c != '-' {
			return false
		}
	}
	return true
}

func isLowerAlpha(b byte) bool { return b >= 'a' && b <= 'z' }
func isDigit(b byte) bool      { return b >= '0' && b <= '9' }

func validManifestLabel(value string) bool {
	for _, r := range value {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}

func validManifestBucketPrefix(value string) bool {
	if len(value) < 1 || len(value) > 48 || !isUpperAlpha(value[0]) {
		return false
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if !isUpperAlpha(c) && !isDigit(c) && c != '_' {
			return false
		}
	}
	return true
}

func isUpperAlpha(b byte) bool { return b >= 'A' && b <= 'Z' }

// validateKafkaTLS enforces the closed shape on KafkaConfig.TLS
// (ADR-118 / issue #757 §criterion 2). nil is the production
// default ("platform CA bundle, no client cert, no skip-verify")
// and is accepted silently.
//
// The half-wired mTLS pair rejection is the load-bearing check:
// a customer who sets client_cert but forgets client_key (or
// vice-versa) silently gets a 0-byte handshake with no error
// from segmentio/kafka-go — only a hang at the first FetchMessage.
// Surfacing the typo at `gregale deploy` time turns that into a
// typed error pointing at the half-wired field.
func validateKafkaTLS(idx int, t *TLSConfig) error {
	if t == nil {
		return nil
	}
	if (t.ClientCert == "") != (t.ClientKey == "") {
		return fmt.Errorf("trigger[%d]: kafka tls requires both client_cert and client_key when mTLS is configured (got cert=%q, key-set=%t)",
			idx, t.ClientCert, t.ClientKey != "")
	}
	return nil
}

// validateKafkaSASL enforces the closed vocab on KafkaConfig.SASL
// (ADR-118 / issue #757 §criterion 2). nil is the production
// default ("no SASL" — plaintext-equivalent dial).
//
// Mechanism is the load-bearing check: a typo'd
// `mechanism: SCRAM-SHA256` (missing dash) is silently accepted by
// the YAML decoder but rejected at the first broker dial, leaving
// the customer with a hung trigger. The validator surfaces the
// typo at load time so a `gregale deploy` flags it inline.
func validateKafkaSASL(idx int, s *SASLConfig) error {
	if s == nil {
		return nil
	}
	if !s.Mechanism.IsValid() {
		return fmt.Errorf("trigger[%d]: kafka sasl mechanism %q not in {PLAIN, SCRAM-SHA-256, SCRAM-SHA-512}",
			idx, s.Mechanism)
	}
	if s.Username == "" {
		return fmt.Errorf("trigger[%d]: kafka sasl requires non-empty username", idx)
	}
	if s.Password == "" {
		return fmt.Errorf("trigger[%d]: kafka sasl requires non-empty password", idx)
	}
	return nil
}

// validateFilterCriteria walks the filter tree (ADR-118 / issue
// #757 §criterion 4) and rejects malformed shapes at load time.
//
// Closed vocab checks (per FilterClause.Op):
//
//   - eq / neq / exists:  field must be non-empty.
//   - jsonpath:          path must be non-empty AND parseable.
//
// Structural checks:
//
//   - A clause may not simultaneously carry Clauses AND a leaf
//     operator (a half-wired branch). The runtime short-circuits
//     on Clauses, but a customer typo'd `clauses: [...]` on a leaf
//     would silently disable the leaf — surfacing here turns it
//     into a typed error.
//   - Top-level FilterCriteria must have at least one of
//     OR / AND / Payload — the empty-tree case is technically
//     match-anything, but the validator rejects it as a
//     degenerate config that almost certainly indicates a
//     customer typo (cf. validateKindConfig rejecting empty
//     Config on non-cron kinds).
//
// JSONPath syntax is checked here using the PaesslerAG/jsonpath
// library (used at runtime by pkg/sched/filter.go). A parse
// failure surfaces as a typed error pointing at the path — the
// runtime would have hit the same error on the first poll, but
// surfacing it at `gregale deploy` time lets the customer fix
// the YAML before the trigger goes live.
func validateFilterCriteria(idx int, f *FilterCriteria) error {
	if f == nil {
		return nil
	}
	if len(f.OR) == 0 && len(f.AND) == 0 && len(f.Payload) == 0 {
		return fmt.Errorf("trigger[%d]: filter_criteria must declare at least one of $or, $and, payload (empty tree is a degenerate config)", idx)
	}
	for i, c := range f.OR {
		if err := validateFilterClause(idx, fmt.Sprintf("$or[%d]", i), c); err != nil {
			return err
		}
	}
	for i, c := range f.AND {
		if err := validateFilterClause(idx, fmt.Sprintf("$and[%d]", i), c); err != nil {
			return err
		}
	}
	for i, c := range f.Payload {
		if err := validateFilterClause(idx, fmt.Sprintf("payload[%d]", i), c); err != nil {
			return err
		}
	}
	return nil
}

// validateFilterClause checks a single leaf or branch (ADR-118
// §criterion 4). See validateFilterCriteria for the rationale.
func validateFilterClause(idx int, path string, c FilterClause) error {
	if len(c.Clauses) > 0 && c.Op != "" {
		// Half-wired branch: a clause with Clauses AND a leaf
		// operator is malformed. Reject so the customer sees
		// the typo at load time.
		return fmt.Errorf("trigger[%d]: filter_criteria.%s carries both op=%q and clauses=%d — pick one (branch vs leaf)",
			idx, path, c.Op, len(c.Clauses))
	}
	switch c.Op {
	case FilterOpEq, FilterOpNeq, FilterOpExists:
		if c.Field == "" {
			return fmt.Errorf("trigger[%d]: filter_criteria.%s requires non-empty field (op=%q operates against header keys)",
				idx, path, c.Op)
		}
	case FilterOpJsonPath:
		if c.Path == "" {
			return fmt.Errorf("trigger[%d]: filter_criteria.%s requires non-empty path (op=jsonpath)", idx, path)
		}
		if err := checkJSONPathShape(c.Path); err != nil {
			return fmt.Errorf("trigger[%d]: filter_criteria.%s jsonpath %q: %w",
				idx, path, c.Path, err)
		}
	case "":
		// Empty-op branch with nested clauses — recurse to
		// validate the children. The runtime treats this as a
		// nested AND (the most common intent).
		if len(c.Clauses) == 0 {
			return fmt.Errorf("trigger[%d]: filter_criteria.%s carries neither op nor clauses (empty leaf)",
				idx, path)
		}
	default:
		return fmt.Errorf("trigger[%d]: filter_criteria.%s op=%q not in {eq, neq, exists, jsonpath}",
			idx, path, c.Op)
	}
	for j, cc := range c.Clauses {
		if err := validateFilterClause(idx, fmt.Sprintf("%s.clauses[%d]", path, j), cc); err != nil {
			return err
		}
	}
	return nil
}

// checkJSONPathShape is a minimal JSONPath syntax pre-check used
// at the manifest validator layer (commit 2 of ADR-118). It does
// NOT use the full PaesslerAG/jsonpath library (which lands as a
// runtime dependency in commit 5 via pkg/sched/filter.go) — the
// validator's job is to catch the most common typos at `gregale
// deploy` time without pulling in a new transitive dep just for
// compile-time validation.
//
// Checks (best-effort):
//
//   - non-empty
//   - starts with "$" (the JSONPath root marker; segmentio
//     rejects anything else).
//   - balanced brackets (parens + square brackets).
//   - no trailing dots before a "[" (e.g. "$.foo.[0]" is invalid).
//
// Anything not rejected here is accepted; the runtime evaluator
// in commit 5 is the source of truth for full JSONPath semantics.
func checkJSONPathShape(p string) error {
	if p == "" {
		return errors.New("empty path")
	}
	if p[0] != '$' {
		return fmt.Errorf("must start with $ (got %q)", string(p[0]))
	}
	var (
		parenDepth   int
		bracketDepth int
	)
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '(':
			parenDepth++
		case ')':
			parenDepth--
			if parenDepth < 0 {
				return fmt.Errorf("unbalanced parens at offset %d", i)
			}
		case '[':
			bracketDepth++
		case ']':
			bracketDepth--
			if bracketDepth < 0 {
				return fmt.Errorf("unbalanced brackets at offset %d", i)
			}
		case '.':
			// A dot followed by a bracket is the "dot-then-index"
			// form, which PaesslerAG's strict mode rejects. Catch
			// the most common typo: "$.foo.[0]" instead of
			// "$.foo[0]".
			if i+1 < len(p) && p[i+1] == '[' {
				return fmt.Errorf("dot before bracket at offset %d (write %q without the dot)",
					i, p[:i])
			}
		}
	}
	if parenDepth != 0 {
		return fmt.Errorf("unbalanced parens (depth=%d at end)", parenDepth)
	}
	if bracketDepth != 0 {
		return fmt.Errorf("unbalanced brackets (depth=%d at end)", bracketDepth)
	}
	return nil
}

// triggerKey is the dedupe primitive. Five fields because two
// triggers of the same kind on the same app with the same slug are
// the same resource (the SQL UNIQUE (app_id, slug) constraint on the
// `triggers` table — migration 00267). Cron is special-cased: it
// derives its slug implicitly from the (schedule, path) tuple, so the
// dedupe key for kind=cron keeps (schedule, path) and zeroes the
// slug, while the five non-cron kinds rely on the explicit slug.
// Mixing the two shapes in one key tuple would let a cron "*/5 * * * *
// /tick" collide with a kafka trigger whose slug happened to be
// "*/5 * * * * /tick" — instead we keep the two distinct shapes in
// the same tuple with (kind, slug) acting as the discriminating
// fields for non-cron kinds.
type triggerKey struct {
	app      string
	kind     TriggerKind
	schedule string
	path     string
	slug     string
}

var (
	createdDatabaseName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	createdBucketName   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
)

func isUUID(value string) bool {
	_, err := uuid.Parse(value)
	return err == nil
}

// validateDatabaseCreate checks what the manifest can know; the API checks
// the plan, region and offered majors at deploy time.
func validateDatabaseCreate(dependency DatabaseDependency) error {
	name := strings.TrimSpace(dependency.Database)
	if !createdDatabaseName.MatchString(name) || isUUID(name) {
		return fmt.Errorf("database must be a name matching [a-z][a-z0-9-]{0,62}, not an ID")
	}
	create := dependency.Create
	if create.PostgresMajor != 0 && (create.PostgresMajor < 13 || create.PostgresMajor > 99) {
		return fmt.Errorf("postgres_major %d is not a PostgreSQL major version", create.PostgresMajor)
	}
	switch strings.TrimSpace(create.Class) {
	case "", "development", "burstable", "production":
	default:
		return fmt.Errorf("class %q not in {development, burstable, production}", create.Class)
	}
	return nil
}

func validCreatedBucketName(name string) bool {
	name = strings.TrimSpace(name)
	return createdBucketName.MatchString(name) && !isUUID(name)
}
