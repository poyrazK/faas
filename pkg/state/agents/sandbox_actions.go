package agents

// Browser actions (ADR-20261117065818 §2): a gregale_browser call acts on a
// live browser session. apid records the action; agentd, which holds the
// session, runs the session's actions one at a time and records each end
// under the session's lease; apid publishes the end into the call's thread.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Sandbox action states.
const (
	SandboxActionPending = "pending"
	SandboxActionRunning = "running"
	SandboxActionDone    = "done"
)

// SandboxActionArgs are an action's validated fields; each kind uses its
// own (ADR-20261117065818 §1).
type SandboxActionArgs struct {
	URL       string `json:"url,omitempty"`
	Ref       int    `json:"ref,omitempty"`
	Text      string `json:"text,omitempty"`
	Submit    bool   `json:"submit,omitempty"`
	Key       string `json:"key,omitempty"`
	Direction string `json:"direction,omitempty"`
	MaxChars  int    `json:"max_chars,omitempty"`
	// Screenshot asks for the viewport too (ADR-20261117065818 §5).
	Screenshot bool `json:"screenshot,omitempty"`
	// ADR-20261128180713 §3: select's Values, wait's WaitFor and WaitMS
	// (its text in Text, its ref in Ref), upload's Paths, and the tab kinds'
	// Tab.
	Values  []string `json:"values,omitempty"`
	WaitFor string   `json:"wait_for,omitempty"`
	WaitMS  int64    `json:"wait_ms,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Tab     int      `json:"tab,omitempty"`
	// ADR-20261124075005 amendment 4: a desktop action's screen point (X,
	// Y) and drag end (ToX, ToY), button and double click, scroll Amount
	// (direction in Direction), Keys, launch's App and AppArgs, open's
	// Target, and the wait before its screenshot. type's text is in Text.
	X        *int     `json:"x,omitempty"`
	Y        *int     `json:"y,omitempty"`
	ToX      *int     `json:"to_x,omitempty"`
	ToY      *int     `json:"to_y,omitempty"`
	Button   string   `json:"button,omitempty"`
	Double   bool     `json:"double,omitempty"`
	Triple   bool     `json:"triple,omitempty"`
	Amount   int      `json:"amount,omitempty"`
	Keys     []string `json:"keys,omitempty"`
	App      string   `json:"app,omitempty"`
	AppArgs  []string `json:"app_args,omitempty"`
	Target   string   `json:"target,omitempty"`
	SettleMS *int     `json:"settle_ms,omitempty"`
	// ADR-20261202083459 §4: an mcp action's Playwright MCP Tool and its
	// Arguments as canonical JSON object text
	// (api.CanonicalSandboxBrowserMCPArguments), so a retry's compare equal.
	Tool      string `json:"tool,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	// ADR-20261124075005 amendment 9: a desktop tree's Scope (its program
	// filter in App) and an element action's ElementAction on the element
	// Ref names (set_text's text in Text).
	Scope         string `json:"scope,omitempty"`
	ElementAction string `json:"element_action,omitempty"`
	// ADR-20261124075005 amendment 17: the screen, WIDTHxHEIGHT, a
	// gregale_desktop call's points were scaled from and its screenshot and
	// tree are answered scaled for; empty when the call is not scaled. The
	// points above are already the screen's.
	ScaleFrom string `json:"scale_from,omitempty"`
	// ADR-20261206083500 §4: a capture read's fields.
	api.SandboxBrowserCapture
	// ADR-20261206152828 §3: the answer to the tab's open JavaScript
	// dialog, or to the first one the action opens.
	Dialog *api.SandboxBrowserDialogAnswer `json:"dialog,omitempty"`
	// ADR-20261206194509 §2: a storage state action's workspace file, never
	// the file itself (§5).
	StorageState *api.SandboxBrowserStorageState `json:"storage_state,omitempty"`
	// ADR-20261207200000 §2: an exec session action's fields.
	Exec *api.SandboxExecAction `json:"exec,omitempty"`
	// A capture names its reserved archive. A restored session's first
	// listing names its source. Neither field goes to the guest.
	CheckpointID  string `json:"checkpoint_id,omitempty"`
	WorkspaceFork bool   `json:"workspace_fork,omitempty"`
	ArtifactName  string `json:"artifact_name,omitempty"`
	// Pin an asynchronous import to its original queue grant.
	ArtifactAccessID  string     `json:"artifact_access_id,omitempty"`
	ArtifactQueue     string     `json:"artifact_queue,omitempty"`
	ArtifactExpiresAt *time.Time `json:"artifact_expires_at,omitempty"`
	ObjectImportHash  string     `json:"object_import_hash,omitempty"`
	// ADR-20261208072512: a screenshot of the whole page (§1), and a pdf
	// action's file and print options (§2).
	FullPage bool                   `json:"full_page,omitempty"`
	PDF      *api.SandboxBrowserPDF `json:"pdf,omitempty"`
	// ADR-20261210083758 §1: an extract action's integration, model,
	// schema, instruction and selector.
	Extract *api.SandboxBrowserExtract `json:"extract,omitempty"`
	// ADR-20261211201414: a browser action's CSS selector beside Ref,
	// click's count (its button is Button), drag's target and check's
	// state.
	api.SandboxBrowserForm
	// ADR-20261124075005 amendment 23: a desktop_steps action's steps, in
	// order; Screenshot and SettleMS above are the last step's.
	Steps []SandboxDesktopStep `json:"steps,omitempty"`
	// ADR-20261214102716 §3: a request_rules action's list and revision,
	// or a read.
	RequestRules *api.SandboxBrowserRequestRulesAction `json:"request_rules,omitempty"`
}

// SandboxDesktopStep is one step of a desktop_steps action
// (ADR-20261124075005 amendment 23): a step kind and that kind's fields,
// as a desktop action of the kind takes them.
type SandboxDesktopStep struct {
	Kind          string   `json:"kind"`
	X             *int     `json:"x,omitempty"`
	Y             *int     `json:"y,omitempty"`
	ToX           *int     `json:"to_x,omitempty"`
	ToY           *int     `json:"to_y,omitempty"`
	Button        string   `json:"button,omitempty"`
	Double        bool     `json:"double,omitempty"`
	Triple        bool     `json:"triple,omitempty"`
	Direction     string   `json:"direction,omitempty"`
	Amount        int      `json:"amount,omitempty"`
	Text          string   `json:"text,omitempty"`
	Keys          []string `json:"keys,omitempty"`
	App           string   `json:"app,omitempty"`
	AppArgs       []string `json:"app_args,omitempty"`
	Target        string   `json:"target,omitempty"`
	Ref           int      `json:"ref,omitempty"`
	ElementAction string   `json:"element_action,omitempty"`
	// WaitMS is how long an api.SandboxDesktopStepWait step pauses.
	WaitMS int `json:"wait_ms,omitempty"`
	// UntilQuiet ends that pause early once the screen has stopped changing
	// (ADR-20261215080439 amendment 11).
	UntilQuiet bool `json:"until_quiet,omitempty"`
}

// Args is the step's fields as a desktop action's.
func (st SandboxDesktopStep) Args() SandboxActionArgs {
	return SandboxActionArgs{X: st.X, Y: st.Y, ToX: st.ToX, ToY: st.ToY, Button: st.Button, Double: st.Double, Triple: st.Triple,
		Direction: st.Direction, Amount: st.Amount, Text: st.Text, Keys: st.Keys, App: st.App, AppArgs: st.AppArgs, Target: st.Target,
		Ref: st.Ref, ElementAction: st.ElementAction}
}

// ValidateSandboxAction checks an action's fields for kind with the rules
// vmmd applies (ADR-20261117065818 §1, ADR-20261128180713 §3), so a caller
// hears a refusal at once rather than as the action's end. network is the
// session's mode, which decides the URLs it may load; timeoutSec is the
// plan's action timeout, which bounds a wait. It returns why the action is
// refused, or "".
func ValidateSandboxAction(kind string, a SandboxActionArgs, network string, timeoutSec int) string {
	value := func(v string) bool {
		return v != "" && utf8.RuneCountInString(v) <= api.SandboxBrowserValueMaxChars && utf8.ValidString(v) && !strings.ContainsRune(v, 0)
	}
	if a.MaxChars < 0 || a.MaxChars > api.SandboxBrowseMaxChars {
		return fmt.Sprintf("max_chars must be 1-%d", api.SandboxBrowseMaxChars)
	}
	if refusal := api.ValidateSandboxBrowserDialogAnswer(kind, a.Dialog); refusal != "" {
		return refusal
	}
	if refusal := api.ValidateSandboxBrowserStorageState(kind, a.StorageState); refusal != "" {
		return refusal
	}
	if refusal := api.ValidateSandboxBrowserPDF(kind, a.PDF); refusal != "" {
		return refusal
	}
	if refusal := api.ValidateSandboxBrowserExtract(kind, a.Extract); refusal != "" {
		return refusal
	}
	if refusal := api.ValidateSandboxBrowserFullPage(kind, a.Screenshot, a.FullPage); refusal != "" {
		return refusal
	}
	if a.RequestRules != nil && kind != api.SandboxBrowserActionRequestRules {
		return kind + " takes no request rules"
	}
	if slices.Contains(api.SandboxBrowserActionKinds, kind) {
		// ADR-20261211201414 §1–§5: the target (ref or selector), click's
		// button and count, drag's target and check's state.
		if refusal := api.ValidateSandboxBrowserForm(kind, a.Ref, a.Button, a.WaitFor, a.SandboxBrowserForm); refusal != "" {
			return refusal
		}
	}
	switch kind {
	case "navigate", "tab_open":
		if !api.ValidSandboxActionURL(a.URL, network) {
			if network == api.SandboxNetworkWeb {
				return "url must be an http or https URL of a public host on port 80 or 443"
			}
			return "url must be an http URL on the session's own localhost (the session has no web access)"
		}
	case "click", "hover", api.SandboxBrowserActionDrag, api.SandboxBrowserActionCheck:
	case "type":
		if utf8.RuneCountInString(a.Text) > api.SandboxBrowserTypeMaxChars || !utf8.ValidString(a.Text) || strings.ContainsRune(a.Text, 0) {
			return fmt.Sprintf("text is longer than %d characters", api.SandboxBrowserTypeMaxChars)
		}
	case "press":
		if !slices.Contains(api.SandboxBrowserKeys, a.Key) {
			return "key must be one of " + strings.Join(api.SandboxBrowserKeys, ", ")
		}
	case "scroll":
		if a.Direction != "up" && a.Direction != "down" {
			return "direction must be up or down"
		}
	case "back", "snapshot":
	case api.SandboxBrowserActionRequestHelp:
		return api.ValidateSandboxBrowserHelp(a.Text)
	case api.SandboxBrowserActionTypeSecret:
		// ADR-20261202083459 amendment 2: the name; vmmd opens its value.
		return api.ValidateSandboxBrowserTypeSecret(a.Text)
	case "select":
		if len(a.Values) == 0 || len(a.Values) > api.SandboxBrowserSelectValuesMax {
			return fmt.Sprintf("select takes 1-%d values (option values or labels)", api.SandboxBrowserSelectValuesMax)
		}
		for _, v := range a.Values {
			if !value(v) {
				return fmt.Sprintf("each select value must be 1-%d characters", api.SandboxBrowserValueMaxChars)
			}
		}
	case "upload":
		if len(a.Paths) == 0 || len(a.Paths) > api.SandboxBrowserUploadPathsMax {
			return fmt.Sprintf("upload takes 1-%d paths", api.SandboxBrowserUploadPathsMax)
		}
		for _, p := range a.Paths {
			if !api.ValidSandboxUploadPath(p) {
				return "each upload path must be a clean path of a file under /workspace"
			}
		}
	case "wait":
		switch a.WaitFor {
		case "text", "url_contains":
			if !value(a.Text) {
				return fmt.Sprintf("wait for %s needs text of 1-%d characters", a.WaitFor, api.SandboxBrowserValueMaxChars)
			}
		case "ref_gone":
			if a.Ref < 1 {
				return "wait for ref_gone needs a ref from the last snapshot"
			}
		case "ms":
			if a.WaitMS < 1 || a.WaitMS > int64(timeoutSec)*1000 {
				return fmt.Sprintf("wait_ms must be 1-%d", timeoutSec*1000)
			}
		case "load", api.SandboxBrowserWaitSelector, api.SandboxBrowserWaitNetworkIdle:
		default:
			return "wait_for must be one of " + strings.Join(api.SandboxBrowserWaitFor, ", ")
		}
	case "tab_switch", "tab_close":
		if a.Tab < 1 || a.Tab > api.SandboxBrowserTabsMax {
			return fmt.Sprintf("%s needs a tab from the last snapshot, 1-%d", kind, api.SandboxBrowserTabsMax)
		}
	case api.SandboxBrowserActionMCP:
		return api.ValidateSandboxBrowserMCPCall(a.Tool, a.Arguments, network)
	case api.SandboxBrowserActionNetwork, api.SandboxBrowserActionConsole, api.SandboxBrowserActionNetworkBody, api.SandboxBrowserActionHAR:
		if a.Screenshot {
			return kind + " reads the capture and takes no screenshot"
		}
		return api.ValidateSandboxBrowserCapture(kind, a.SandboxBrowserCapture)
	case api.SandboxBrowserActionStorageStateImport, api.SandboxBrowserActionStorageStateExport, api.SandboxBrowserActionPDF,
		api.SandboxBrowserActionExtract:
		if a.Screenshot {
			return kind + " takes no screenshot"
		}
	case api.SandboxBrowserActionRequestRules:
		if a.Screenshot {
			return kind + " takes no screenshot"
		}
		return api.ValidateSandboxBrowserRequestRulesAction(a.RequestRules)
	default:
		return "kind must be one of " + strings.Join(api.SandboxBrowserActionKinds, ", ")
	}
	return ""
}

// ErrIdempotencyKeyReused is an Idempotency-Key already used for another
// action (another kind, or the same kind with other arguments) on the
// session.
var ErrIdempotencyKeyReused = errors.New("agents: idempotency key already used for another action")

// ErrSandboxActionsFull is a live session that already has its plan's
// actions (SandboxBrowserActionsMax) or its own max_actions.
var ErrSandboxActionsFull = errors.New("agents: sandbox session has its most actions")

// SandboxActionsFullError is ErrSandboxActionsFull with the cap that
// refused the action: the smaller of the plan's and the session's own
// (ADR-20261203195815 §4).
type SandboxActionsFullError struct {
	Limit int
	// CaptureReads: the session ran its capture reads, which count apart
	// from its actions (ADR-20261206083500 amendment 1).
	CaptureReads bool
	// PDFs: the session ran its SandboxBrowserPDFsPerSessionMax pdf
	// actions (ADR-20261208072512 §3).
	PDFs bool
	// Extracts: the session ran its SandboxBrowserExtractsPerSessionMax
	// extract actions (ADR-20261210083758 §5).
	Extracts bool
}

func (e *SandboxActionsFullError) Error() string { return ErrSandboxActionsFull.Error() }

// Is makes it ErrSandboxActionsFull.
func (e *SandboxActionsFullError) Is(target error) bool { return target == ErrSandboxActionsFull }

// ErrSandboxActionBusy is an action that lost the race for the session's
// next seq apiActionInsertAttempts times; the caller retries it.
var ErrSandboxActionBusy = errors.New("agents: sandbox session is taking other actions; retry")

// apiActionInsertAttempts bounds the inserts an API action takes when
// concurrent actions race for the session's next seq.
const apiActionInsertAttempts = 5

// CreateSandboxAPIAction records an HTTP API action as the session's next
// (ADR-20261128180713 §3), while it has fewer than maxActions of its kind:
// capture reads count only capture reads, and the session's own
// max_actions caps only its other actions (ADR-20261206083500 amendment
// 1). A key
// already used on the session for the same action returns that action with
// existing set, and for another action ErrIdempotencyKeyReused. A session
// that is not live is ErrSandboxNotLive, a full one ErrSandboxActionsFull,
// and one that is not the account's ErrNotFound.
func (s *Store) CreateSandboxAPIAction(ctx context.Context, accountID, sessionID, kind string, args SandboxActionArgs,
	idempotencyKey string, maxActions int) (a SandboxAction, existing bool, err error) {
	return s.createAPIAction(ctx, accountID, sessionID, kind, args, idempotencyKey, maxActions, nil)
}

// createAPIAction is CreateSandboxAPIAction. With run, the action is
// recorded only while that run is running under its lease, in the
// transaction that holds the run (LockRunUnderLease); otherwise it is
// ErrRunNotRunning.
func (s *Store) createAPIAction(ctx context.Context, accountID, sessionID, kind string, args SandboxActionArgs,
	idempotencyKey string, maxActions int, run *RunCaller) (a SandboxAction, existing bool, err error) {
	if !isUUID(sessionID) {
		return SandboxAction{}, false, ErrNotFound
	}
	if kind == "" || idempotencyKey == "" || len(idempotencyKey) > 255 {
		return SandboxAction{}, false, errors.New("create sandbox action: incomplete action")
	}
	params, err := apiActionParams(accountID, sessionID, kind, args, idempotencyKey, maxActions)
	if err != nil {
		return SandboxAction{}, false, err
	}
	insert := func() (sqlc.InsertSandboxAPIActionRow, error) {
		if run == nil {
			return s.q.InsertSandboxAPIAction(ctx, s.pool, params)
		}
		var row sqlc.InsertSandboxAPIActionRow
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			_, err := s.q.LockRunUnderLease(ctx, tx, sqlc.LockRunUnderLeaseParams{RunID: run.RunID, AccountID: run.AccountID,
				LeaseToken: run.LeaseToken})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrRunNotRunning
			}
			if err != nil {
				return fmt.Errorf("hold run: %w", err)
			}
			row, err = s.q.InsertSandboxAPIAction(ctx, tx, params)
			return err
		})
		return row, err
	}
	row, err := insert()
	// Two actions posted at once read the same max(seq); the one that loses
	// the (session_id, seq) race takes the next seq. An Idempotency-Key
	// conflict inserts nothing, so a unique violation is always the seq.
	for attempt := 1; attempt < apiActionInsertAttempts && isUniqueViolation(err); attempt++ {
		row, err = insert()
	}
	switch {
	case errors.Is(err, ErrRunNotRunning):
		return SandboxAction{}, false, err
	case err == nil:
		s.nudgeSandboxAction(ctx, db.NotifySandboxActionCreated, sessionID)
		return SandboxAction{ID: row.ID, SessionID: sessionID, Seq: int(row.Seq), Kind: kind, Args: args}, false, nil
	case isUniqueViolation(err):
		return SandboxAction{}, false, ErrSandboxActionBusy
	case !errors.Is(err, pgx.ErrNoRows):
		return SandboxAction{}, false, fmt.Errorf("insert sandbox action: %w", err)
	}
	if found, ok, err := s.apiActionByKey(ctx, accountID, sessionID, idempotencyKey); err != nil || ok {
		if err == nil && (found.Kind != kind || !sameActionArgs(found.Args, args)) {
			return SandboxAction{}, false, ErrIdempotencyKeyReused
		}
		return found, ok, err
	}
	return SandboxAction{}, false, s.apiActionRefusal(ctx, accountID, sessionID, kind, maxActions)
}

// apiActionParams is an HTTP API action's insert. Read kinds (capture reads
// and request_rules, api.SandboxBrowserReadBudgetKinds) count against their
// own budget, not the session's action cap.
func apiActionParams(accountID, sessionID, kind string, args SandboxActionArgs, idempotencyKey string,
	maxActions int) (sqlc.InsertSandboxAPIActionParams, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return sqlc.InsertSandboxAPIActionParams{}, fmt.Errorf("encode sandbox action: %w", err)
	}
	return sqlc.InsertSandboxAPIActionParams{Kind: kind, Args: raw, IdempotencyKey: idempotencyKey, SessionID: sessionID,
		AccountID: accountID, MaxActions: int32(maxActions), CaptureKinds: api.SandboxBrowserReadBudgetKinds,
		MaxPdfs: int32(api.SandboxBrowserPDFsPerSessionMax), MaxExtracts: int32(api.SandboxBrowserExtractsPerSessionMax)}, nil
}

// apiActionByKey reads the session's action recorded under key, if any.
func (s *Store) apiActionByKey(ctx context.Context, accountID, sessionID, key string) (SandboxAction, bool, error) {
	found, err := s.q.SandboxActionByIdempotencyKey(ctx, s.pool, sqlc.SandboxActionByIdempotencyKeyParams{SessionID: sessionID,
		AccountID: accountID, IdempotencyKey: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxAction{}, false, nil
	}
	if err != nil {
		return SandboxAction{}, false, fmt.Errorf("read sandbox action: %w", err)
	}
	a := SandboxAction{ID: found.ID, SessionID: sessionID, Seq: int(found.Seq), Kind: found.Kind}
	if err := json.Unmarshal(found.Args, &a.Args); err != nil {
		return SandboxAction{}, false, fmt.Errorf("decode sandbox action %d: %w", found.Seq, err)
	}
	return a, true, nil
}

// sameActionArgs reports whether two actions' arguments are the same, as
// their stored JSON. Whether a wait step ends early does not count: a run's
// turn planned again after agentd's switch changed is still the action it
// recorded (ADR-20261215080439 amendment 11).
func sameActionArgs(a, b SandboxActionArgs) bool {
	ra, errA := json.Marshal(withFullWaits(a))
	rb, errB := json.Marshal(withFullWaits(b))
	return errA == nil && errB == nil && bytes.Equal(ra, rb)
}

// withFullWaits is a with no step's UntilQuiet set.
func withFullWaits(a SandboxActionArgs) SandboxActionArgs {
	a.Steps = slices.Clone(a.Steps)
	for i := range a.Steps {
		a.Steps[i].UntilQuiet = false
	}
	return a
}

// apiActionRefusal says why an action inserted nothing and had no key: the
// session is not the account's, it ended, or it has maxActions of kind's.
func (s *Store) apiActionRefusal(ctx context.Context, accountID, sessionID, kind string, maxActions int) error {
	if _, err := s.Sandbox(ctx, accountID, sessionID); err != nil {
		return err
	}
	th, err := s.BrowserSessionThread(ctx, accountID, sessionID)
	live := !slices.Contains([]string{"closed", "expired", "failed"}, th.State)
	if api.IsSandboxBrowserReadBudgetKind(kind) {
		if err == nil && th.CaptureReads >= maxActions && live {
			return &SandboxActionsFullError{Limit: maxActions, CaptureReads: true}
		}
	} else if limit := api.SessionActionsCap(maxActions, th.MaxActions); err == nil && th.Actions >= limit && live {
		return &SandboxActionsFullError{Limit: limit}
	} else if err == nil && kind == api.SandboxBrowserActionPDF && th.PDFs >= api.SandboxBrowserPDFsPerSessionMax && live {
		return &SandboxActionsFullError{Limit: api.SandboxBrowserPDFsPerSessionMax, PDFs: true}
	} else if err == nil && kind == api.SandboxBrowserActionExtract && th.Extracts >= api.SandboxBrowserExtractsPerSessionMax && live {
		return &SandboxActionsFullError{Limit: api.SandboxBrowserExtractsPerSessionMax, Extracts: true}
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return ErrSandboxNotLive
}

// SandboxActionSummary is one action as GET /v1/sandboxes/{id}/actions
// lists it.
type SandboxActionSummary struct {
	// ID is the action's ID, which a recording's timeline names
	// (ADR-20261201081510 §5).
	ID              string
	Seq             int
	Kind            string
	Args            SandboxActionArgs
	State           string
	ExitCode        *int
	CreatedAt       time.Time
	FinishedAt      *time.Time
	ScreenshotBytes int64
	// PDFBytes is a pdf action's kept PDF's size, or 0.
	PDFBytes int64
}

// ListSandboxActions lists up to limit of the account's session's actions
// with a seq below before (0: from the newest), newest first.
func (s *Store) ListSandboxActions(ctx context.Context, accountID, sessionID string, before, limit int) ([]SandboxActionSummary, error) {
	if !isUUID(sessionID) {
		return nil, ErrNotFound
	}
	if before <= 0 {
		before = 1 << 30
	}
	rows, err := s.q.ListSandboxActions(ctx, s.pool, sqlc.ListSandboxActionsParams{SessionID: sessionID, AccountID: accountID,
		BeforeSeq: int32(before), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list sandbox actions: %w", err)
	}
	out := make([]SandboxActionSummary, 0, len(rows))
	for _, row := range rows {
		a := SandboxActionSummary{ID: row.ID, Seq: int(row.Seq), Kind: row.Kind, State: row.State, CreatedAt: row.CreatedAt.Time.UTC(),
			ScreenshotBytes: row.ScreenshotBytes, PDFBytes: row.PdfBytes}
		if err := json.Unmarshal(row.Args, &a.Args); err != nil {
			return nil, fmt.Errorf("decode sandbox action %d: %w", row.Seq, err)
		}
		if row.ExitCode.Valid {
			code := int(row.ExitCode.Int32)
			a.ExitCode = &code
		}
		if row.FinishedAt.Valid {
			t := row.FinishedAt.Time.UTC()
			a.FinishedAt = &t
		}
		out = append(out, a)
	}
	return out, nil
}

// SandboxScreenshot is an action's kept screenshot: its artifact key and
// size. The zero value is none.
type SandboxScreenshot struct {
	Key   string
	Bytes int64
}

// SandboxPDF is a pdf action's kept PDF: its artifact key and size
// (ADR-20261208072512 §3). The zero value is none.
type SandboxPDF struct {
	Key   string
	Bytes int64
}

// SandboxActionKept is what an action kept in the artifact store: its
// screenshot, or a pdf action's PDF. The zero value is nothing.
type SandboxActionKept struct {
	Screenshot SandboxScreenshot
	PDF        SandboxPDF
}

// SandboxAction is an action as agentd sends it to its session.
type SandboxAction struct {
	ID        string
	SessionID string
	Seq       int
	Kind      string
	Args      SandboxActionArgs
}

// CreateSandboxAction records an action as session's next, linked to call.
// A call already recorded returns its action with existing set, so a
// retried invocation acts once.
func (s *Store) CreateSandboxAction(ctx context.Context, accountID, sessionID, kind string, args SandboxActionArgs,
	call SandboxTaskCall) (a SandboxAction, existing bool, err error) {
	session, parseErr := uuid.Parse(sessionID)
	if parseErr != nil || !isUUID(call.EndpointID) || call.ThreadID == "" || call.ToolCallID == "" || kind == "" {
		return SandboxAction{}, false, errors.New("create sandbox action: incomplete action")
	}
	var actionID string
	if kind == api.SandboxExecActionCheckpoint {
		actionID = uuid.NewString()
		args.CheckpointID = sandboxproto.JobArchiveSnapshotID(session.String(), actionID)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return SandboxAction{}, false, fmt.Errorf("encode sandbox action: %w", err)
	}
	row, err := s.q.InsertSandboxAction(ctx, s.pool, sqlc.InsertSandboxActionParams{ActionID: optText(actionID), SessionID: sessionID, AccountID: accountID,
		Kind: kind, Args: raw, EndpointID: call.EndpointID, ThreadID: call.ThreadID, ToolCallID: call.ToolCallID,
		IssuedAt: pgtype.Timestamptz{Time: call.IssuedAt, Valid: true}})
	if err == nil {
		s.nudgeSandboxAction(ctx, db.NotifySandboxActionCreated, sessionID)
		return SandboxAction{ID: row.ID, SessionID: sessionID, Seq: int(row.Seq), Kind: kind, Args: args}, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return SandboxAction{}, false, fmt.Errorf("insert sandbox action: %w", err)
	}
	found, err := s.q.SandboxActionByCall(ctx, s.pool, sqlc.SandboxActionByCallParams{EndpointID: call.EndpointID,
		ThreadID: call.ThreadID, ToolCallID: call.ToolCallID})
	if err != nil {
		return SandboxAction{}, false, fmt.Errorf("read sandbox action: %w", err)
	}
	if kind == api.SandboxExecActionCheckpoint {
		args.CheckpointID = sandboxproto.JobArchiveSnapshotID(found.SessionID, found.ID)
	}
	return SandboxAction{ID: found.ID, SessionID: found.SessionID, Seq: int(found.Seq), Kind: kind, Args: args}, true, nil
}

// NextSandboxActions returns, for each of sessionIDs that runs no action,
// its next pending one.
func (s *Store) NextSandboxActions(ctx context.Context, sessionIDs []string) ([]SandboxAction, error) {
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	rows, err := s.q.NextSandboxActions(ctx, s.pool, sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("list next sandbox actions: %w", err)
	}
	out := make([]SandboxAction, 0, len(rows))
	for _, row := range rows {
		a := SandboxAction{ID: row.ID, SessionID: row.SessionID, Seq: int(row.Seq), Kind: row.Kind}
		if err := json.Unmarshal(row.Args, &a.Args); err != nil {
			return nil, fmt.Errorf("decode sandbox action %s: %w", row.ID, err)
		}
		out = append(out, a)
	}
	return out, nil
}

// StartSandboxAction marks a pending action running under its session's
// lease. It reports false when the action is not pending or the lease is
// gone.
func (s *Store) StartSandboxAction(ctx context.Context, id, token string) (bool, error) {
	n, err := s.q.StartSandboxAction(ctx, s.pool, sqlc.StartSandboxActionParams{ID: id, LeaseToken: token})
	if err != nil {
		return false, fmt.Errorf("start sandbox action: %w", err)
	}
	return n == 1, nil
}

// FinishSandboxAction records a running action's end, and the screenshot
// or PDF it kept, under its session's lease. A nil exitCode is an action
// that never ran to its end.
func (s *Store) FinishSandboxAction(ctx context.Context, id, token string, exitCode *int, output []byte, kept SandboxActionKept) error {
	code := pgtype.Int4{}
	if exitCode != nil {
		code = pgtype.Int4{Int32: int32(*exitCode), Valid: true}
	}
	params := sqlc.FinishSandboxActionParams{ExitCode: code, Output: output, ID: id, LeaseToken: token}
	if shot := kept.Screenshot; shot.Key != "" && shot.Bytes > 0 {
		params.ScreenshotKey = pgtype.Text{String: shot.Key, Valid: true}
		params.ScreenshotBytes = pgtype.Int8{Int64: shot.Bytes, Valid: true}
	}
	if pdf := kept.PDF; pdf.Key != "" && pdf.Bytes > 0 {
		params.PdfKey = pgtype.Text{String: pdf.Key, Valid: true}
		params.PdfBytes = pgtype.Int8{Int64: pdf.Bytes, Valid: true}
	}
	// No row: the action is not running or the lease is gone, as before
	// the session id was returned; nothing ended, so nothing is nudged.
	// ADR-20261214102716 §3: a request_rules action that ran to a clean end
	// means the guest runs its revision. The action's end and that revision
	// commit together, so a failed second write is retried with the first.
	var row sqlc.FinishSandboxActionRow
	found := true
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		row, err = s.q.FinishSandboxAction(ctx, tx, params)
		if errors.Is(err, pgx.ErrNoRows) {
			found = false
			return nil
		}
		if err != nil {
			return fmt.Errorf("finish sandbox action: %w", err)
		}
		if row.Kind == api.SandboxBrowserActionRequestRules && exitCode != nil && *exitCode == 0 && row.RequestRulesRevision > 0 {
			if _, err := s.q.MarkSandboxSessionRequestRulesApplied(ctx, tx, sqlc.MarkSandboxSessionRequestRulesAppliedParams{
				SessionID: row.SessionID, Revision: row.RequestRulesRevision, LeaseToken: token}); err != nil {
				return fmt.Errorf("mark sandbox request rules applied: %w", err)
			}
		}
		return nil
	})
	if err != nil || !found {
		return err
	}
	// An HTTP API action is settled as it ends: apid has nothing to post.
	if row.Deliver {
		s.nudgeSandboxAction(ctx, db.NotifySandboxActionEnded, row.SessionID)
	}
	return nil
}

// EndOpenSandboxActions ends a session's actions in states without an end:
// running ones on a fresh claim, whose VM is gone, and every open one as
// the session ends.
func (s *Store) EndOpenSandboxActions(ctx context.Context, sessionID, token string, states ...string) error {
	toDeliver, err := s.q.EndOpenSandboxActions(ctx, s.pool, sqlc.EndOpenSandboxActionsParams{SessionID: sessionID, States: states,
		LeaseToken: token})
	if err != nil {
		return fmt.Errorf("end sandbox actions: %w", err)
	}
	if toDeliver > 0 {
		s.nudgeSandboxAction(ctx, db.NotifySandboxActionEnded, sessionID)
	}
	return nil
}

// endActionsOfEndedSessions ends the actions left open by sessions that
// ended without their agentd, and has apid answer their calls.
func (s *Store) endActionsOfEndedSessions(ctx context.Context) error {
	sessions, err := s.q.EndActionsOfEndedSandboxSessions(ctx, s.pool)
	if err != nil {
		return fmt.Errorf("end actions of ended sandbox sessions: %w", err)
	}
	for _, id := range sessions {
		s.nudgeSandboxAction(ctx, db.NotifySandboxActionEnded, id)
	}
	return nil
}

// nudgeSandboxAction sends channel, db.NotifySandboxActionCreated or
// db.NotifySandboxActionEnded, for session id (ADR-20261124075005
// amendment 20). Best effort: the row is recorded, and the receiver's poll
// finds it if the nudge is lost.
func (s *Store) nudgeSandboxAction(ctx context.Context, channel, id string) {
	if channel == db.NotifySandboxActionCreated {
		_ = s.q.NotifySandboxActionCreated(ctx, s.pool, id)
		return
	}
	_ = s.q.NotifySandboxActionEnded(ctx, s.pool, id)
}

// SandboxNudge is one of agentd's notifications: a request on a session
// (db.NotifySandboxSessionRequest), a new action on it
// (db.NotifySandboxActionCreated), or a session that became claimable
// (db.NotifySandboxSessionClaimable, with no SessionID).
type SandboxNudge struct {
	Channel   string
	SessionID string
}

// SandboxSessionNudges streams agentd's session requests and new actions
// through one subscription, so agentd parks one LISTEN connection for both
// even with the notify hub off (FAAS_DB_NOTIFY_HUB=0), where each
// subscription parks its own. A full buffer drops a nudge: the lease
// renewal and the action tick catch up.
func (s *Store) SandboxSessionNudges(ctx context.Context, log *slog.Logger) (<-chan SandboxNudge, error) {
	channels := []string{db.NotifySandboxSessionRequest, db.NotifySandboxActionCreated, db.NotifySandboxSessionClaimable,
		db.NotifySandboxExtractionDone}
	notes, err := db.SubscribeWithReconnect(ctx, s.pool, channels, log)
	if err != nil {
		return nil, fmt.Errorf("listen for sandbox session nudges: %w", err)
	}
	out := make(chan SandboxNudge, 64)
	go func() {
		defer close(out)
		for n := range notes {
			if !slices.Contains(channels, n.Channel) || (n.Channel != db.NotifySandboxSessionClaimable && !isUUID(n.Payload)) {
				continue
			}
			nudge := SandboxNudge{Channel: n.Channel, SessionID: n.Payload}
			if n.Channel == db.NotifySandboxSessionClaimable {
				nudge.SessionID = ""
			}
			select {
			case out <- nudge:
			default:
			}
		}
	}()
	return out, nil
}

// SandboxActionNudges streams the session ids sent on channel,
// db.NotifySandboxActionCreated or db.NotifySandboxActionEnded, until ctx
// ends. A full buffer drops a nudge: the consumer's poll catches up.
func (s *Store) SandboxActionNudges(ctx context.Context, channel string, log *slog.Logger) (<-chan string, error) {
	notes, err := db.SubscribeWithReconnect(ctx, s.pool, []string{channel}, log)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", channel, err)
	}
	ids := make(chan string, 64)
	go func() {
		defer close(ids)
		for n := range notes {
			if n.Channel != channel || !isUUID(n.Payload) {
				continue
			}
			select {
			case ids <- n.Payload:
			default:
			}
		}
	}()
	return ids, nil
}

// CreateBrowserSession admits a gregale_browser session and records its
// first action (a navigate) linked to call, in one transaction
// (ADR-20261117065818 §3). A call already recorded returns its session with
// existing set, so a retried open admits nothing more.
func (s *Store) CreateBrowserSession(ctx context.Context, a SandboxAdmission, args SandboxActionArgs, call SandboxTaskCall) (sb Sandbox,
	existing bool, err error) {
	if !a.Browser || a.Task != nil || args.URL == "" {
		return Sandbox{}, false, errors.New("create browser session: a browser session opens on a url")
	}
	return s.createActionSession(ctx, a, "navigate", args, call)
}

// SandboxThread is the thread a gregale_browser session answers, its state
// and how many actions it has had.
type SandboxThread struct {
	State      string
	EndpointID string
	ThreadID   string
	// Actions counts the session's actions but its capture reads, which
	// CaptureReads counts (ADR-20261206083500 amendment 1).
	Actions      int
	CaptureReads int
	// PDFs counts the session's pdf actions (ADR-20261208072512 §3).
	PDFs int
	// Extracts counts the session's extract actions (ADR-20261210083758 §5).
	Extracts int
	// Record: the session records its browser (ADR-20261201081510 §2).
	Record bool
	// Desktop: the session is a gregale_desktop session, not a browser
	// (ADR-20261124075005 amendment 4).
	Desktop bool
	// Browser: the session runs a browser; Exec: gregale_sandbox opened it
	// (ADR-20261207200000 §2), so it takes the exec kinds and no others.
	Browser bool
	Exec    bool
	// MaxActions is the session's own action cap, 0 for the plan's
	// (ADR-20261203195815 §4).
	MaxActions int
	// RunOpened: an agent run opened the session through the capability
	// gateway, so only that run acts on it (ADR-20261027090016 amendment 4).
	RunOpened bool
	// DesktopResolution is a desktop session's screen, WIDTHxHEIGHT, which
	// gregale_desktop scales its screenshots and points from
	// (ADR-20261124075005 amendment 17).
	DesktopResolution string
	// LastShot says an action of the session asked for a screenshot, and
	// LastShotScaleFrom is the last such action's ScaleFrom: empty when it
	// was answered full size (amendment 17).
	LastShot          bool
	LastShotScaleFrom string
	// KeptShotSeq is the session's last action that kept a screenshot, 0
	// for none, and KeptShotScaleFrom that action's ScaleFrom: a zoom crops
	// that screenshot, its region in the pixels the agent saw (amendment 19).
	KeptShotSeq       int
	KeptShotScaleFrom string
	// LastShotSeq is the session's last action that asked for a
	// screenshot, 0 for none: a zoom refuses when it is not KeptShotSeq,
	// as the screenshot the agent last saw was not kept (or is not taken
	// yet) and an older one would be cropped (amendment 19).
	LastShotSeq int
}

// BrowserOpen is what a gregale_browser open asks for (ADR-20261117065818
// §3): the page, how much of it the snapshot keeps, whether the session is
// recorded (ADR-20261201081510 §2), the account's egress proxy it leaves
// through (ADR-20261202083459 §1), and the session's own lifetime and
// action cap (ADR-20261203195815 §4; 0 is the plan's).
type BrowserOpen struct {
	URL         string
	MaxChars    int
	Record      bool
	EgressProxy string
	LifetimeS   int
	MaxActions  int
	// Locale, Timezone and Geolocation are the session's
	// (ADR-20261204171327 §1); apid checks them.
	Locale      string
	Timezone    string
	Geolocation *api.SandboxGeolocation
	// Device, Viewport and UserAgent are the session's device
	// (ADR-20261205144118 §1); apid checks them.
	Device    string
	Viewport  *api.SandboxViewport
	UserAgent string
	// CaptureBodies keeps bodies in the session's network capture
	// (ADR-20261206083500 §3).
	CaptureBodies bool
	// Dialogs is the session's dialog policy (ADR-20261206152828 §2); ""
	// is auto.
	Dialogs string
	// RequestRules are the session's request rules from its first page
	// (ADR-20261214102716 §6).
	RequestRules api.SandboxBrowserRequestRules
	// Credentials are the session's typed credentials (ADR-20261202083459
	// amendment 2): secret group values, never inline ones.
	Credentials []api.SandboxCredential
}

// BrowserSessionThread reads the account's gregale_browser session id. A
// session gregale_browser did not open is ErrNotFound.
func (s *Store) BrowserSessionThread(ctx context.Context, accountID, id string) (SandboxThread, error) {
	if !isUUID(id) {
		return SandboxThread{}, ErrNotFound
	}
	row, err := s.q.SandboxActionThread(ctx, s.pool, sqlc.SandboxActionThreadParams{SessionID: id, AccountID: accountID,
		CaptureKinds: api.SandboxBrowserReadBudgetKinds})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxThread{}, ErrNotFound
	}
	if err != nil {
		return SandboxThread{}, fmt.Errorf("read browser session: %w", err)
	}
	return SandboxThread{State: row.State, EndpointID: row.EndpointID, ThreadID: row.ThreadID, Actions: int(row.Actions),
		CaptureReads: int(row.CaptureReads), PDFs: int(row.Pdfs), Extracts: int(row.Extracts), Record: row.Record, Desktop: row.Desktop, MaxActions: int(row.MaxActions),
		DesktopResolution: row.DesktopResolution, LastShot: row.LastShot, LastShotScaleFrom: row.LastShotScaleFrom,
		KeptShotSeq: int(row.KeptShotSeq), KeptShotScaleFrom: row.KeptShotScaleFrom,
		LastShotSeq: int(row.LastShotSeq), Browser: row.Browser, Exec: api.IsSandboxExecActionKind(row.FirstKind),
		RunOpened: row.RunOpened}, nil
}

// SandboxActionEnd is an ended action whose result apid has not yet
// published into its thread. ExitCode is nil when the action never ran to
// its end.
type SandboxActionEnd struct {
	SandboxAction
	AccountID    string
	Call         SandboxTaskCall
	ExitCode     *int
	Output       []byte
	SessionState string
	OutcomeCode  string
	// ScreenshotBytes is the kept screenshot's size, or 0.
	ScreenshotBytes int64
	// PDFBytes is a pdf action's kept PDF's size, or 0.
	PDFBytes int64
}

// UndeliveredSandboxActions lists up to limit ended actions not yet
// published.
func (s *Store) UndeliveredSandboxActions(ctx context.Context, limit int) ([]SandboxActionEnd, error) {
	rows, err := s.q.ListUndeliveredSandboxActions(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list undelivered sandbox actions: %w", err)
	}
	out := make([]SandboxActionEnd, 0, len(rows))
	for _, row := range rows {
		end := SandboxActionEnd{SandboxAction: SandboxAction{ID: row.ID, SessionID: row.SessionID, Seq: int(row.Seq), Kind: row.Kind},
			AccountID: row.AccountID, Output: row.Output, SessionState: row.SessionState, OutcomeCode: row.OutcomeCode,
			ScreenshotBytes: row.ScreenshotBytes, PDFBytes: row.PdfBytes,
			Call: SandboxTaskCall{EndpointID: row.EndpointID, ThreadID: row.ThreadID, ToolCallID: row.ToolCallID, IssuedAt: row.IssuedAt.Time.UTC()}}
		if err := json.Unmarshal(row.Args, &end.Args); err != nil {
			return nil, fmt.Errorf("decode sandbox action %s: %w", row.ID, err)
		}
		if row.ExitCode.Valid {
			code := int(row.ExitCode.Int32)
			end.ExitCode = &code
		}
		out = append(out, end)
	}
	return out, nil
}

// MarkSandboxActionDelivered records that an action's result reached its
// thread, or that it never will.
func (s *Store) MarkSandboxActionDelivered(ctx context.Context, id string) error {
	if err := s.q.MarkSandboxActionDelivered(ctx, s.pool, id); err != nil {
		return fmt.Errorf("mark sandbox action delivered: %w", err)
	}
	return nil
}

// SandboxActionResult is one action as GET /v1/sandboxes/{id}/actions/{seq}
// shows it.
type SandboxActionResult struct {
	Kind       string
	Args       SandboxActionArgs
	State      string
	ExitCode   *int
	Output     []byte
	Screenshot SandboxScreenshot
	PDF        SandboxPDF
}

// SandboxActionResult reads the account's session id's action seq.
func (s *Store) SandboxActionResult(ctx context.Context, accountID, id string, seq int) (SandboxActionResult, error) {
	// seq is an int32 column: a larger number names no action, and must not
	// wrap to one that exists.
	if !isUUID(id) || seq < 1 || seq > math.MaxInt32 {
		return SandboxActionResult{}, ErrNotFound
	}
	row, err := s.q.GetSandboxAction(ctx, s.pool, sqlc.GetSandboxActionParams{SessionID: id, AccountID: accountID, Seq: int32(seq)})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxActionResult{}, ErrNotFound
	}
	if err != nil {
		return SandboxActionResult{}, fmt.Errorf("read sandbox action: %w", err)
	}
	out := SandboxActionResult{Kind: row.Kind, State: row.State, Output: row.Output,
		Screenshot: SandboxScreenshot{Key: row.ScreenshotKey, Bytes: row.ScreenshotBytes},
		PDF:        SandboxPDF{Key: row.PdfKey, Bytes: row.PdfBytes}}
	if err := json.Unmarshal(row.Args, &out.Args); err != nil {
		return SandboxActionResult{}, fmt.Errorf("decode sandbox action: %w", err)
	}
	if row.ExitCode.Valid {
		code := int(row.ExitCode.Int32)
		out.ExitCode = &code
	}
	return out, nil
}

// ExpiredSandboxScreenshot is a screenshot past its retention.
type ExpiredSandboxScreenshot struct {
	ActionID string
	Key      string
}

// ExpiredSandboxScreenshots lists up to limit screenshots of sessions that
// ended at least retention ago (ADR-20261117065818 §5).
func (s *Store) ExpiredSandboxScreenshots(ctx context.Context, retention time.Duration, limit int) ([]ExpiredSandboxScreenshot, error) {
	rows, err := s.q.ExpiredSandboxScreenshots(ctx, s.pool, sqlc.ExpiredSandboxScreenshotsParams{RetentionS: int32(retention.Seconds()),
		MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list expired sandbox screenshots: %w", err)
	}
	out := make([]ExpiredSandboxScreenshot, 0, len(rows))
	for _, row := range rows {
		out = append(out, ExpiredSandboxScreenshot{ActionID: row.ID, Key: row.ScreenshotKey})
	}
	return out, nil
}

// ClearSandboxScreenshot forgets a deleted screenshot's key.
func (s *Store) ClearSandboxScreenshot(ctx context.Context, actionID string) error {
	if err := s.q.ClearSandboxScreenshot(ctx, s.pool, actionID); err != nil {
		return fmt.Errorf("clear sandbox screenshot: %w", err)
	}
	return nil
}

// ExpiredSandboxPDFs lists up to limit kept PDFs of sessions that ended at
// least retention ago (ADR-20261208072512 §3), as ExpiredSandboxScreenshot
// names a screenshot.
func (s *Store) ExpiredSandboxPDFs(ctx context.Context, retention time.Duration, limit int) ([]ExpiredSandboxScreenshot, error) {
	rows, err := s.q.ExpiredSandboxPDFs(ctx, s.pool, sqlc.ExpiredSandboxPDFsParams{RetentionS: int32(retention.Seconds()),
		MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list expired sandbox pdfs: %w", err)
	}
	out := make([]ExpiredSandboxScreenshot, 0, len(rows))
	for _, row := range rows {
		out = append(out, ExpiredSandboxScreenshot{ActionID: row.ID, Key: row.PdfKey})
	}
	return out, nil
}

// ClearSandboxPDF forgets a deleted PDF's key.
func (s *Store) ClearSandboxPDF(ctx context.Context, actionID string) error {
	if err := s.q.ClearSandboxPDF(ctx, s.pool, actionID); err != nil {
		return fmt.Errorf("clear sandbox pdf: %w", err)
	}
	return nil
}
