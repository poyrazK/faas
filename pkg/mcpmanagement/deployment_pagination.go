package mcpmanagement

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const commitCursorPrefix = "dc1."
const deploymentCursorPrefix = "dp1."

// A sealed cursor can contain the keyset cursor, snapshot, AEAD overhead
// and base64 encoding. Keep legacy plaintext cursors at their smaller bound.
const maxDeploymentCursorBytes = 6 << 10

// A native boundary can name a deployment excluded by app or environment
// consent. Its ID must not be recoverable from the MCP continuation.
func newDeploymentCursorCipher() (cipher.AEAD, error) {
	var key [32]byte
	rand.Read(key[:])
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (m *management) validDeploymentCursor(s string) bool {
	limit := maxDiagnosticBytes
	if strings.HasPrefix(s, deploymentCursorPrefix) {
		limit = maxDeploymentCursorBytes
	}
	return !strings.HasPrefix(s, "ds1.") && !strings.HasPrefix(s, commitCursorPrefix) && !strings.HasPrefix(s, "d1.") && requestFilterText(s, limit) &&
		!strings.ContainsFunc(s, unicode.IsSpace) && m.clean(s) == s
}

func (m *management) checkDeploymentPage(page api.DeploymentListResponse, before string, limit int) error {
	if len(page.Items) > limit {
		return invalid("invalid_response", "API returned more deployments than requested")
	}
	next := page.NextBefore
	if next == "" {
		return nil
	}
	if !m.validDeploymentCursor(next) || next == before {
		return invalid("invalid_response", "invalid or repeated deployment cursor. History is incomplete")
	}
	// Native timestamp cursors must move backwards, even when spelled with
	// different offsets or precision. Other cursor formats remain opaque.
	previous, err := time.Parse(time.RFC3339Nano, before)
	if err == nil {
		if at, err := time.Parse(time.RFC3339Nano, next); err == nil && !at.Before(previous) {
			return invalid("invalid_response", "deployment cursor did not move back. History is incomplete")
		}
	}
	return nil
}

func (m *management) readDeploymentPage(ctx context.Context, app, before string, limit int, filter api.DeploymentHistoryFilter) (api.DeploymentListResponse, error) {
	var page api.DeploymentListResponse
	if !m.validDeploymentCursor(before) {
		return page, invalid("invalid_argument", "invalid deployment cursor")
	}
	binding := []byte(app + "\x00" + filter.Binding())
	snapshot := ""
	if before == "" {
		snapshot = "start"
	}
	if raw, ok := strings.CutPrefix(before, deploymentCursorPrefix); ok {
		blob, err := base64.RawURLEncoding.Strict().DecodeString(raw)
		if err != nil {
			return page, invalid("invalid_argument", "invalid deployment cursor")
		}
		native, err := m.deploymentCursors.Open(nil, nil, blob, binding)
		if err != nil {
			return page, invalid("invalid_argument", "deployment cursor expired or selection changed. Restart the search")
		}
		before, snapshot, _ = strings.Cut(string(native), "\x00")
	}
	var err error
	if filter != (api.DeploymentHistoryFilter{}) {
		page, err = m.client.ListFilteredAppDeploymentHistory(ctx, app, filter, before, snapshot, limit)
		if err == api.ErrDeploymentFiltersUnsupported {
			return page, invalid("native_upgrade_required", "upgrade the deployment API to filter by status, environment or creation time")
		}
	} else {
		page, err = m.client.ListDeploymentHistoryPage(ctx, app, before, snapshot, limit)
	}
	if err != nil {
		return page, err
	}
	// An older server may omit the first token. After negotiation a lost
	// or replaced snapshot invalidates even a seemingly terminal page.
	if snapshot != "start" && page.Snapshot != snapshot {
		return page, invalid("invalid_response", "deployment snapshot changed. Restart the search")
	}
	if page.Snapshot != "" {
		raw, ok := strings.CutPrefix(page.Snapshot, "ds1.")
		if !ok || raw == "" || len(page.Snapshot) > api.MaxDeploymentSnapshotBytes || (page.NextBefore != "" && page.NextCursor == "") {
			return page, invalid("invalid_response", "invalid deployment snapshot")
		}
		if _, err := base64.RawURLEncoding.Strict().DecodeString(raw); err != nil || strings.ContainsAny(raw, "\r\n") {
			return page, invalid("invalid_response", "invalid deployment snapshot")
		}
	}
	if err := m.checkDeploymentPage(page, before, limit); err != nil {
		return page, err
	}
	next, err := page.Continuation(before)
	if err != nil || strings.HasPrefix(page.NextBefore, deploymentCursorPrefix) {
		return page, invalid("invalid_response", "deployment cursor did not advance or match the last row. History is incomplete")
	}
	if page.NextCursor != "" {
		blob := m.deploymentCursors.Seal(nil, nil, []byte(next+"\x00"+page.Snapshot), binding)
		page.NextBefore = deploymentCursorPrefix + base64.RawURLEncoding.EncodeToString(blob)
		if !m.validDeploymentCursor(page.NextBefore) {
			return page, invalid("invalid_response", "unsafe deployment continuation")
		}
	}
	return page, nil
}

func (m *management) deploymentPage(ctx context.Context, app, before string, limit int) (any, error) {
	page, err := m.readDeploymentPage(ctx, app, before, limit, api.DeploymentHistoryFilter{})
	if err != nil {
		return nil, err
	}
	items := make([]deploymentView, 0, len(page.Items))
	for _, d := range page.Items {
		if m.deploymentAccess(ctx, d) == nil {
			items = append(items, projectDeployment(d))
		}
	}
	return map[string]any{"items": items, "next_before": page.NextBefore, "inserts_pinned": page.Snapshot != ""}, nil
}

// Bind a continuation to the original selection without storing session
// state. The digest detects accidental changes. It grants no access.
func commitCursor(args appDeploymentsArgs, appID, native string) string {
	args.Before = native
	data, _ := json.Marshal([]any{appID, args})
	digest := sha256.Sum256(data)
	return commitCursorPrefix + base64.RawURLEncoding.EncodeToString(digest[:]) + "." + native
}

func (args appDeploymentsArgs) historyFilter(ctx context.Context) (api.DeploymentHistoryFilter, error) {
	// Distinguish omitted optional strings from an accidentally empty
	// selector, which would otherwise silently broaden a search.
	if req, ok := ctx.Value(toolRequestKey{}).(*mcp.CallToolRequest); ok && req.Params != nil {
		var raw map[string]json.RawMessage
		if json.Unmarshal(req.Params.Arguments, &raw) != nil {
			return api.DeploymentHistoryFilter{}, invalid("invalid_argument", "invalid history arguments")
		}
		for _, name := range []string{"commit_sha", "status", "environment", "since", "until"} {
			if value := string(raw[name]); value == `""` || value == "null" {
				return api.DeploymentHistoryFilter{}, invalid("invalid_argument", "omit empty "+name)
			}
		}
	}
	f, err := api.NewDeploymentHistoryFilter(args.CommitSHA, args.Status, args.Environment, args.Since, args.Until)
	if err != nil {
		return f, invalid("invalid_argument", err.Error())
	}
	return f, nil
}

func (m *management) listFilteredDeployments(ctx context.Context, args appDeploymentsArgs, filter api.DeploymentHistoryFilter) (any, error) {
	if len(args.Before) > maxDeploymentCursorBytes+64 {
		return nil, invalid("invalid_argument", "use the returned deployment continuation")
	}
	app, err := m.consentedApp(ctx, args.App, false)
	if err != nil {
		return nil, err
	}
	if app.Slug != args.App || validateSegment(app.ID, "app_id") != nil {
		return nil, invalid("invalid_response", "could not verify the app for deployment history")
	}
	before := ""
	if args.Before != "" {
		_, native, ok := strings.Cut(strings.TrimPrefix(args.Before, commitCursorPrefix), ".")
		if !ok || native == "" || !m.validDeploymentCursor(native) || args.Before != commitCursor(args, app.ID, native) {
			return nil, invalid("invalid_argument", "invalid deployment continuation or changed app, filters or limit. Copy next_arguments unchanged")
		}
		before = native
	}
	// Even an empty page or a continuation can disclose named activity.
	target := api.DeploymentResponse{AppID: app.ID, Scope: args.Environment}
	if err := m.deploymentAccess(ctx, target); err != nil {
		return nil, err
	}
	page, err := m.readDeploymentPage(ctx, args.App, before, args.Limit, filter)
	if err != nil {
		return nil, err
	}
	if page.Items == nil {
		return nil, invalid("invalid_response", "deployment history is missing its items")
	}
	items := []deploymentView{}
	seen := make(map[string]int, len(page.Items))
	for i, d := range page.Items {
		if d.AppID != app.ID || validateSegment(d.ID, "deployment_id") != nil {
			return nil, invalid("invalid_response", "invalid deployment identity in app history")
		}
		if prior, ok := seen[d.ID]; ok {
			if !reflect.DeepEqual(page.Items[prior], d) {
				return nil, invalid("invalid_response", "conflicting deployment rows. History is incomplete")
			}
			continue
		}
		seen[d.ID] = i
		var created time.Time
		if filter.HasRange() {
			created, err = time.Parse(time.RFC3339Nano, d.CreatedAt)
			if err != nil {
				return nil, invalid("invalid_response", "invalid deployment creation time")
			}
		}
		if !filter.Matches(d.CommitSHA, d.Status, d.Scope, created) {
			// Older APIs return an ordinary history page even with commit_sha.
			if !filter.RequiresConfirmation() {
				continue
			}
			return nil, invalid("invalid_response", "deployment did not match the requested filters")
		}
		if args.Environment != "" {
			// Every row matches the scope checked on both sides of this read.
			items = append(items, projectDeployment(d))
			continue
		}
		// Hide unconsented scopes. If a previously granted scope cannot be
		// verified, a failed read must not look like an empty search.
		if m.opts.Environments != nil && normalizedScope(d.Scope) != api.DefaultEnvScope {
			granted := false
			for _, g := range m.opts.Environments.Named {
				if g.Environment == d.Scope && g.Apps[args.App] == app.ID {
					granted = true
					break
				}
			}
			if !granted {
				continue
			}
		}
		if err := m.deploymentAccess(ctx, d); err != nil {
			return nil, err
		}
		items = append(items, projectDeployment(d))
	}
	out := map[string]any{"items": items, "next_before": "", "inserts_pinned": page.Snapshot != ""}
	if page.NextBefore != "" {
		args.Before = commitCursor(args, app.ID, page.NextBefore)
		if m.clean(args.Before) != args.Before {
			return nil, invalid("invalid_response", "unsafe deployment continuation")
		}
		out["next_arguments"] = args
		out["next_before"] = args.Before
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		current, err := m.consentedApp(ctx, args.App, false)
		if err != nil {
			return err
		}
		if current.ID != app.ID || current.Slug != args.App {
			return invalid("identity_changed", "deployment history app changed")
		}
		return m.deploymentAccess(ctx, target)
	}}, nil
}
