package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// DeployedAgent is one agent of an app's gregale.yaml (ADR-20261223120000).
// Its spec names integrations and buckets; Resolve replaces them with IDs.
type DeployedAgent struct {
	Name        string
	Description string
	Spec        VersionSpec
}

// DeployTarget is the deployment that declares agents: the app that manages
// them, and the scope its buckets are looked up in.
type DeployTarget struct {
	AccountID, AppID, Scope string
	// Preview is a pull request preview of AppID: it adds versions, and
	// leaves the description of an agent that exists as it is.
	Preview bool
	// MaxOffers is how many agents the account may offer.
	MaxOffers int
}

// ReferenceError kinds other than AI integrations.
const (
	ReferenceBucket      = "bucket"
	ReferenceEndpoint    = "inbound endpoint"
	ReferenceIntegration = "outbound integration"
	ReferenceSecret      = "secret"
)

// EndpointBoundError is a webhook trigger on an endpoint that a person bound
// to another workflow. That binding would win, so the trigger would never fire.
type EndpointBoundError struct {
	Agent, Endpoint, Workflow string
	// Team marks a trigger of the team named Agent.
	Team bool
}

func (e *EndpointBoundError) Error() string {
	return fmt.Sprintf("agents: %s: endpoint %s already starts workflow %s", e.Agent, e.Endpoint, e.Workflow)
}

// ErrNotReleased is a run of a managed agent whose app has no release that
// includes the agent.
var ErrNotReleased = errors.New("agents: the agent is not released")

// ErrReleased is a delete of an agent its app has released.
var ErrReleased = errors.New("agents: the agent is released with its app")

// ManagedError is a change the app that manages an agent must make: App is
// that app's slug.
type ManagedError struct{ Agent, App string }

func (e *ManagedError) Error() string {
	return fmt.Sprintf("agents: %s is managed by app %s", e.Agent, e.App)
}

// UnmanagedError is a deploy that declares an agent made through the API.
type UnmanagedError struct{ Agent string }

func (e *UnmanagedError) Error() string {
	return fmt.Sprintf("agents: %s was made through the API", e.Agent)
}

// ReferenceError is a named resource a deployed agent uses that the account
// does not have, or has more than once.
type ReferenceError struct {
	Agent, Kind, Name string
	Ambiguous         bool
	// Team marks a trigger of the team named Agent.
	Team bool
}

func (e *ReferenceError) Error() string {
	return fmt.Sprintf("agents: %s: %s %q not usable (ambiguous=%t)", e.Agent, e.Kind, e.Name, e.Ambiguous)
}

// ResolveDeployment returns the version of every declared agent, by name,
// for the deployment that declares them. An agent whose content is
// unchanged keeps its version. A version made here runs nowhere until a
// deployment that pins it is released, so a deploy that fails later leaves
// nothing to undo.
func (s *Store) ResolveDeployment(ctx context.Context, t DeployTarget, declared []DeployedAgent, maxAgents int) (map[string]int, error) {
	pins := make(map[string]int, len(declared))
	if len(declared) == 0 {
		return pins, nil
	}
	err := s.locked(ctx, t.AccountID, func(tx pgx.Tx) error {
		for _, d := range declared {
			agent, err := s.deployedAgent(ctx, tx, t, d, maxAgents)
			if err != nil {
				return err
			}
			if d.Spec.Code != nil {
				pins[d.Name], err = s.codeVersion(ctx, tx, t, agent, d.Spec)
			} else if err = s.resolveNames(ctx, tx, t, &d); err == nil {
				pins[d.Name], err = s.deployedVersion(ctx, tx, t.AccountID, agent, d.Spec)
			}
			if err != nil {
				return err
			}
			if err := s.checkDeployedOffer(ctx, tx, t.AccountID, agent.ID, d.Spec.Offer, pins[d.Name]); err != nil {
				return err
			}
		}
		return s.checkDeployedOfferCount(ctx, tx, t, declared)
	})
	if err != nil {
		return nil, err
	}
	return pins, nil
}

// deployedAgent returns the declared agent, creating it when the account has
// none of that name. An agent whose app was deleted passes to this app.
func (s *Store) deployedAgent(ctx context.Context, tx pgx.Tx, t DeployTarget, d DeployedAgent, maxAgents int) (Agent, error) {
	accountID, appID := t.AccountID, t.AppID
	agent, err := s.activeAgent(ctx, tx, accountID, d.Name)
	if errors.Is(err, ErrNotFound) {
		n, err := s.q.CountActiveAgents(ctx, tx, accountID)
		if err != nil {
			return Agent{}, fmt.Errorf("count agents: %w", err)
		}
		if int(n) >= maxAgents {
			return Agent{}, &LimitError{Limit: "AgentsPerAccount", Max: maxAgents, Observed: int(n)}
		}
		row, err := s.q.InsertAgent(ctx, tx, sqlc.InsertAgentParams{AccountID: accountID, Name: d.Name, Description: d.Description, AppID: optText(appID)})
		if err != nil {
			return Agent{}, fmt.Errorf("insert deployed agent: %w", err)
		}
		return agentFrom(sqlc.GetActiveAgentRow(row)), nil
	}
	if err != nil {
		return Agent{}, err
	}
	if agent.AppID == "" {
		return Agent{}, &UnmanagedError{Agent: d.Name}
	}
	if agent.AppID != appID {
		slug, err := s.managingApp(ctx, tx, accountID, agent)
		if err != nil {
			return Agent{}, err
		}
		if slug != "" {
			return Agent{}, &ManagedError{Agent: d.Name, App: slug}
		}
	}
	if d.Spec.Code != nil {
		d.Description = agent.Description // known once the image is built
	}
	if agent.AppID != appID || !t.Preview && agent.Description != d.Description {
		if _, err := s.q.ClaimAgentForApp(ctx, tx, sqlc.ClaimAgentForAppParams{AppID: appID, Description: d.Description,
			AgentID: agent.ID, AccountID: accountID}); err != nil {
			return Agent{}, fmt.Errorf("claim deployed agent: %w", err)
		}
		agent.AppID, agent.Description = appID, d.Description
	}
	return agent, nil
}

// deployedVersion reuses the agent's version of the same content, or adds
// one. These versions do not count toward the per-agent cap: a rollback may
// need any of them, and only a changed agent makes one.
func (s *Store) deployedVersion(ctx context.Context, tx pgx.Tx, accountID string, agent Agent, spec VersionSpec) (int, error) {
	digest, err := spec.digest()
	if err != nil {
		return 0, err
	}
	found, err := s.q.AgentVersionByDigest(ctx, tx, sqlc.AgentVersionByDigestParams{AgentID: agent.ID, AccountID: accountID, SpecDigest: digest})
	if err == nil {
		return int(found), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("find version by content: %w", err)
	}
	_, version, err := s.addVersion(ctx, tx, accountID, agent, spec, digest)
	return version.Version, err
}

// digest names the version's content once its names are IDs.
func (v VersionSpec) digest() (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode agent version: %w", err)
	}
	sum := sha256.Sum256(append([]byte("gregale-agent-version-v1\n"), raw...))
	return hex.EncodeToString(sum[:]), nil
}

// resolveNames replaces the integration and bucket names of a declared agent
// with their IDs. Buckets are the deploying app's, in its scope.
func (s *Store) resolveNames(ctx context.Context, tx pgx.Tx, t DeployTarget, d *DeployedAgent) error {
	integrations := make(map[string]string, len(d.Spec.Integrations))
	for _, provider := range sortedKeys(d.Spec.Integrations) {
		name := d.Spec.Integrations[provider]
		ids, err := s.modelIntegrations(ctx, tx, t.AccountID, provider, name)
		if err != nil {
			return fmt.Errorf("find model integration: %w", err)
		}
		if len(ids) != 1 {
			return &ReferenceError{Agent: d.Name, Kind: provider + " AI integration", Name: name, Ambiguous: len(ids) > 1}
		}
		integrations[provider] = ids[0]
	}
	d.Spec.Integrations = nilIfEmpty(integrations)
	deliveries := append([]Delivery(nil), d.Spec.Deliveries...)
	for i := range deliveries {
		if deliveries[i].Type != api.AgentDeliveryBucket {
			continue
		}
		if t.AppID == "" {
			// A dev run of an agent that no app manages.
			return &ReferenceError{Agent: d.Name, Kind: ReferenceBucket, Name: deliveries[i].Bucket}
		}
		id, err := s.q.AgentBucketNamed(ctx, tx, sqlc.AgentBucketNamedParams{AccountID: t.AccountID, AppID: t.AppID, Scope: t.Scope, Name: deliveries[i].Bucket})
		if errors.Is(err, pgx.ErrNoRows) {
			return &ReferenceError{Agent: d.Name, Kind: ReferenceBucket, Name: deliveries[i].Bucket}
		}
		if err != nil {
			return fmt.Errorf("find delivery bucket: %w", err)
		}
		deliveries[i].Bucket = id
	}
	d.Spec.Deliveries = deliveries
	if err := s.resolvePolicy(ctx, tx, t.AccountID, d); err != nil {
		return err
	}
	if err := s.resolveEgress(ctx, tx, t, d); err != nil {
		return err
	}
	return s.resolveEndpoints(ctx, tx, t, d)
}

// resolveEgress requires each secret group to be linked to the agent's app or
// its project. A person who may change secrets makes that link, so pushing
// code alone cannot send another group's values to a host of its choice.
func (s *Store) resolveEgress(ctx context.Context, tx pgx.Tx, t DeployTarget, d *DeployedAgent) error {
	if d.Spec.Egress == nil {
		return nil
	}
	for _, g := range d.Spec.Egress.Groups() {
		linked := false
		if t.AppID != "" {
			var err error
			if linked, err = s.q.AgentSecretLinked(ctx, tx, sqlc.AgentSecretLinkedParams{AccountID: t.AccountID, AppID: t.AppID, GroupName: g.Group, Key: g.Key}); err != nil {
				return fmt.Errorf("find secret group value: %w", err)
			}
		}
		if !linked {
			return &ReferenceError{Agent: d.Name, Kind: ReferenceSecret, Name: g.Group + "/" + g.Key}
		}
	}
	egress := *d.Spec.Egress
	egress.AppID = t.AppID
	d.Spec.Egress = &egress
	return nil
}

// modelIntegrations are the provider's integrations of that name, or all when
// name is empty: an agent in code need not name the only one.
func (s *Store) modelIntegrations(ctx context.Context, tx pgx.Tx, accountID, provider, name string) ([]string, error) {
	if name == "" {
		return s.q.AgentModelIntegrationsOf(ctx, tx, sqlc.AgentModelIntegrationsOfParams{AccountID: accountID, AiProvider: provider})
	}
	return s.q.AgentModelIntegrationsNamed(ctx, tx, sqlc.AgentModelIntegrationsNamedParams{AccountID: accountID, Name: name, AiProvider: provider})
}

// resolveEndpoints replaces the endpoint each webhook trigger names with the
// source of that endpoint's events. Endpoints are the deploying app's.
func (s *Store) resolveEndpoints(ctx context.Context, tx pgx.Tx, t DeployTarget, d *DeployedAgent) (err error) {
	d.Spec.Triggers, err = s.endpointTriggers(ctx, tx, t.AccountID, t.AppID, d.Name, false, d.Spec.Triggers)
	return err
}

// endpointTriggers returns the triggers with their endpoints resolved. owner
// is the agent or team that declares them.
func (s *Store) endpointTriggers(ctx context.Context, tx pgx.Tx, accountID, appID, owner string, team bool, declared []api.AgentTrigger) ([]api.AgentTrigger, error) {
	triggers := append([]api.AgentTrigger(nil), declared...)
	for i := range triggers {
		name := triggers[i].Endpoint
		if triggers[i].Kind != api.AgentTriggerWebhook {
			continue
		}
		endpoint, err := s.q.AgentInboundEndpointNamed(ctx, tx, sqlc.AgentInboundEndpointNamedParams{AccountID: accountID, AppID: appID, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &ReferenceError{Agent: owner, Kind: ReferenceEndpoint, Name: name, Team: team}
		}
		if err != nil {
			return nil, fmt.Errorf("find inbound endpoint: %w", err)
		}
		if endpoint.BoundWorkflow != "" {
			return nil, &EndpointBoundError{Agent: owner, Endpoint: name, Workflow: endpoint.BoundWorkflow, Team: team}
		}
		trigger := *triggers[i].Workflow.Trigger
		trigger.Source = api.InboundWebhookEventSource(endpoint.Provider, endpoint.ID)
		triggers[i].Workflow.Trigger = &trigger
	}
	return triggers, nil
}

// managingApp is the slug of the app that manages the agent; empty when none
// does, or when that app was deleted.
func (s *Store) managingApp(ctx context.Context, tx pgx.Tx, accountID string, agent Agent) (string, error) {
	if agent.AppID == "" {
		return "", nil
	}
	slug, err := s.q.AgentManagingApp(ctx, tx, sqlc.AgentManagingAppParams{AppID: agent.AppID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read managing app: %w", err)
	}
	return slug, nil
}

// deletable refuses to delete an agent its app has released: the next run
// its release starts would fail.
func (s *Store) deletable(ctx context.Context, tx pgx.Tx, accountID string, agent Agent) error {
	app, err := s.managingApp(ctx, tx, accountID, agent)
	if err != nil || app == "" {
		return err
	}
	version, err := s.q.ReleasedAgentVersion(ctx, tx, sqlc.ReleasedAgentVersionParams{AppID: agent.AppID, Name: agent.Name})
	if err != nil {
		return fmt.Errorf("read released version: %w", err)
	}
	if version > 0 {
		return ErrReleased
	}
	return nil
}

// takeVersion is the version the run being admitted gets when it names none.
// It counts the run in a rollout, so only admission calls it; runnableVersions
// answers without counting. The released
// version is read from the app's deployments, never stored, so releasing or
// rolling back the app is all it takes to change it (ADR-20261223120000 §2).
// While that version rolls out, only its share of the runs gets it (§11).
func (s *Store) takeVersion(ctx context.Context, tx pgx.Tx, agent Agent, accountID, deploymentID string) (versionChoice, error) {
	none := versionChoice{}
	if agent.AppID == "" {
		return versionChoice{number: agent.LatestVersion}, nil
	}
	app, err := s.managingApp(ctx, tx, accountID, agent)
	if err != nil {
		return none, err
	}
	if app == "" {
		return none, ErrNotReleased
	}
	if deploymentID != "" {
		pin, err := s.q.DeploymentAgentVersion(ctx, tx, sqlc.DeploymentAgentVersionParams{DeploymentID: deploymentID, AppID: agent.AppID, Name: agent.Name})
		if err == nil && pin.Version > 0 {
			return s.deploymentVersion(ctx, tx, agent, accountID, int(pin.Version), pin.Production)
		}
		if err == nil {
			version, err := s.adoptedVersion(ctx, tx, agent, deploymentID)
			return versionChoice{number: version}, err
		}
		// Another app's workflow runs the released version.
		if !errors.Is(err, pgx.ErrNoRows) {
			return none, fmt.Errorf("read deployment's agent version: %w", err)
		}
	}
	released, err := s.releasedVersion(ctx, tx, agent)
	if err != nil {
		return none, err
	}
	return s.rolloutVersion(ctx, tx, accountID, agent.ID, released)
}

// releasedVersion is the version a managed agent's app has released, or the
// one it was adopted with before the app's next release.
func (s *Store) releasedVersion(ctx context.Context, tx pgx.Tx, agent Agent) (int, error) {
	version, err := s.q.ReleasedAgentVersion(ctx, tx, sqlc.ReleasedAgentVersionParams{AppID: agent.AppID, Name: agent.Name})
	if err != nil {
		return 0, fmt.Errorf("read released version: %w", err)
	}
	if version > 0 {
		return int(version), nil
	}
	return s.adoptedVersion(ctx, tx, agent, "")
}

// runnableVersions are the versions a run that names none can get now: one,
// or the new and the old one while the new one rolls out. It writes nothing.
func (s *Store) runnableVersions(ctx context.Context, tx pgx.Tx, agent Agent, accountID string) ([]int, error) {
	if agent.AppID == "" {
		return []int{agent.LatestVersion}, nil
	}
	app, err := s.managingApp(ctx, tx, accountID, agent)
	if err != nil {
		return nil, err
	}
	if app == "" {
		return nil, ErrNotReleased
	}
	released, err := s.releasedVersion(ctx, tx, agent)
	if err != nil {
		return nil, err
	}
	at, err := s.q.AgentRolloutPosition(ctx, tx, sqlc.AgentRolloutPositionParams{Version: int32(released), AgentID: agent.ID, AccountID: accountID})
	if err != nil {
		return nil, fmt.Errorf("read rollout position: %w", err)
	}
	return rolloutVersions(at, released)
}

// deploymentVersion is the version a run started by one deployment gets: the
// one it pins, unless that is the released one and still rolls out (§11). A
// deployment of another environment always gets its own.
func (s *Store) deploymentVersion(ctx context.Context, tx pgx.Tx, agent Agent, accountID string, pinned int, production bool) (versionChoice, error) {
	own := versionChoice{number: pinned, fixed: true}
	if !production {
		return own, nil
	}
	released, err := s.q.ReleasedAgentVersion(ctx, tx, sqlc.ReleasedAgentVersionParams{AppID: agent.AppID, Name: agent.Name})
	if err != nil {
		return own, fmt.Errorf("read released version: %w", err)
	}
	if int(released) != pinned {
		return own, nil
	}
	return s.rolloutVersion(ctx, tx, accountID, agent.ID, pinned)
}

// adoptedVersion is the version an adopted agent runs until its app releases
// a deployment made after the adoption (§7), so handing an agent to an app
// breaks no caller before the app's next deploy.
func (s *Store) adoptedVersion(ctx context.Context, tx pgx.Tx, agent Agent, deploymentID string) (int, error) {
	version, err := s.q.AdoptedAgentVersion(ctx, tx, sqlc.AdoptedAgentVersionParams{AgentID: agent.ID, DeploymentID: optText(deploymentID)})
	if err != nil {
		return 0, fmt.Errorf("read adopted version: %w", err)
	}
	if version == 0 {
		return 0, ErrNotReleased
	}
	return int(version), nil
}

// Adopt hands an agent made through the API to an app, whose gregale.yaml
// manages it from the app's next deploy (§7). Doing it again changes nothing.
func (s *Store) Adopt(ctx context.Context, accountID, name, appID string) (Agent, error) {
	var agent Agent
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		var err error
		if agent, err = s.activeAgent(ctx, tx, accountID, name); err != nil || agent.AppID == appID {
			return err
		}
		slug, err := s.managingApp(ctx, tx, accountID, agent)
		if err != nil {
			return err
		}
		if slug != "" {
			return &ManagedError{Agent: name, App: slug}
		}
		if agent.LatestVersion == 0 {
			return ErrNotFound
		}
		if _, err := s.q.AdoptAgent(ctx, tx, sqlc.AdoptAgentParams{AppID: appID, AgentID: agent.ID, AccountID: accountID}); err != nil {
			return fmt.Errorf("adopt agent: %w", err)
		}
		agent.AppID = appID
		return nil
	})
	return agent, err
}
