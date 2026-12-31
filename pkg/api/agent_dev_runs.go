package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Dev runs (ADR-20261223120000 §7): `gregale agent dev` runs one agent of a
// gregale.yaml that is not deployed, with local working files.

// AgentDevSourceRetention is how long uploaded working files are kept after
// the last dev run that used them.
const AgentDevSourceRetention = 24 * time.Hour

// AgentDevSourceSweepInterval is how often apid looks for files past it.
const AgentDevSourceSweepInterval = 10 * time.Minute

// AgentImageRetention is how long an image built for an agent is kept after
// the last deploy or dev run that used it, once no release can run it.
const AgentImageRetention = 24 * time.Hour

// AgentImageEvictIdle is how long an image of a full account must be unused
// before another takes its place. A deploy marks its images used before its
// release refers to them, and creating the release takes far less than this.
const AgentImageEvictIdle = 10 * time.Minute

// AgentImageSweepInterval is how often apid looks for images past it.
const AgentImageSweepInterval = 10 * time.Minute

const (
	// CodeAgentDevSourceMissing: a dev run names working files that are not
	// uploaded, or were removed; upload them and try again.
	CodeAgentDevSourceMissing = "agent_dev_source_missing"
	// CodeAgentImageMissing: the agent's image has not been built from these
	// files; upload the build folder and name it in build_source_sha256.
	CodeAgentImageMissing = "agent_image_missing"
	// CodeAgentImageBuilding: the image is being built; try again shortly.
	CodeAgentImageBuilding = "agent_image_building"
	// CodeAgentImageFailed: the agent's image could not be built.
	CodeAgentImageFailed = "agent_image_failed"
	// CodeAgentDefinitionInvalid: the settings in an agent's code cannot be
	// used, so its release failed.
	CodeAgentDefinitionInvalid = "agent_definition_invalid"
	// AgentRunTriggerDev marks a run of `gregale agent dev`.
	AgentRunTriggerDev = "dev"
)

// CreateAgentDevRunRequest starts a dev run of the agent the path names.
type CreateAgentDevRunRequest struct {
	// Manifest is the gregale.yaml that declares the agent, and Prompt the
	// text of the agent's prompt file.
	Manifest string `json:"manifest"`
	Prompt   string `json:"prompt"`
	// App is the app whose buckets the manifest names; empty takes the app
	// that manages the agent.
	App string `json:"app,omitempty"`
	// Deliver keeps the agent's deliveries; without it the run makes none.
	Deliver bool            `json:"deliver,omitempty"`
	Inputs  json.RawMessage `json:"inputs,omitempty"`
	// SourceSHA256 names uploaded working files. A run takes them, or a
	// checkout, not both.
	SourceSHA256 string             `json:"source_sha256,omitempty"`
	Checkout     *AgentCheckout     `json:"checkout,omitempty"`
	GitHub       *AgentGitHubTarget `json:"github,omitempty"`
	// BuildDigest names the content of harness.build (pkg/agentimage), and
	// BuildSourceSHA256 its uploaded files, needed only while Gregale has no
	// image of that content.
	BuildDigest       string `json:"build_digest,omitempty"`
	BuildSourceSHA256 string `json:"build_source_sha256,omitempty"`
	// Definition is what the code of an agent written in TypeScript says about
	// it, as its build on the caller's machine wrote it (ADR-20261226200000).
	// BuildDigest and BuildSourceSHA256 are then about the folder of its
	// package.json, and CodeFile is the agent's file in that folder.
	Definition json.RawMessage `json:"definition,omitempty"`
	CodeFile   string          `json:"code_file,omitempty"`
	// AllowTools names tools in the agent's own code that act and that this
	// run may call. Without its name such a tool is refused, unless its code
	// asks a person before each call (ADR-20261226200000 §5).
	AllowTools []string `json:"allow_tools,omitempty"`
	// Test runs one test case: the run has only the tools a release's test
	// run has, and makes no deliveries.
	Test *AgentDevTest `json:"test,omitempty"`
	// ReplayOf is a past run of the agent whose prompt, inputs, checkout and
	// context this run starts from. It is a test run, with Test's tools.
	ReplayOf string `json:"replay_of,omitempty"`
}

// AgentRunInputs is what a run was started with.
type AgentRunInputs struct {
	// Prompt is the run's own prompt, if it had one beside its agent's.
	Prompt *string         `json:"prompt,omitempty"`
	Inputs json.RawMessage `json:"inputs"`
}

// AgentDevTest is the test case a dev run is for.
type AgentDevTest struct {
	AllowTools []string `json:"allow_tools,omitempty"`
}

// AgentDevSource is a stored archive of working files.
type AgentDevSource struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// CreateAgentDevRun starts a dev run. A run whose working files are not
// uploaded answers CodeAgentDevSourceMissing.
func (c *Client) CreateAgentDevRun(ctx context.Context, agent string, req CreateAgentDevRunRequest) (AgentRun, error) {
	var out AgentRun
	return out, c.do(ctx, http.MethodPost, "/v1/agents/"+url.PathEscape(agent)+"/dev-runs", req, &out)
}

// UploadAgentDevSource stores a gzip-compressed tar of working files. digest
// is the lowercase SHA-256 of its size bytes.
func (c *Client) UploadAgentDevSource(ctx context.Context, agent string, body io.Reader, size int64, digest string) (AgentDevSource, error) {
	var out AgentDevSource
	if body == nil || size <= 0 {
		return out, errors.New("an archive of working files requires a positive content length")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut,
		c.baseURL+"/v1/agents/"+url.PathEscape(agent)+"/dev-sources/"+url.PathEscape(digest), body)
	if err != nil {
		return out, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/gzip")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	client := *c.uploadHTTP()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return out, c.doReq(&client, req, &out)
}

// GetAgent reads an agent with its latest version.
func (c *Client) GetAgent(ctx context.Context, name string) (Agent, error) {
	var out Agent
	return out, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(name), nil, &out)
}

// ListAgents reads a page of agents by name, after the given name.
func (c *Client) ListAgents(ctx context.Context, after string) (AgentList, error) {
	path := "/v1/agents"
	if after != "" {
		path += "?after=" + url.QueryEscape(after)
	}
	var out AgentList
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetAgentRun reads one run.
func (c *Client) GetAgentRun(ctx context.Context, id string) (AgentRun, error) {
	var out AgentRun
	return out, c.do(ctx, http.MethodGet, "/v1/agent-runs/"+url.PathEscape(id), nil, &out)
}

// ListAgentRuns reads a page of an agent's runs, newest first, from before
// the given run.
func (c *Client) ListAgentRuns(ctx context.Context, agent, before string) (AgentRunList, error) {
	q := url.Values{"agent": {agent}}
	if before != "" {
		q.Set("before", before)
	}
	var out AgentRunList
	return out, c.do(ctx, http.MethodGet, "/v1/agent-runs?"+q.Encode(), nil, &out)
}

// GetAgentRunInputs reads what a run was started with.
func (c *Client) GetAgentRunInputs(ctx context.Context, id string) (AgentRunInputs, error) {
	var out AgentRunInputs
	return out, c.do(ctx, http.MethodGet, "/v1/agent-runs/"+url.PathEscape(id)+"/inputs", nil, &out)
}

// GetAgentRunOutputs reads a finished run's result, files and log tail.
func (c *Client) GetAgentRunOutputs(ctx context.Context, id string) (AgentRunOutputs, error) {
	var out AgentRunOutputs
	return out, c.do(ctx, http.MethodGet, "/v1/agent-runs/"+url.PathEscape(id)+"/outputs", nil, &out)
}

// GetAgentRunOutputFile reads the contents of one of a run's output files.
func (c *Client) GetAgentRunOutputFile(ctx context.Context, id, name string) ([]byte, error) {
	var out bytes.Buffer
	_, err := c.streamRealtimeRelease(ctx, "/v1/agent-runs/"+url.PathEscape(id)+"/outputs/files/"+url.PathEscape(name), &out, nil)
	return out.Bytes(), err
}

// ChooseAgentRunWinner makes a candidate the winner of a run that fanned out
// and has ended.
func (c *Client) ChooseAgentRunWinner(ctx context.Context, id string, req ChooseAgentRunWinnerRequest) (AgentRun, error) {
	var out AgentRun
	return out, c.do(ctx, http.MethodPost, "/v1/agent-runs/"+url.PathEscape(id)+"/winner", req, &out)
}

// CancelAgentRun asks a run to stop.
func (c *Client) CancelAgentRun(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/agent-runs/"+url.PathEscape(id), nil, nil)
}

// StreamAgentRunEvents follows a run's timeline after an event until the run
// ends. The caller closes the stream and continues from its last event.
func (c *Client) StreamAgentRunEvents(ctx context.Context, id, after string) (io.ReadCloser, error) {
	path := "/v1/agent-runs/" + url.PathEscape(id) + "/events"
	if after != "" {
		path += "?after=" + url.QueryEscape(after)
	}
	return c.stream(ctx, path)
}

// AdoptAgentRequest hands an agent made through the API to an app
// (ADR-20261223120000 §7).
type AdoptAgentRequest struct {
	App string `json:"app"`
}

// AdoptAgentResponse names the version that runs keep until the app's first
// release after the adoption.
type AdoptAgentResponse struct {
	Agent   string `json:"agent"`
	App     string `json:"app"`
	Version int    `json:"version"`
}

// AdoptAgent hands an agent made through the API to an app.
func (c *Client) AdoptAgent(ctx context.Context, agent, app string) (AdoptAgentResponse, error) {
	var out AdoptAgentResponse
	return out, c.do(ctx, http.MethodPost, "/v1/agents/"+url.PathEscape(agent)+"/adoption", AdoptAgentRequest{App: app}, &out)
}

// DeploymentAgentTests reads the agent test cases of a deployment.
func (c *Client) DeploymentAgentTests(ctx context.Context, deployment string) (DeploymentAgentTests, error) {
	var out DeploymentAgentTests
	return out, c.do(ctx, http.MethodGet, "/v1/agent-tests/"+url.PathEscape(deployment), nil, &out)
}
