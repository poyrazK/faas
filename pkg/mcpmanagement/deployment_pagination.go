package mcpmanagement

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const commitCursorPrefix = "dc1."
const deploymentCursorPrefix = "dp1."

// Bound the entire restricted walk, including lookahead and a possible
// shorter read to recover the exact native continuation.
const (
	deploymentScanBatch = 100
	deploymentScanReads = 16
)

// A sealed cursor can contain the keyset cursor, snapshot, AEAD overhead
// and base64 encoding. Keep legacy plaintext cursors at their smaller bound.
const maxDeploymentCursorBytes = 6 << 10

// deploymentCursorKeyNamespace holds one cursor key per grant in the
// encrypted bridge state, pruned with the grant's other records.
const deploymentCursorKeyNamespace = "deployment-cursor-key/"

// A native boundary can name a deployment excluded by app or environment
// consent. Its ID must not be recoverable from the MCP continuation.
func newDeploymentCursorCipher() (cipher.AEAD, error) {
	var key [32]byte
	rand.Read(key[:])
	return deploymentCursorCipher(key[:])
}

func deploymentCursorCipher(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

type storedDeploymentCursorKey struct {
	Key []byte `json:"key"`
}

// loadDeploymentCursorCipher reads the cursor key from the durable bridge
// state so a continuation survives a restart or a lease handover, as
// restored plans do. A missing key is generated in memory and saved only
// when the first continuation is sealed. Without durable state the key is
// per process.
func (m *management) loadDeploymentCursorCipher() (cipher.AEAD, error) {
	if m.opts.planStore == nil {
		m.deploymentCursorSaved.Store(true)
		return newDeploymentCursorCipher()
	}
	var stored storedDeploymentCursorKey
	if err := m.opts.planStore.read(deploymentCursorKeyNamespace+m.opts.planNamespace, &stored); err != nil {
		return nil, err
	}
	if len(stored.Key) == 32 {
		m.deploymentCursorSaved.Store(true)
	} else {
		stored.Key = make([]byte, 32)
		rand.Read(stored.Key)
	}
	m.deploymentCursorKey = stored.Key
	return deploymentCursorCipher(stored.Key)
}

// saveDeploymentCursorKey persists the key before the first continuation
// that depends on it leaves the bridge.
func (m *management) saveDeploymentCursorKey() error {
	if m.deploymentCursorSaved.Load() {
		return nil
	}
	m.deploymentCursorMu.Lock()
	defer m.deploymentCursorMu.Unlock()
	if m.deploymentCursorSaved.Load() {
		return nil
	}
	if err := m.opts.planStore.update(deploymentCursorKeyNamespace+m.opts.planNamespace, storedDeploymentCursorKey{Key: m.deploymentCursorKey}); err != nil {
		return err
	}
	m.deploymentCursorSaved.Store(true)
	return nil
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
		if errors.Is(err, api.ErrDeploymentFiltersUnsupported) {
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
		if err := m.saveDeploymentCursorKey(); err != nil {
			return page, err
		}
		blob := m.deploymentCursors.Seal(nil, nil, []byte(next+"\x00"+page.Snapshot), binding) //nolint:gosec // G407: NewGCMWithRandomNonce generates and prepends a fresh nonce.
		page.NextBefore = deploymentCursorPrefix + base64.RawURLEncoding.EncodeToString(blob)
		if !m.validDeploymentCursor(page.NextBefore) {
			return page, invalid("invalid_response", "unsafe deployment continuation")
		}
	}
	return page, nil
}

type deploymentScope struct {
	appID, scope string
}

type visibleDeploymentPage struct {
	items   []deploymentView
	next    string
	pinned  bool
	checked map[deploymentScope]bool
}

func (p *visibleDeploymentPage) result() map[string]any {
	return map[string]any{"items": p.items, "next_before": p.next, "inserts_pinned": p.pinned}
}

// Check each distinct named grant once during selection and again at delivery.
// This includes the row establishing has_more, even if it is on a later page.
func (p *visibleDeploymentPage) recheck(ctx context.Context, m *management) error {
	for key := range p.checked {
		if err := m.deploymentAccess(ctx, api.DeploymentResponse{AppID: key.appID, Scope: key.scope}); err != nil {
			return err
		}
	}
	return nil
}

func (p *visibleDeploymentPage) visible(ctx context.Context, m *management, app string, d api.DeploymentResponse) (bool, error) {
	if !m.appIDAllowed(d.AppID) {
		return false, nil
	}
	if m.opts.Environments == nil || normalizedScope(d.Scope) == api.DefaultEnvScope {
		return true, nil
	}
	key := deploymentScope{d.AppID, d.Scope}
	if p.checked[key] {
		return true, nil
	}
	for _, grant := range m.opts.Environments.Named {
		if grant.Environment != d.Scope || app != "" && grant.Apps[app] != d.AppID {
			continue
		}
		for _, id := range grant.Apps {
			if id == d.AppID {
				if err := m.deploymentAccess(ctx, d); err != nil {
					// A stale grant entry hides the row, as before; only
					// transport and API failures fail the listing.
					if deploymentAccessDenied(err) {
						return false, nil
					}
					return false, err
				}
				p.checked[key] = true
				return true, nil
			}
		}
	}
	return false, nil
}

// deploymentAccessDenied reports a consent refusal, or an app that no longer
// resolves, as opposed to a failure to check.
func deploymentAccessDenied(err error) bool {
	var input *inputError
	if errors.As(err, &input) {
		return input.code == "app_access_denied" || input.code == "environment_access_denied"
	}
	var native *api.APIError
	return errors.As(err, &native) && native.Problem.Status == http.StatusNotFound
}

// sameDeploymentIdentity compares the fields a row cannot change. Status,
// traffic and drain fields move during a rollout between two reads.
func sameDeploymentIdentity(a, b api.DeploymentResponse) bool {
	return a.ID == b.ID && a.AppID == b.AppID && a.CreatedAt == b.CreatedAt && a.Scope == b.Scope && a.CommitSHA == b.CommitSHA
}

func matchingDeployments(page api.DeploymentListResponse, appID string, filter api.DeploymentHistoryFilter, returned map[string]api.DeploymentResponse) ([]bool, error) {
	if page.Items == nil {
		return nil, invalid("invalid_response", "deployment history is missing its items")
	}
	seen := make(map[string]int, len(page.Items))
	matches := make([]bool, len(page.Items))
	for i, d := range page.Items {
		if d.AppID != appID || validateSegment(d.ID, "deployment_id") != nil {
			return nil, invalid("invalid_response", "invalid deployment identity in app history")
		}
		// A restricted MCP page may span several native pages. Apply the
		// same duplicate rules to rows already selected for this response.
		prior, duplicate := returned[d.ID]
		if index, ok := seen[d.ID]; ok {
			prior, duplicate = page.Items[index], true
		}
		if duplicate {
			// Duplicates come from overlapping native pages, so they must be
			// byte-identical; a changed copy means the rows shifted.
			if !reflect.DeepEqual(prior, d) {
				return nil, invalid("invalid_response", "conflicting deployment rows. History is incomplete")
			}
			continue
		}
		seen[d.ID] = i
		var created time.Time
		if filter.HasRange() {
			var err error
			created, err = time.Parse(time.RFC3339Nano, d.CreatedAt)
			if err != nil {
				return nil, invalid("invalid_response", "invalid deployment creation time")
			}
		}
		// Legacy servers may ignore commit_sha. Their native cursor still advances.
		if filter.Matches(d.CommitSHA, d.Status, d.Scope, created) {
			matches[i] = true
		} else if filter.RequiresConfirmation() {
			return nil, invalid("invalid_response", "deployment did not match the requested filters")
		}
	}
	return matches, nil
}

// A restricted page may require several batches to fill. Only an authorized
// extra row establishes that there is more, and the continuation must resume
// immediately after the last row actually returned.
func (m *management) visibleDeploymentHistory(ctx context.Context, app, appID, before string, limit int, filter api.DeploymentHistoryFilter) (*visibleDeploymentPage, error) {
	out := &visibleDeploymentPage{items: []deploymentView{}, checked: make(map[deploymentScope]bool)}
	restricted := filter.Environment == "" && (m.opts.Environments != nil || m.opts.AllowedApps != nil)
	filtered := filter != (api.DeploymentHistoryFilter{})
	returned := make(map[string]api.DeploymentResponse)
	seen := map[string]bool{before: true}
	reads := 0
	pinnedApp := filter.Environment != "" && (m.opts.Environments != nil || m.opts.AllowedApps != nil)
	read := func(cursor string, size int) (api.DeploymentListResponse, error) {
		if reads >= deploymentScanReads {
			return api.DeploymentListResponse{}, invalid("deployment_scan_limit", "Deployment history scan limit reached. Narrow the search by app, environment, status or time range")
		}
		reads++
		return m.readDeploymentPage(ctx, app, cursor, size, filter)
	}
	var boundary, replayFrom string
	var prefix []api.DeploymentResponse
	// The first read cannot overshoot, so a replay always has a nonempty
	// native continuation carrying the original snapshot when negotiated.
	size := limit
scan:
	for {
		page, err := read(before, size)
		if err != nil {
			return nil, err
		}
		if page.NextBefore != "" && seen[page.NextBefore] {
			return nil, invalid("invalid_response", "deployment cursor repeated. History is incomplete")
		}
		out.pinned = page.Snapshot != ""
		var matches []bool
		if filtered {
			matches, err = matchingDeployments(page, appID, filter, returned)
			if err != nil {
				return nil, err
			}
		}
		for i, d := range page.Items {
			if filtered && !matches[i] {
				continue
			}
			// The server filtered to one app and environment, which consent
			// already covered. Check every row anyway.
			if pinnedApp && (appID != "" && d.AppID != appID || normalizedScope(d.Scope) != normalizedScope(filter.Environment)) {
				return nil, invalid("invalid_response", "deployment is outside the requested app or environment")
			}
			if restricted {
				visible, err := out.visible(ctx, m, app, d)
				if err != nil {
					return nil, err
				}
				if !visible {
					continue
				}
				if len(out.items) == limit {
					break scan // found an authorized row beyond the visible page
				}
				if filtered {
					returned[d.ID] = d
				}
			}
			out.items = append(out.items, projectDeployment(d))
			if restricted && len(out.items) == limit {
				boundary = page.NextBefore
				if i+1 < len(page.Items) {
					replayFrom, prefix = before, page.Items[:i+1]
				}
			}
		}
		if !restricted || page.NextBefore == "" {
			out.next = page.NextBefore
			return out, nil
		}
		seen[page.NextBefore] = true
		before, size = page.NextBefore, deploymentScanBatch
	}

	if prefix != nil {
		// Display timestamps may be rounded. Ask the API for the precise
		// boundary only after lookahead succeeds, and reject a shifted page.
		// The replay is one bounded extra read beyond the scan budget.
		exact, err := m.readDeploymentPage(ctx, app, replayFrom, len(prefix), filter)
		if err != nil {
			return nil, err
		}
		same := len(exact.Items) == len(prefix)
		for i := 0; same && i < len(prefix); i++ {
			same = sameDeploymentIdentity(exact.Items[i], prefix[i])
		}
		if exact.NextBefore == "" || seen[exact.NextBefore] || !same {
			return nil, invalid("invalid_response", "deployment history changed during pagination. Restart the search")
		}
		boundary = exact.NextBefore
	}
	out.next = boundary
	return out, nil
}

func (m *management) deploymentPage(ctx context.Context, app, before string, limit int) (any, error) {
	page, err := m.visibleDeploymentHistory(ctx, app, "", before, limit, api.DeploymentHistoryFilter{})
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: page.result(), check: func(ctx context.Context) error {
		return page.recheck(ctx, m)
	}}, nil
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
	page, err := m.visibleDeploymentHistory(ctx, args.App, app.ID, before, args.Limit, filter)
	if err != nil {
		return nil, err
	}
	out := page.result()
	if page.next != "" {
		args.Before = commitCursor(args, app.ID, page.next)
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
		if err := m.deploymentAccess(ctx, target); err != nil {
			return err
		}
		return page.recheck(ctx, m)
	}}, nil
}
