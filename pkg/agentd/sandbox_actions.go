package agentd

// Browser actions (ADR-20261117065818 §2). apid records a gregale_browser
// action as a pending row; agentd, which holds the session, sends it on the
// session's stream once the session's vmmd announced actions, one at a time
// per session, and records its end under the session's lease. One query a
// second per replica finds the next action of every session it holds.

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// SandboxActionStore is the sandbox_actions surface agentd writes;
// *agentstore.Store implements it.
type SandboxActionStore interface {
	NextSandboxActions(ctx context.Context, sessionIDs []string) ([]agentstore.SandboxAction, error)
	StartSandboxAction(ctx context.Context, id, token string) (bool, error)
	FinishSandboxAction(ctx context.Context, id, token string, exitCode *int, output []byte, kept agentstore.SandboxActionKept) error
	EndOpenSandboxActions(ctx context.Context, sessionID, token string, states ...string) error
	ExpiredSandboxScreenshots(ctx context.Context, retention time.Duration, limit int) ([]agentstore.ExpiredSandboxScreenshot, error)
	ClearSandboxScreenshot(ctx context.Context, actionID string) error
	ExpiredSandboxPDFs(ctx context.Context, retention time.Duration, limit int) ([]agentstore.ExpiredSandboxScreenshot, error)
	ClearSandboxPDF(ctx context.Context, actionID string) error
}

// sandboxChallengeRecorder records that an action reached a CAPTCHA
// (ADR-20261202083459 §3); *agentstore.Store implements it.
type sandboxChallengeRecorder interface {
	RecordSandboxBrowserChallenge(ctx context.Context, sandboxID, token, provider, pageOrigin string, interval time.Duration) (bool, error)
}

// sandboxActionSlack is the time past an action's own timeout agentd waits
// for its end before it records the action as never ended.
const sandboxActionSlack = 30 * time.Second

// actionSession is a held session that takes actions, and the action it
// runs, if any.
type actionSession struct {
	ss       *session
	send     func(*scheddpb.SandboxRunRequest) error
	running  string
	deadline time.Time
	// helpReason is the running action's reason when it asks a person for
	// help: a desktop's request_help (ADR-20261124075005 amendment 27 §1) or
	// a browser's (ADR-20261202083459 amendment 1).
	helpReason string
	// extract is the running extract action's arguments; extracting is
	// set once its page is with outboundd (ADR-20261210083758 §3).
	extract    *api.SandboxBrowserExtract
	extracting bool
}

// sandboxActions is a replica's sessions that take actions.
type sandboxActions struct {
	mu       sync.Mutex
	sessions map[string]*actionSession
	// ended wakes the pump when an action ends, so the session's next
	// pending one goes out at once rather than on the next tick.
	ended chan struct{}
	// active is when a session was last held, or an action last started or
	// ended (unix nanoseconds): the pump polls fast only near it.
	active atomic.Int64
}

// sandboxActionTick is how often the pump looks for pending actions
// (SandboxConfig.ActionTick) within sandboxActionHot of the replica's last
// action activity. An agent sends its next action a few seconds after the
// last one's answer; past that window the pump polls on the session tick
// (SandboxConfig.Tick), as before ActionTick. Each poll reads only the
// idle held sessions' open rows (sandbox_actions_open_idx).
const (
	sandboxActionTick = 100 * time.Millisecond
	sandboxActionHot  = 30 * time.Second
)

// touch records action activity at now.
func (a *sandboxActions) touch(now time.Time) {
	a.active.Store(now.UnixNano())
}

// hot reports whether now is within sandboxActionHot of the last activity.
func (a *sandboxActions) hot(now time.Time) bool {
	return now.Sub(time.Unix(0, a.active.Load())) < sandboxActionHot
}

// holds reports whether the replica holds session id.
func (a *sandboxActions) holds(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.sessions[id]
	return ok
}

// actionEnded wakes the pump; a wake already waiting covers this one.
func (a *sandboxActions) actionEnded(now time.Time) {
	a.touch(now)
	select {
	case a.ended <- struct{}{}:
	default:
	}
}

func (a *sandboxActions) add(ss *session, send func(*scheddpb.SandboxRunRequest) error, now time.Time) {
	a.touch(now)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions == nil {
		a.sessions = map[string]*actionSession{}
	}
	a.sessions[ss.claim.ID] = &actionSession{ss: ss, send: send}
}

func (a *sandboxActions) remove(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, id)
}

// actionStore is the replica's action store, or nil when its store keeps
// no actions.
func (s *Sandboxes) actionStore() SandboxActionStore {
	st, _ := s.store.(SandboxActionStore)
	return st
}

// pumpActions sends held sessions their next actions until ctx ends: every
// ActionTick near action activity, every Tick otherwise, and at once when an
// action ends.
func (s *Sandboxes) pumpActions(ctx context.Context) {
	tick := time.NewTicker(s.scfg.ActionTick)
	defer tick.Stop()
	var polled time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if now := s.now(); !s.actions.hot(now) && now.Sub(polled) < s.scfg.Tick {
				continue
			}
		case <-s.actions.ended:
		}
		polled = s.now()
		if err := s.PumpActionsOnce(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("agentd: sandbox action pump failed", "err", err)
		}
	}
}

// PumpActionsOnce sends each held session that runs no action its next
// pending one, and ends the actions vmmd never answered.
func (s *Sandboxes) PumpActionsOnce(ctx context.Context) error {
	store := s.actionStore()
	if store == nil {
		return nil
	}
	now := s.now()
	var idle []string
	var overdue, extracting []*actionSession
	s.actions.mu.Lock()
	for id, as := range s.actions.sessions {
		switch {
		case as.running == "":
			idle = append(idle, id)
		case now.After(as.deadline):
			overdue = append(overdue, as)
		case as.extracting:
			extracting = append(extracting, as)
		}
	}
	s.actions.mu.Unlock()
	for _, as := range overdue {
		s.actions.mu.Lock()
		running, extracting, extract := as.running, as.extracting, as.extract != nil
		s.actions.mu.Unlock()
		if extracting {
			code := 1
			s.endAction(ctx, as, running, &code, extractFailure(api.CodeSandboxExtractTimeout,
				"the model did not answer within the extraction's time"), agentstore.SandboxActionKept{})
		} else {
			s.endAction(ctx, as, running, nil, []byte("the action did not finish within its timeout"), agentstore.SandboxActionKept{})
		}
		if extract {
			// An extraction handed off just now is no longer read.
			s.dropExtraction(ctx, running)
		}
	}
	s.endExtractions(ctx, extracting)
	s.pumpDesktopRuns(ctx)
	if len(idle) == 0 {
		return nil
	}
	next, err := store.NextSandboxActions(ctx, idle)
	if err != nil {
		return err
	}
	for _, action := range next {
		s.actions.mu.Lock()
		as := s.actions.sessions[action.SessionID]
		s.actions.mu.Unlock()
		if as != nil {
			s.startAction(ctx, store, as, action)
		}
	}
	return nil
}

// startAction marks an action running under the session's lease and sends
// it to the session's VM.
func (s *Sandboxes) startAction(ctx context.Context, store SandboxActionStore, as *actionSession, a agentstore.SandboxAction) {
	plan := api.Plan(as.ss.claim.Plan)
	if !plan.Valid() {
		return
	}
	timeout := time.Duration(api.SandboxBrowserActionTimeoutSec[plan.PlanIndex()]) * time.Second
	if api.IsSandboxExecActionKind(a.Kind) {
		// ADR-20261207200000 §3: an exec runs up to its own timeout.
		var timeoutS int
		if a.Args.Exec != nil {
			timeoutS = a.Args.Exec.TimeoutS
		}
		timeout = time.Duration(api.SandboxExecTimeout(plan, a.Kind, timeoutS)) * time.Second
	}
	if a.Kind == api.SandboxDesktopActionRunFiles {
		// ADR-20261215080439 amendment 8: storing a run's files.
		timeout = time.Duration(api.SandboxDesktopRunFilesTimeoutSec) * time.Second
	}
	if a.Kind == api.SandboxDesktopActionSteps {
		// ADR-20261124075005 amendment 23: the steps run as one action.
		timeout = time.Duration(api.SandboxDesktopStepsTimeoutSec) * time.Second
	}
	if api.SandboxDesktopReadsText(a.Kind, a.Args.Text, a.Args.X != nil) {
		// Amendment 25: reading the screen's text has its own time.
		timeout = max(timeout, time.Duration(api.SandboxDesktopTextTimeoutSec)*time.Second)
	}
	started, err := store.StartSandboxAction(ctx, a.ID, as.ss.claim.LeaseToken)
	if err != nil || !started {
		if err != nil {
			s.log.Warn("agentd: start sandbox action", "sandbox_id", as.ss.claim.ID, "action_id", a.ID, "err", err)
		}
		return
	}
	s.actions.mu.Lock()
	as.running, as.deadline = a.ID, s.now().Add(timeout+sandboxActionSlack)
	as.helpReason = ""
	if a.Kind == api.SandboxDesktopActionRequestHelp || a.Kind == api.SandboxBrowserActionRequestHelp {
		as.helpReason = a.Args.Text
	}
	as.extract, as.extracting = nil, false
	if a.Kind == api.SandboxBrowserActionExtract {
		as.extract = a.Args.Extract
	}
	s.actions.mu.Unlock()
	s.actions.touch(s.now())
	if api.IsArtifactTransfer(a.Kind) {
		// The queue may have waited past an artifact or grant deadline.
		access, ok := store.(interface {
			CanTransferAgentArtifact(context.Context, string) (bool, error)
		})
		allowed := false
		if ok && as.ss.claim.Exec {
			allowed, err = access.CanTransferAgentArtifact(ctx, a.ID)
		}
		if !allowed || err != nil {
			s.endAction(ctx, as, a.ID, nil, []byte("the artifact transfer is no longer authorized"), agentstore.SandboxActionKept{})
			return
		}
	}
	maxChars := a.Args.MaxChars
	if maxChars <= 0 {
		maxChars = api.SandboxBrowserSnapshotDefaultChars
	}
	frame := &scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Action{Action: &scheddpb.SandboxRunAction{
		ActionId: a.ID, Kind: a.Kind, Url: a.Args.URL, Ref: int32(a.Args.Ref), Text: a.Args.Text, Submit: a.Args.Submit,
		Key: a.Args.Key, Direction: a.Args.Direction, MaxChars: int32(maxChars), TimeoutMs: timeout.Milliseconds(),
		MaxOutputBytes: int64(api.SandboxTaskOutputMaxBytes), Screenshot: a.Args.Screenshot, Values: a.Args.Values,
		WaitFor: a.Args.WaitFor, WaitMs: a.Args.WaitMS, Paths: a.Args.Paths, Tab: int32(a.Args.Tab),
		Desktop: desktopActionFrame(a), McpTool: a.Args.Tool, McpArguments: a.Args.Arguments, Capture: captureFrame(a),
		Dialog: dialogFrame(a), StorageState: storageStateFrame(a), Exec: execFrame(a), FullPage: a.Args.FullPage, Pdf: pdfFrame(a),
		ExtractSelector: extractSelector(a), RequestRules: requestRulesFrame(a)}}}
	browserFormFrame(a, frame.GetAction())
	if err := as.send(frame); err != nil {
		s.endAction(ctx, as, a.ID, nil, []byte("the session's VM is gone"), agentstore.SandboxActionKept{})
	}
}

// takesActions reports whether a session runs actions: a browser takes
// browser actions, a desktop desktop ones (ADR-20261124075005 amendment 4),
// and a session gregale_sandbox opened the exec kinds (ADR-20261207200000
// §2). A task session takes none, and no other session is polled.
func takesActions(claim agentstore.SandboxClaim) bool {
	return claim.Task == nil && (claim.Browser || claim.DesktopResolution != "" || claim.Exec)
}

// execFrame is an exec session action's fields on the stream, or nil for
// another kind.
func execFrame(a agentstore.SandboxAction) *scheddpb.SandboxRunExecAction {
	e := a.Args.Exec
	if e == nil || !api.IsSandboxExecActionKind(a.Kind) {
		return nil
	}
	return &scheddpb.SandboxRunExecAction{Argv: e.Argv, Shell: e.Shell, Workdir: e.Workdir, Env: e.Env,
		TimeoutS: int32(e.TimeoutS), Path: e.Path, Content: e.Content, Mode: e.Mode, Depth: int32(e.Depth)} //nolint:gosec // G115: validated by apid.
}

// desktopReadOnlyKinds are the desktop actions that change nothing on the
// screen; their settle wait defaults to none (ADR-20261124075005 amendment
// 15), as the guest would wait its whole bound for a change.
var desktopReadOnlyKinds = []string{"desktop_screenshot", "desktop_windows", "desktop_tree", api.SandboxDesktopActionFindText,
	api.SandboxDesktopActionHelpStatus}

// desktopActionFrame is a desktop_ action's fields on the stream, or nil
// for a browser action. A point is sent when the action has one; the
// settle wait's bound defaults to SandboxDesktopSettleDefaultMS (the guest
// ends it early once the screen is quiet, ADR-20261124075005 amendment 14),
// or to none for an action that changes nothing.
func desktopActionFrame(a agentstore.SandboxAction) *scheddpb.SandboxRunDesktopAction {
	if !agentstore.IsDesktopAction(a.Kind) {
		return nil
	}
	settle := api.SandboxDesktopSettleDefaultMS
	if slices.Contains(desktopReadOnlyKinds, a.Kind) {
		settle = 0
	}
	d := &scheddpb.SandboxRunDesktopAction{Button: a.Args.Button, Double: a.Args.Double, Triple: a.Args.Triple, Amount: int32(a.Args.Amount), //nolint:gosec // G115: validated scroll amount.
		Keys: a.Args.Keys, App: a.Args.App, AppArgs: a.Args.AppArgs, Target: a.Args.Target, SettleMs: int32(settle), //nolint:gosec // G115: a settle limit.
		Ref: int32(a.Args.Ref), ElementAction: a.Args.ElementAction, Scope: a.Args.Scope} //nolint:gosec // G115: validated tree ref.
	if a.Args.X != nil && a.Args.Y != nil {
		d.X, d.Y, d.HasPoint = int32(*a.Args.X), int32(*a.Args.Y), true //nolint:gosec // G115: validated screen point.
	}
	if a.Args.ToX != nil && a.Args.ToY != nil {
		d.ToX, d.ToY = int32(*a.Args.ToX), int32(*a.Args.ToY) //nolint:gosec // G115: validated screen point.
	}
	if a.Args.SettleMS != nil {
		d.SettleMs = int32(*a.Args.SettleMS) //nolint:gosec // G115: validated settle wait.
	}
	if a.Kind == api.SandboxDesktopActionSteps {
		// ADR-20261124075005 amendment 23: each step as its kind's fields;
		// vmmd waits SandboxDesktopSettleDefaultMS after each but the last.
		for _, st := range a.Args.Steps {
			if st.Kind == api.SandboxDesktopStepWait {
				// ADR-20261215080439 amendment 5: settle_ms carries the pause.
				d.Steps = append(d.Steps, &scheddpb.SandboxRunDesktopStep{Kind: st.Kind,
					Desktop: &scheddpb.SandboxRunDesktopAction{SettleMs: int32(st.WaitMS), UntilQuiet: st.UntilQuiet}}) //nolint:gosec // G115: validated wait.
				continue
			}
			step := desktopActionFrame(agentstore.SandboxAction{Kind: st.Kind, Args: st.Args()})
			d.Steps = append(d.Steps, &scheddpb.SandboxRunDesktopStep{Kind: st.Kind, Text: st.Text, Direction: st.Direction, Desktop: step})
		}
	}
	return d
}

// actionDone records the end vmmd reported. A command that could not run
// is exit code -1 with its reason as the output.
func (s *Sandboxes) actionDone(ctx context.Context, ss *session, d *scheddpb.SandboxRunActionDone) {
	s.actions.mu.Lock()
	as := s.actions.sessions[ss.claim.ID]
	s.actions.mu.Unlock()
	if as == nil {
		return
	}
	code, output := int(d.GetExitCode()), d.GetOutput()
	if d.GetError() != "" {
		code, output = -1, []byte(d.GetError())
	} else if d.GetTimedOut() {
		code, output = -1, []byte("the action timed out")
	}
	s.actions.mu.Lock()
	extract, mine := as.extract, as.running == d.GetActionId() && !as.extracting
	s.actions.mu.Unlock()
	if extract != nil && mine {
		// ADR-20261210083758 §3: the page goes to outboundd, and the
		// action ends with the model's answer.
		if code == 0 {
			var waits bool
			if waits, output = s.handOffExtraction(ctx, as, d.GetActionId(), extract, output); waits {
				return
			}
		} else {
			output = extractGuestFailure(output)
		}
		code = 1
		s.endAction(ctx, as, d.GetActionId(), &code, output, agentstore.SandboxActionKept{})
		return
	}
	var kept agentstore.SandboxActionKept
	// vmmd stored them at the keys it derives from the session and action.
	if n := d.GetScreenshotBytes(); n > 0 && n <= int64(api.SandboxScreenshotMaxBytes) {
		kept.Screenshot = agentstore.SandboxScreenshot{Key: storagekey.SandboxScreenshot(ss.claim.AccountID, ss.claim.ID, d.GetActionId()), Bytes: n}
	}
	if n := d.GetPdfBytes(); n > 0 && n <= int64(api.SandboxBrowserPDFMaxBytes) {
		kept.PDF = agentstore.SandboxPDF{Key: storagekey.SandboxPDF(ss.claim.AccountID, ss.claim.ID, d.GetActionId()), Bytes: n}
	}
	s.endAction(ctx, as, d.GetActionId(), &code, output, kept)
}

// endAction records an action's end once and frees its session for the
// next. Only the action the session runs ends; a late end of an action
// already ended is dropped.
func (s *Sandboxes) endAction(ctx context.Context, as *actionSession, id string, code *int, output []byte, kept agentstore.SandboxActionKept) {
	s.actions.mu.Lock()
	if as.running != id {
		s.actions.mu.Unlock()
		return
	}
	as.running = ""
	helpReason := as.helpReason
	as.helpReason = ""
	s.actions.mu.Unlock()
	if store := s.actionStore(); store != nil {
		succeeded := code != nil && *code == 0
		// A help request is recorded before its action reads as finished: a
		// hosted run parks as soon as it does, and only an acting run asks
		// past the interval.
		switch {
		case succeeded && helpReason != "" && as.ss.claim.Browser:
			s.recordBrowserHelp(ctx, store, as.ss.claim, helpReason, output)
		case succeeded && helpReason != "":
			s.recordDesktopHelp(ctx, store, as.ss.claim, helpReason, output)
		}
		if err := store.FinishSandboxAction(context.WithoutCancel(ctx), id, as.ss.claim.LeaseToken, code, output, kept); err != nil {
			s.log.Warn("agentd: finish sandbox action", "sandbox_id", as.ss.claim.ID, "action_id", id, "err", err)
		}
		s.actions.actionEnded(s.now())
		if succeeded && helpReason == "" {
			s.recordChallenge(ctx, store, as.ss.claim, output)
		}
	}
}

// recordChallenge asks a person to solve the CAPTCHA an action's page
// shows, when it shows one (ADR-20261202083459 §3).
func (s *Sandboxes) recordChallenge(ctx context.Context, store SandboxActionStore, claim agentstore.SandboxClaim, output []byte) {
	rec, ok := store.(sandboxChallengeRecorder)
	if !ok {
		return
	}
	provider, origin, ok := actionChallenge(output)
	if !ok {
		return
	}
	asked, err := rec.RecordSandboxBrowserChallenge(context.WithoutCancel(ctx), claim.ID, claim.LeaseToken, provider, origin,
		time.Duration(api.SandboxBrowserChallengeNotifyIntervalSec)*time.Second)
	if err != nil {
		s.log.Warn("agentd: record browser challenge", "sandbox_id", claim.ID, "err", err)
		return
	}
	if asked && s.metrics != nil {
		s.metrics.browserChallenges.WithLabelValues(provider).Inc()
	}
}

// sandboxDesktopHelpRecorder records a desktop agent's help request
// (ADR-20261124075005 amendment 27 §1); *agentstore.Store implements it.
type sandboxDesktopHelpRecorder interface {
	RecordSandboxDesktopHelp(ctx context.Context, sandboxID, token, reason, pageOrigin string, interval time.Duration) (bool, error)
}

// recordDesktopHelp asks a person to help a desktop session's agent, with
// the page origin the guest printed.
func (s *Sandboxes) recordDesktopHelp(ctx context.Context, store SandboxActionStore, claim agentstore.SandboxClaim, reason string, output []byte) {
	rec, ok := store.(sandboxDesktopHelpRecorder)
	if !ok || !slices.Contains(api.SandboxDesktopHelpReasons, reason) {
		return
	}
	asked, err := rec.RecordSandboxDesktopHelp(context.WithoutCancel(ctx), claim.ID, claim.LeaseToken, reason, desktopHelpOrigin(output),
		time.Duration(api.SandboxBrowserChallengeNotifyIntervalSec)*time.Second)
	if err != nil {
		s.log.Warn("agentd: record desktop help", "sandbox_id", claim.ID, "err", err)
		return
	}
	if asked && s.metrics != nil {
		s.metrics.desktopHelp.WithLabelValues(reason).Inc()
	}
}

// sandboxBrowserHelpRecorder records a browser agent's help request
// (ADR-20261202083459 amendment 1); *agentstore.Store implements it.
type sandboxBrowserHelpRecorder interface {
	RecordSandboxBrowserHelp(ctx context.Context, sandboxID, token, reason, pageOrigin string, interval time.Duration) (bool, error)
}

// recordBrowserHelp asks a person to help a browser session's agent, with
// the origin of the page its snapshot shows.
func (s *Sandboxes) recordBrowserHelp(ctx context.Context, store SandboxActionStore, claim agentstore.SandboxClaim, reason string, output []byte) {
	rec, ok := store.(sandboxBrowserHelpRecorder)
	if !ok || !slices.Contains(api.SandboxBrowserHelpReasons, reason) {
		return
	}
	var snap struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(output, &snap) // An unreadable snapshot names no site.
	asked, err := rec.RecordSandboxBrowserHelp(context.WithoutCancel(ctx), claim.ID, claim.LeaseToken, reason, pageOrigin(snap.URL),
		time.Duration(api.SandboxBrowserChallengeNotifyIntervalSec)*time.Second)
	if err != nil {
		s.log.Warn("agentd: record browser help", "sandbox_id", claim.ID, "err", err)
		return
	}
	if asked && s.metrics != nil {
		s.metrics.browserHelp.WithLabelValues(reason).Inc()
	}
}

// desktopHelpOrigin is the page origin request-help printed: scheme and
// host only, or empty.
func desktopHelpOrigin(output []byte) string {
	var out struct {
		Origin string `json:"origin"`
	}
	if json.Unmarshal(output, &out) != nil {
		return ""
	}
	return pageOrigin(out.Origin)
}

// pageOrigin is a page URL's scheme and host, or empty when it is not an
// http or https page's or is too long to tell a person.
func pageOrigin(page string) string {
	u, err := url.Parse(page)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	origin := u.Scheme + "://" + u.Host
	if len(origin) > 512 {
		return ""
	}
	return origin
}

// actionChallenge reads the challenge an action's snapshot reports: its
// provider, and the page's origin (never its path or query).
func actionChallenge(output []byte) (provider, origin string, ok bool) {
	var snap struct {
		URL       string `json:"url"`
		Challenge *struct {
			Kind     string `json:"kind"`
			Provider string `json:"provider"`
		} `json:"challenge"`
	}
	if json.Unmarshal(output, &snap) != nil || snap.Challenge == nil || snap.Challenge.Kind != "captcha" {
		return "", "", false
	}
	// The guest prints the provider: only the ones gregale-browser names
	// reach the metric's label and the row, so a tenant cannot mint series.
	provider = snap.Challenge.Provider
	if !challengeProviders[provider] {
		provider = "unknown"
	}
	if u, err := url.Parse(snap.URL); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		origin = u.Scheme + "://" + u.Host
	}
	if len(origin) > 512 {
		origin = ""
	}
	return provider, origin, true
}

var challengeProviders = map[string]bool{"cloudflare": true, "recaptcha": true, "hcaptcha": true, "arkose": true,
	"datadome": true, "perimeterx": true}

// endOpenActions ends a session's actions in states: running ones as a
// fresh claim starts, since their VM is gone, and every open one as the
// session ends.
func (s *Sandboxes) endOpenActions(ctx context.Context, claim agentstore.SandboxClaim, states ...string) {
	store := s.actionStore()
	if store == nil || !takesActions(claim) {
		return
	}
	if err := store.EndOpenSandboxActions(context.WithoutCancel(ctx), claim.ID, claim.LeaseToken, states...); err != nil {
		s.log.Warn("agentd: end sandbox actions", "sandbox_id", claim.ID, "err", err)
	}
}

// screenshotSweepBatch bounds the screenshots one sweep deletes.
const screenshotSweepBatch = 200

// sweepScreenshots deletes screenshots of sessions that ended
// SandboxScreenshotRetentionSec ago (ADR-20261117065818 §5), and pdf
// actions' PDFs of sessions that ended SandboxBrowserPDFRetentionSec ago
// (ADR-20261208072512 §3), and forgets their keys. They live in the store
// workspaces do.
func (s *Sandboxes) sweepScreenshots(ctx context.Context) error {
	store := s.actionStore()
	if store == nil || s.scfg.Workspaces == nil {
		return nil
	}
	return errors.Join(
		s.sweepKept(ctx, "screenshots", time.Duration(api.SandboxScreenshotRetentionSec)*time.Second,
			store.ExpiredSandboxScreenshots, store.ClearSandboxScreenshot),
		s.sweepKept(ctx, "pdfs", time.Duration(api.SandboxBrowserPDFRetentionSec)*time.Second,
			store.ExpiredSandboxPDFs, store.ClearSandboxPDF))
}

// sweepKept deletes one sweep's batch of an action's kept files past
// retention, as expired lists them, and forgets each key with forget.
func (s *Sandboxes) sweepKept(ctx context.Context, what string, retention time.Duration,
	expired func(context.Context, time.Duration, int) ([]agentstore.ExpiredSandboxScreenshot, error),
	forget func(context.Context, string) error) error {
	due, err := expired(ctx, retention, screenshotSweepBatch)
	if err != nil {
		return err
	}
	var errs []error
	for _, f := range due {
		if err := s.scfg.Workspaces.Delete(ctx, f.Key); err != nil && !errors.Is(err, storage.ErrNotFound) {
			errs = append(errs, err)
			continue
		}
		if err := forget(ctx, f.ActionID); err != nil {
			errs = append(errs, err)
		}
	}
	if n := len(due) - len(errs); n > 0 {
		s.log.Info("agentd: deleted sandbox "+what, "count", n)
	}
	return errors.Join(errs...)
}
