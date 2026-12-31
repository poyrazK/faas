package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Web agents: agents for websites that Gregale creates without a CLI, and
// whose settings change without a deploy (ADR-20261223163000 decisions 14
// and 15).

// WebAgentAnswer is a question visitors ask and the answer the agent gives.
type WebAgentAnswer struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// WebAgentSettings are the settings a running agent picks up by itself. An
// empty one means the agent's own files decide.
type WebAgentSettings struct {
	Name         string `json:"name,omitempty"`
	Greeting     string `json:"greeting,omitempty"`
	Color        string `json:"color,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	Model        string `json:"model,omitempty"`
	// AllowedOrigins are the sites that may show the chat.
	AllowedOrigins []string         `json:"allowed_origins,omitempty"`
	Answers        []WebAgentAnswer `json:"answers,omitempty"`
}

// WebAgentSettingsChange changes the settings it names and keeps the others.
// An empty value gives a setting back to the agent's files.
type WebAgentSettingsChange struct {
	Name           *string           `json:"name,omitempty"`
	Greeting       *string           `json:"greeting,omitempty"`
	Color          *string           `json:"color,omitempty"`
	Instructions   *string           `json:"instructions,omitempty"`
	Model          *string           `json:"model,omitempty"`
	AllowedOrigins *[]string         `json:"allowed_origins,omitempty"`
	Answers        *[]WebAgentAnswer `json:"answers,omitempty"`
}

// CreateWebAgentRequest creates an agent for a website. It needs an Anthropic
// key or an existing Anthropic AI integration.
type CreateWebAgentRequest struct {
	// Site is the website's address, such as https://www.example.com.
	Site string `json:"site"`
	// Name is the app's name; without one it comes from the site's.
	Name          string `json:"name,omitempty"`
	AnthropicKey  string `json:"anthropic_key,omitempty"`
	IntegrationID string `json:"integration_id,omitempty"`
	// KeyLater creates the agent before its key is there. It answers visitors
	// once its owner has entered one: see RequestWebAgentKey.
	KeyLater bool `json:"key_later,omitempty"`
	// SkipSite leaves the site's pages unread.
	SkipSite bool                   `json:"skip_site,omitempty"`
	Settings WebAgentSettingsChange `json:"settings"`
	// The caps of the agent's own integration. An existing integration keeps
	// the caps it has.
	DailyCostLimitMillicents *int64 `json:"daily_cost_limit_millicents,omitempty"`
	VisitorDailyTokenLimit   *int64 `json:"visitor_daily_token_limit,omitempty"`
}

// WebAgentSite is what the agent knows of its website.
type WebAgentSite struct {
	URL    string     `json:"url"`
	Pages  int        `json:"pages"`
	More   bool       `json:"more"` // the site has pages beyond the limit
	ReadAt *time.Time `json:"read_at,omitempty"`
}

// WebAgent is one agent.
type WebAgent struct {
	App       string `json:"app"`
	URL       string `json:"url"`
	ScriptTag string `json:"script_tag"`
	// Hosted is set when Gregale deployed the agent itself, so it can also
	// update it.
	Hosted   bool             `json:"hosted"`
	Revision int64            `json:"revision"`
	Settings WebAgentSettings `json:"settings"`
	Site     *WebAgentSite    `json:"site,omitempty"`
	// SeenRevision and SeenAt say what the running agent last picked up. An
	// agent nobody visits sleeps, and picks the settings up when it wakes.
	SeenRevision int64      `json:"seen_revision,omitempty"`
	SeenAt       *time.Time `json:"seen_at,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
	// The fields below are set by the calls that create or update an agent.
	IntegrationID string `json:"integration_id,omitempty"`
	DeploymentID  string `json:"deployment_id,omitempty"`
	// NeedsKey is set when the agent cannot answer until its key is entered.
	NeedsKey bool `json:"needs_key,omitempty"`
	// SiteError says why the site could not be read; the agent works without.
	SiteError string `json:"site_error,omitempty"`
}

// WebAgentVersion is one earlier state of the settings.
type WebAgentVersion struct {
	Revision   int64            `json:"revision"`
	Settings   WebAgentSettings `json:"settings"`
	ReplacedAt time.Time        `json:"replaced_at"`
}

// WebAgentVersionList holds the earlier settings, latest first.
type WebAgentVersionList struct {
	Items []WebAgentVersion `json:"items"`
}

// ReadWebAgentSiteRequest names the site to read; empty means the last one.
type ReadWebAgentSiteRequest struct {
	URL string `json:"url,omitempty"`
}

// WebAgentPage is one page the agent searches.
type WebAgentPage struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Text  string `json:"text,omitempty"`
	Bytes int    `json:"bytes,omitempty"`
}

// WebAgentPageList lists the pages without their text.
type WebAgentPageList struct {
	Items []WebAgentPage `json:"items"`
}

// WebAgentLive is what a running agent reads.
type WebAgentLive struct {
	Settings WebAgentSettings `json:"settings"`
	Pages    []WebAgentPage   `json:"pages"`
}

// WebAgentTest is a question to ask the agent before visitors get a change
// (ADR-20261223163000 decision 16).
type WebAgentTest struct {
	Question string `json:"question"`
	// Expect says in words what a good answer has. Without it, the agent must
	// answer the question instead of saying that it does not know.
	Expect string `json:"expect,omitempty"`
}

// WebAgentTestList holds an agent's tests.
type WebAgentTestList struct {
	Items []WebAgentTest `json:"items"`
}

// The states of a test run, and of one question in it. A question without a
// state waits for its answer.
const (
	WebAgentTestQueued  = "queued"
	WebAgentTestRunning = "running"
	WebAgentTestPassed  = "passed"
	WebAgentTestFailed  = "failed"
	WebAgentTestError   = "error" // it could not be finished
)

// StartWebAgentTestRequest asks the agent every test with changed settings.
// Visitors do not get them.
type StartWebAgentTestRequest struct {
	// Settings is the change to test; empty tests the settings visitors get.
	Settings WebAgentSettingsChange `json:"settings"`
	// Publish gives visitors the change when every test passes.
	Publish bool `json:"publish,omitempty"`
}

// WebAgentTestResult is one question's outcome.
type WebAgentTestResult struct {
	WebAgentTest
	State  string `json:"state,omitempty"`
	Answer string `json:"answer,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// WebAgentTestRun is one run of the tests.
type WebAgentTestRun struct {
	ID       string               `json:"id"`
	State    string               `json:"state"`
	Results  []WebAgentTestResult `json:"results"`
	Settings WebAgentSettings     `json:"settings"`
	// Revision is the one the tested change was made from.
	Revision int64 `json:"revision"`
	Publish  bool  `json:"publish"`
	// PublishedRevision is set once visitors get the tested settings.
	PublishedRevision int64 `json:"published_revision,omitempty"`
	// Detail says why a run could not finish or its change was not published.
	Detail     string     `json:"detail,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// WebAgentTestRunList holds the latest runs, newest first.
type WebAgentTestRunList struct {
	Items []WebAgentTestRun `json:"items"`
}

// WebAgentTestJob is what the agent reads to do a run.
type WebAgentTestJob struct {
	WebAgentLive
	ID string `json:"id"`
	// URL is the agent's own public address.
	URL   string         `json:"url"`
	Tests []WebAgentTest `json:"tests"`
}

// WebAgentTestReport is one result the agent sends.
type WebAgentTestReport struct {
	Index  int    `json:"index"`
	State  string `json:"state"`
	Answer string `json:"answer,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// WebAgentKeyName is what the page and GetSecretEntryStatus call that key.
const WebAgentKeyName = "Anthropic API key"

// WebAgentKeyRequest asks for a page on which the owner enters the agent's
// Anthropic key.
type WebAgentKeyRequest struct {
	// Reason is shown on the page; at most 280 characters.
	Reason string `json:"reason"`
}

func webAgentPath(slug, rest string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/web-agent" + rest
}

// CreateWebAgent creates an agent for a website and deploys it. Repeating the
// call continues where an earlier one stopped.
func (c *Client) CreateWebAgent(ctx context.Context, req CreateWebAgentRequest) (WebAgent, error) {
	var out WebAgent
	return out, c.do(ctx, http.MethodPost, "/v1/web-agents", req, &out)
}

// GetWebAgent returns an app's agent settings.
func (c *Client) GetWebAgent(ctx context.Context, slug string) (WebAgent, error) {
	var out WebAgent
	return out, c.do(ctx, http.MethodGet, webAgentPath(slug, ""), nil, &out)
}

// ChangeWebAgent changes the settings the request names.
func (c *Client) ChangeWebAgent(ctx context.Context, slug string, req WebAgentSettingsChange) (WebAgent, error) {
	var out WebAgent
	return out, c.do(ctx, http.MethodPatch, webAgentPath(slug, ""), req, &out)
}

// ListWebAgentVersions returns the earlier settings.
func (c *Client) ListWebAgentVersions(ctx context.Context, slug string) (WebAgentVersionList, error) {
	var out WebAgentVersionList
	return out, c.do(ctx, http.MethodGet, webAgentPath(slug, "/versions"), nil, &out)
}

// RestoreWebAgent makes earlier settings the current ones.
func (c *Client) RestoreWebAgent(ctx context.Context, slug string, revision int64) (WebAgent, error) {
	var out WebAgent
	return out, c.do(ctx, http.MethodPost, webAgentPath(slug, "/versions/"+strconv.FormatInt(revision, 10)+"/restore"), nil, &out)
}

// ReadWebAgentSite reads the agent's website again, or another one.
func (c *Client) ReadWebAgentSite(ctx context.Context, slug string, req ReadWebAgentSiteRequest) (WebAgent, error) {
	var out WebAgent
	return out, c.do(ctx, http.MethodPost, webAgentPath(slug, "/site"), req, &out)
}

// ForgetWebAgentSite deletes the pages read from the agent's website.
func (c *Client) ForgetWebAgentSite(ctx context.Context, slug string) error {
	return c.do(ctx, http.MethodDelete, webAgentPath(slug, "/site"), nil, nil)
}

// ListWebAgentPages lists the pages the agent searches.
func (c *Client) ListWebAgentPages(ctx context.Context, slug string) (WebAgentPageList, error) {
	var out WebAgentPageList
	return out, c.do(ctx, http.MethodGet, webAgentPath(slug, "/site/pages"), nil, &out)
}

// UpdateWebAgent deploys the newest starter to an agent Gregale deployed.
func (c *Client) UpdateWebAgent(ctx context.Context, slug string) (WebAgent, error) {
	var out WebAgent
	return out, c.do(ctx, http.MethodPost, webAgentPath(slug, "/update"), nil, &out)
}

// GetWebAgentTests returns the agent's tests.
func (c *Client) GetWebAgentTests(ctx context.Context, slug string) (WebAgentTestList, error) {
	var out WebAgentTestList
	return out, c.do(ctx, http.MethodGet, webAgentPath(slug, "/tests"), nil, &out)
}

// SetWebAgentTests replaces the agent's tests.
func (c *Client) SetWebAgentTests(ctx context.Context, slug string, req WebAgentTestList) (WebAgentTestList, error) {
	var out WebAgentTestList
	return out, c.do(ctx, http.MethodPut, webAgentPath(slug, "/tests"), req, &out)
}

// StartWebAgentTest starts a run of the tests.
func (c *Client) StartWebAgentTest(ctx context.Context, slug string, req StartWebAgentTestRequest) (WebAgentTestRun, error) {
	var out WebAgentTestRun
	return out, c.do(ctx, http.MethodPost, webAgentPath(slug, "/test-runs"), req, &out)
}

// GetWebAgentTestRun returns one run.
func (c *Client) GetWebAgentTestRun(ctx context.Context, slug, run string) (WebAgentTestRun, error) {
	var out WebAgentTestRun
	return out, c.do(ctx, http.MethodGet, webAgentPath(slug, "/test-runs/"+url.PathEscape(run)), nil, &out)
}

// ListWebAgentTestRuns returns the latest runs.
func (c *Client) ListWebAgentTestRuns(ctx context.Context, slug string) (WebAgentTestRunList, error) {
	var out WebAgentTestRunList
	return out, c.do(ctx, http.MethodGet, webAgentPath(slug, "/test-runs"), nil, &out)
}

// RequestWebAgentKey opens a one-time page for the agent's Anthropic key.
// Follow it with GetSecretEntryStatus.
func (c *Client) RequestWebAgentKey(ctx context.Context, slug string, req WebAgentKeyRequest) (SecretEntryResponse, error) {
	var out SecretEntryResponse
	return out, c.do(ctx, http.MethodPost, webAgentPath(slug, "/key-requests"), req, &out)
}
