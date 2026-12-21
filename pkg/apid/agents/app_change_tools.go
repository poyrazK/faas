// adr: 20261216093500
package agents

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/redact"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	planDeployment    = "gregale_plan_deployment"
	requestDeployment = "gregale_request_deployment"
	planScaling       = "gregale_plan_scaling"
	requestScaling    = "gregale_request_scaling"
	planEnv           = "gregale_plan_env_change"
	requestEnv        = "gregale_request_env_change"
	deployRoute       = "POST /v1/apps/{slug}/deployments"
	scaleRoute        = "PATCH /v1/apps/{slug}"
	envRoute          = "POST /v1/apps/{slug}/env/batch"
	reviewRoute       = "GET /v1/apps/{slug}/release-review"
	revisionsRoute    = "GET /v1/apps/{slug}/config/revisions"
)

type AppChanges struct {
	Store interface {
		state.ReleaseReviewStore
		state.EnvBatchReceiptReader
		DeploymentSubmission(context.Context, string, string) (api.DeploymentSubmissionReceipt, error)
		ListConfigRevisions(context.Context, string, string, int) ([]state.ConfigRevision, error)
		AppByID(context.Context, string) (state.App, error)
	}
	PublicKeys map[string]bool
	Releases   *ReleaseTools
	Policy     func(*state.ScalingPolicy) *api.ScalingPolicy
	CheckScale func(state.Account, state.App, *api.UpdateAppRequest) *api.Problem
}

func (a *AppChanges) tools() []rapTool {
	var tools []rapTool
	pair := func(plan, request, description string, fields map[string]any, required ...string) {
		fields["app"] = map[string]any{"type": "string", "description": "Standalone personal app slug. Defaults to the inbox app."}
		tools = append(tools, objectTool(plan, "Preview only. "+description+" Keep review_id for the request.", fields, required...))
		args := map[string]any{"review_id": map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$"}, "approval_id": map[string]any{"type": "string", "format": "uuid"}}
		for k, v := range fields {
			args[k] = v
		}
		tools = append(tools, objectTool(request, description+" Supply the same inputs and review_id to request owner approval. Resume in a new call with approval_id. Never resubmit an unknown result.", args, append(required, "review_id")...))
	}
	pair(planDeployment, requestDeployment, "Stage a digest-pinned image at zero traffic. No promotion.", map[string]any{"image": map[string]any{"type": "string", "maxLength": 180}}, "image")
	pair(planScaling, requestScaling, "Change autoscaling bounds while preserving existing targets and schedules. May change costs.", map[string]any{
		"min_instances": map[string]any{"type": "integer", "minimum": 0}, "max_instances": map[string]any{"type": "integer", "minimum": 1},
	}, "min_instances", "max_instances")
	if len(a.PublicKeys) > 0 {
		pair(planEnv, requestEnv, "Set or delete one approved public configuration key. Values are visible to reviewers. Never send secrets.", map[string]any{
			"key": map[string]any{"type": "string", "maxLength": 64}, "action": map[string]any{"type": "string", "enum": []string{"set", "delete"}},
			"value": map[string]any{"type": "string", "maxLength": 64, "description": "Required for set. Omit for delete."},
		}, "key", "action")
	}
	if a.Releases != nil {
		tools = append(tools, releaseTools()...)
	}
	return tools
}

type changeArgs struct {
	App        string `json:"app,omitempty"`
	Review     string `json:"review_id,omitempty"`
	Approval   string `json:"approval_id,omitempty"`
	Image      string `json:"image,omitempty"`
	Min        *int   `json:"min_instances,omitempty"`
	Max        *int   `json:"max_instances,omitempty"`
	Key        string `json:"key,omitempty"`
	Action     string `json:"action,omitempty"`
	Value      string `json:"value,omitempty"`
	Deployment string `json:"deployment_id,omitempty"`
	Attempt    string `json:"attempt_id,omitempty"`
	Path       string `json:"path,omitempty"`
	Offset     int    `json:"offset,omitempty"`
}

var publicValue = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]{0,63}$`)

// Validate exact field names before decoding. The JSON decoder otherwise
// accepts case aliases, duplicates and nulls in reviewed requests.
func changeFields(raw json.RawMessage, schema map[string]any) (map[string]bool, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	props := schema["properties"].(map[string]any)
	found := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		var v json.RawMessage
		if err != nil || !ok || props[key] == nil || found[key] || d.Decode(&v) != nil || string(v) == "null" {
			return nil, false
		}
		found[key] = true
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') {
		return nil, false
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, false
	}
	required, _ := schema["required"].([]string)
	for _, k := range required {
		if !found[k] {
			return nil, false
		}
	}
	return found, true
}

func (a *AppChanges) parse(inv rapInvocation) (changeArgs, bool) {
	var args changeArgs
	for _, tool := range a.tools() {
		if inv.Operation != tool.Name {
			continue
		}
		fields, ok := changeFields(inv.Arguments, tool.InputSchema)
		if !ok || json.Unmarshal(inv.Arguments, &args) != nil || fields["app"] && !api.ValidAppSlug(args.App) ||
			fields["approval_id"] && !eventUUID(args.Approval) {
			return args, false
		}
		if fields["review_id"] {
			d, err := hex.DecodeString(args.Review)
			if err != nil || len(d) != 32 || strings.ToLower(args.Review) != args.Review {
				return args, false
			}
		}
		switch inv.Operation {
		case listDeployments, getDeployment, requestResponse, planPromotion, requestPromotion, getPromotion:
			return args, validReleaseArgs(inv.Operation, args)
		case planDeployment, requestDeployment:
			return args, len(args.Image) <= 180 && api.ValidDeploymentImage(args.Image)
		case planScaling, requestScaling:
			return args, args.Min != nil && args.Max != nil && *args.Min >= 0 && *args.Max > 0 && *args.Min <= *args.Max
		case planEnv, requestEnv:
			if !a.PublicKeys[args.Key] || len(args.Key) > 64 || api.ValidateEnvKey(args.Key) != nil {
				return args, false
			}
			if args.Action == "delete" {
				return args, !fields["value"]
			}
			_, matches := redact.New(64).Apply(args.Value)
			return args, args.Action == "set" && publicValue.MatchString(args.Value) && len(matches) == 0
		}
	}
	return args, false
}

func (h *Handler) appChange(ctx context.Context, g CallbackToken, inv rapInvocation, c *CallbackCaller) *api.Problem {
	if c == nil {
		return api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Agent key required", "Production changes require an authorized personal agent key.")
	}
	o := h.Observations
	if o == nil || o.Changes == nil || c.Production == nil || c.Production.Apply == nil || c.Observe == nil || c.AppID != "" || c.Account.ID != g.AccountID {
		return h.answerTool(ctx, g, inv, "Production change unavailable.")
	}
	args, ok := o.Changes.parse(inv)
	if !ok || !validMCPCallIDs(inv) {
		return h.answerTool(ctx, g, inv, "Invalid or unavailable production change. Use only approved public settings.")
	}
	work, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ep, err := h.Inbox.ManagedRealtimeEndpointByID(work, g.EndpointID)
	if err != nil || !ep.Enabled || !c.owns(ep) {
		return errCallbackGone
	}
	app, err := o.resolve(work, c, ep, args.App)
	if err != nil || app.ProjectID != "" || state.IsAPISandbox(app) {
		return h.answerTool(ctx, g, inv, "Production change unavailable.")
	}
	org, err := c.personalProduction(work, app, g)
	if err != nil {
		return h.answerTool(ctx, g, inv, "Production change unavailable.")
	}
	result, err := h.reviewChange(work, c, app, org, g, inv, args)
	if err != nil {
		return h.answerTool(ctx, g, inv, "Production change unavailable. Check authorization and the original review before retrying.")
	}
	return h.reportEvidence(ctx, g, inv, result, nil)
}
