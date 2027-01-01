package agentd

// Hosted computer-use runs (ADR-20261215080439 §4, §5). outboundd stores a
// run's model turn and sets it acting; agentd, which holds the session,
// runs the turn's tool calls in order as ordinary session actions (each
// idempotent by run, step and call, so a replica that takes the session
// over acts once), scales the screenshots the model gets back, and hands
// the run back to the model. A request_help parks the run until the person
// hands the desktop back, or the help hold runs out.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/desktopscale"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// desktopRunStore is the surface agentd works runs through;
// *agentstore.Store implements it.
type desktopRunStore interface {
	SandboxDesktopRunsToAct(ctx context.Context, sessionIDs []string) ([]agentstore.ActingSandboxDesktopRun, error)
	SaveSandboxDesktopRunResults(ctx context.Context, r agentstore.ActingSandboxDesktopRun, results []agentstore.SandboxDesktopRunResult,
		done bool) (bool, error)
	CloseSessionsOfEndedOneCallRuns(ctx context.Context, sessionIDs []string) (int, error)
	WaitSandboxDesktopRun(ctx context.Context, r agentstore.ActingSandboxDesktopRun, reason string) (bool, error)
	ResumeSandboxDesktopRun(ctx context.Context, r agentstore.ActingSandboxDesktopRun) (bool, error)
	FailActingSandboxDesktopRun(ctx context.Context, runID, code, detail string) (bool, error)
	CreateSandboxAPIAction(ctx context.Context, accountID, sessionID, kind string, args agentstore.SandboxActionArgs,
		idempotencyKey string, maxActions int) (agentstore.SandboxAction, bool, error)
	SandboxActionResult(ctx context.Context, accountID, id string, seq int) (agentstore.SandboxActionResult, error)
}

// desktopRuns is the runs a replica works now, so a pump never starts a
// second worker on one, and when each waiting run last checked its guest.
type desktopRuns struct {
	mu       sync.Mutex
	inflight map[string]bool
	polled   map[string]time.Time
	// listed is when the pump last read the runs to act.
	listed time.Time
}

// due reports whether the pump should read the runs to act at now: at most
// every desktopRunList, as the action pump ticks far more often.
func (d *desktopRuns) due(now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if now.Sub(d.listed) < desktopRunList {
		return false
	}
	d.listed = now
	return true
}

func (d *desktopRuns) take(id string, now time.Time, waiting bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.inflight == nil {
		d.inflight, d.polled = map[string]bool{}, map[string]time.Time{}
	}
	if d.inflight[id] {
		return false
	}
	if waiting && now.Sub(d.polled[id]) < time.Duration(api.SandboxDesktopRunHelpPollSec)*time.Second {
		return false
	}
	d.inflight[id] = true
	if waiting {
		d.polled[id] = now
	}
	return true
}

func (d *desktopRuns) release(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.inflight, id)
}

// desktopRunPoll is how often agentd reads an action a run waits on, and
// desktopRunList how often the pump reads the runs to act.
const (
	desktopRunPoll = 200 * time.Millisecond
	desktopRunList = time.Second
)

// pumpDesktopRuns starts a worker for each acting run of a desktop or
// browser (sandbox_browser_runs.go) session
// this replica holds, and for each waiting one due a check.
func (s *Sandboxes) pumpDesktopRuns(ctx context.Context) {
	if !s.scfg.DesktopRuns && !s.scfg.BrowserRuns {
		return
	}
	store, ok := s.store.(desktopRunStore)
	if !ok || !s.desktopRuns.due(s.now()) {
		return
	}
	held := map[string]*actionSession{}
	s.actions.mu.Lock()
	for id, as := range s.actions.sessions {
		if as.ss.claim.DesktopResolution != "" && s.scfg.DesktopRuns || as.ss.claim.Browser && s.scfg.BrowserRuns {
			held[id] = as
		}
	}
	s.actions.mu.Unlock()
	if len(held) == 0 {
		return
	}
	ids := make([]string, 0, len(held))
	for id := range held {
		ids = append(ids, id)
	}
	// A one-call run's session ends with it (ADR-20261223230500 §6): at once
	// here, so it does not bill until the sweep, which also covers sessions
	// no replica holds.
	if _, err := store.CloseSessionsOfEndedOneCallRuns(ctx, ids); err != nil {
		s.log.Warn("agentd: close sessions of ended one-call runs", "err", err)
	}
	runs, err := store.SandboxDesktopRunsToAct(ctx, ids)
	if err != nil {
		s.log.Warn("agentd: list sandbox desktop runs to act", "err", err)
		return
	}
	for _, r := range runs {
		as := held[r.SessionID]
		if as == nil || !s.desktopRuns.take(r.ID, s.now(), r.State == api.SandboxDesktopRunWaitingForPerson) {
			continue
		}
		go func() {
			defer s.desktopRuns.release(r.ID)
			s.workDesktopRun(context.WithoutCancel(ctx), store, as, r)
		}()
	}
}

// sandbox_desktop_run_actions_total's results.
const (
	desktopRunOK     = "ok"
	desktopRunErr    = "error"
	desktopRunNotRun = "not_executed"
	desktopRunHelp   = "help"
)

// countDesktopRunAction counts one tool call's result.
func (s *Sandboxes) countDesktopRunAction(result string) {
	if s.metrics != nil {
		s.metrics.desktopRunActions.WithLabelValues(result).Inc()
	}
}

// desktopRunWork is one worker's view of a run's step.
type desktopRunWork struct {
	store desktopRunStore
	as    *actionSession
	run   agentstore.ActingSandboxDesktopRun
	// screenW, screenH is the session's screen; the model sees it scaled
	// to fit api.SandboxDesktopScaleWidth x api.SandboxDesktopScaleHeight.
	screenW, screenH int
	// browser is a browser session's run (ADR-20261223230500); its screen
	// is the page's viewport. screens is its screenshots view.
	browser, screens bool
}

// workDesktopRun runs the step's tool calls that have no result yet.
func (s *Sandboxes) workDesktopRun(ctx context.Context, store desktopRunStore, as *actionSession, r agentstore.ActingSandboxDesktopRun) {
	if r.Ending {
		s.endDesktopRunWithFiles(ctx, &desktopRunWork{store: store, as: as, run: r})
		return
	}
	browser := as.ss.claim.Browser
	w, h, ok := desktopscale.ParseSize(as.ss.claim.DesktopResolution)
	if !ok && !browser {
		s.failDesktopRun(ctx, store, r.ID, api.CodeSandboxDesktopRunFailed, "the desktop's screen size is unknown")
		return
	}
	if browser {
		w, h = browserViewport(as.ss.claim.Device)
	}
	work := &desktopRunWork{store: store, as: as, run: r, screenW: w, screenH: h, browser: browser,
		screens: browser && r.View == api.SandboxBrowserRunViewScreenshots}
	if r.FilesMode != "" && r.Steps == 1 && len(r.Results) == 0 {
		s.prepareDesktopRunFiles(ctx, work)
	}
	uses, err := desktoprun.ToolUses(r.Content)
	if err != nil {
		s.failDesktopRun(ctx, store, r.ID, api.CodeSandboxDesktopRunFailed, "the model's turn could not be read")
		return
	}
	results := append([]agentstore.SandboxDesktopRunResult(nil), r.Results...)
	answered := map[string]bool{}
	failed := false
	for _, res := range results {
		answered[res.ToolUseID] = true
		failed = failed || res.IsError
	}
	if r.State == api.SandboxDesktopRunWaitingForPerson {
		res, resumed := s.checkDesktopHelp(ctx, work, uses)
		if !resumed {
			return
		}
		results = append(results, res)
		answered[res.ToolUseID] = true
		if ok, err := store.SaveSandboxDesktopRunResults(ctx, r, results, false); err != nil || !ok {
			return
		}
	}
	for i := 0; i < len(uses); i++ {
		u := uses[i]
		if answered[u.ID] {
			continue
		}
		if failed && !u.Always {
			results = append(results, desktopRunNotExecuted(u))
			s.countDesktopRunAction(desktopRunNotRun)
			continue
		}
		if s.scfg.DesktopRunSteps && !browser {
			if g, ok := planDesktopRunGroup(uses, i, answered, w, h, s.scfg.DesktopRunWaitSteps); ok {
				if s.scfg.DesktopRunQuietWaits {
					g.untilQuiet()
				}
				group := s.runDesktopRunGroup(ctx, work, uses, g)
				if group == nil {
					return
				}
				for _, res := range group {
					results = append(results, res)
					failed = failed || res.IsError
					s.countDesktopRunAction(desktopRunOutcome(res))
				}
				if ok, err := store.SaveSandboxDesktopRunResults(ctx, r, results, false); err != nil || !ok {
					return
				}
				i += len(group) - 1
				continue
			}
		}
		res, park := s.runDesktopRunTool(ctx, work, i, u)
		if park != "" {
			s.countDesktopRunAction(desktopRunHelp)
			// The help request went out: the results so far wait with the run.
			if _, err := store.SaveSandboxDesktopRunResults(ctx, r, results, false); err != nil {
				s.log.Warn("agentd: save sandbox desktop run results", "run_id", r.ID, "err", err)
				return
			}
			if _, err := store.WaitSandboxDesktopRun(ctx, r, park); err != nil {
				s.log.Warn("agentd: park sandbox desktop run", "run_id", r.ID, "err", err)
			}
			return
		}
		if res.ToolUseID == "" {
			// The run ended underneath (cancelled, or failed with why).
			return
		}
		results = append(results, res)
		failed = failed || res.IsError
		if res.IsError {
			s.countDesktopRunAction(desktopRunErr)
		} else {
			s.countDesktopRunAction(desktopRunOK)
		}
		if ok, err := store.SaveSandboxDesktopRunResults(ctx, r, results, false); err != nil || !ok {
			// Cancelled, or another replica took the session: stop here.
			return
		}
	}
	if _, err := store.SaveSandboxDesktopRunResults(ctx, r, results, true); err != nil {
		s.log.Warn("agentd: save sandbox desktop run results", "run_id", r.ID, "err", err)
	}
}

// desktopRunOutcome is a result's sandbox_desktop_run_actions_total label.
func desktopRunOutcome(res agentstore.SandboxDesktopRunResult) string {
	switch {
	case res.Text == desktoprun.NotExecuted:
		return desktopRunNotRun
	case res.IsError:
		return desktopRunErr
	}
	return desktopRunOK
}

// failDesktopRun ends a run agentd cannot work any more. One with an output
// folder on a live desktop is held instead, and the next pump stores its files
// and ends it.
func (s *Sandboxes) failDesktopRun(ctx context.Context, store desktopRunStore, runID, code, detail string) {
	if _, err := store.FailActingSandboxDesktopRun(ctx, runID, code, detail); err != nil {
		s.log.Warn("agentd: fail sandbox desktop run", "run_id", runID, "err", err)
	}
}

func desktopRunNotExecuted(u desktoprun.ToolUse) agentstore.SandboxDesktopRunResult {
	return agentstore.SandboxDesktopRunResult{ToolUseID: u.ID, Toolset: u.Toolset, Member: u.Name, Input: u.Input, IsError: true,
		Text: desktoprun.NotExecuted}
}

func desktopRunError(u desktoprun.ToolUse, text string) agentstore.SandboxDesktopRunResult {
	return agentstore.SandboxDesktopRunResult{ToolUseID: u.ID, Toolset: u.Toolset, Member: u.Name, Input: u.Input, IsError: true, Text: text}
}

// runDesktopRunTool runs one tool call. park is the help reason when the
// call asked for a person and the run must wait; a zero result with no
// park means the run ended underneath.
func (s *Sandboxes) runDesktopRunTool(ctx context.Context, work *desktopRunWork, i int, u desktoprun.ToolUse) (agentstore.SandboxDesktopRunResult, string) {
	key := "run:" + work.run.ID + ":" + strconv.Itoa(work.run.Steps) + ":" + strconv.Itoa(i)
	switch {
	case work.browser && !work.screens && i > 0 && desktoprun.BrowserRefTool(u.Name):
		// The turn's earlier call numbered the controls again: this ref may
		// now name another one.
		return desktopRunError(u, "not run: the page was read again since this ref; use a ref of the latest page"), ""
	case u.Toolset == desktoprun.ToolsetName && u.Name == "wait":
		return desktopRunWait(ctx, u), ""
	case work.screens && (u.Toolset == desktoprun.ToolsetName || u.Name == desktoprun.ToolClickDialog),
		work.browser && !work.screens && u.Name == desktoprun.ToolDrag:
		return s.runBrowserRunMember(ctx, work, key, u), ""
	case work.browser && u.Name != desktoprun.ToolRequestHelp:
		return s.runBrowserRunTool(ctx, work, key, u), ""
	case u.Toolset == desktoprun.ToolsetName:
		return s.runDesktopRunMember(ctx, work, key, u)
	case u.Name == desktoprun.ToolRequestHelp:
		return s.runDesktopRunHelp(ctx, work, key, u)
	case u.Name == desktoprun.ToolTypeSecret:
		var in struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(u.Input, &in) != nil || in.Name == "" {
			return desktopRunError(u, "type_secret needs the name of one of the session's typed credentials"), ""
		}
		return s.runDesktopRunAction(ctx, work, key, u, api.SandboxDesktopActionTypeSecret, agentstore.SandboxActionArgs{Text: in.Name}, nil)
	}
	return desktopRunError(u, "no tool named "+u.Name), ""
}

// desktopRunWaitFor is how long a wait member pauses, at most
// SandboxDesktopRunWaitMaxSec.
func desktopRunWaitFor(input json.RawMessage) time.Duration {
	var in struct {
		Duration float64 `json:"duration"`
	}
	_ = json.Unmarshal(input, &in)
	return time.Duration(min(max(in.Duration, 0), float64(api.SandboxDesktopRunWaitMaxSec)) * float64(time.Second))
}

// desktopRunWait pauses for a wait member that is no step of a group.
func desktopRunWait(ctx context.Context, u desktoprun.ToolUse) agentstore.SandboxDesktopRunResult {
	select {
	case <-ctx.Done():
	case <-time.After(desktopRunWaitFor(u.Input)):
	}
	return agentstore.SandboxDesktopRunResult{ToolUseID: u.ID, Toolset: u.Toolset, Member: u.Name, Input: u.Input, Text: "OK"}
}

// runDesktopRunMember runs a computer toolset member as its desktop action.
func (s *Sandboxes) runDesktopRunMember(ctx context.Context, work *desktopRunWork, key string, u desktoprun.ToolUse) (agentstore.SandboxDesktopRunResult, string) {
	kind, args, crop, refusal := desktopRunAction(u.Name, u.Input, work.screenW, work.screenH)
	if refusal != "" {
		return desktopRunError(u, refusal), ""
	}
	if refusal := agentstore.ValidateDesktopAction(kind, args); refusal != "" {
		return desktopRunError(u, refusal), ""
	}
	return s.runDesktopRunAction(ctx, work, key, u, kind, args, crop)
}

// runDesktopRunAction records the action, waits for its end and answers
// with its screen when it kept one (cut to crop for a zoom).
func (s *Sandboxes) runDesktopRunAction(ctx context.Context, work *desktopRunWork, key string, u desktoprun.ToolUse, kind string,
	args agentstore.SandboxActionArgs, crop *desktopscale.Region) (agentstore.SandboxDesktopRunResult, string) {
	if kind == "desktop_screenshot" {
		// Screenshots now ask vmmd for the screen; a replica from before
		// recorded them without, so they keep apart from its keys. Taking
		// one again is harmless.
		key += ":shot"
	}
	res, seq, problem := s.desktopRunActionResult(ctx, work, key, kind, args)
	if problem != "" {
		return agentstore.SandboxDesktopRunResult{}, ""
	}
	out := agentstore.SandboxDesktopRunResult{ToolUseID: u.ID, Toolset: u.Toolset, Member: u.Name, Input: u.Input, Seq: seq}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		out.IsError = true
		out.Text = desktopRunActionError(res)
		return out, ""
	}
	if kind == api.SandboxDesktopActionTypeSecret {
		out.Text = "typed the credential"
		return out, ""
	}
	if res.Screenshot.Key == "" || kind != "desktop_screenshot" {
		out.Text = "OK"
		return out, ""
	}
	img, err := s.desktopRunScreenshot(ctx, res.Screenshot, crop)
	if err != nil {
		out.IsError, out.Text = true, "the screenshot could not be read: "+err.Error()
		return out, ""
	}
	out.Image, out.ShotSeq = img, seq
	return out, ""
}

// desktopRunActionResult records an action of the run's session and waits
// for its end. problem is set when the run cannot go on: the session's
// action cap, or the session gone; the run has then been failed.
func (s *Sandboxes) desktopRunActionResult(ctx context.Context, work *desktopRunWork, key, kind string,
	args agentstore.SandboxActionArgs) (agentstore.SandboxActionResult, int, string) {
	claim := work.as.ss.claim
	plan := api.Plan(claim.Plan)
	limit := 0
	if plan.Valid() {
		limit = api.SandboxBrowserActionsMax[plan.PlanIndex()]
	}
	var a agentstore.SandboxAction
	var err error
	for range 5 {
		a, _, err = work.store.CreateSandboxAPIAction(ctx, claim.AccountID, claim.ID, kind, args, key, limit)
		if !errors.Is(err, agentstore.ErrSandboxActionBusy) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		detail := "the run's action could not be recorded"
		if errors.Is(err, agentstore.ErrSandboxActionsFull) {
			detail = fmt.Sprintf("the session reached its %d actions; start a new session for more", limit)
		}
		if errors.Is(err, agentstore.ErrNotFound) {
			detail = "the session ended before the run did"
		}
		s.failDesktopRun(ctx, work.store, work.run.ID, api.CodeSandboxDesktopRunFailed, detail)
		return agentstore.SandboxActionResult{}, 0, detail
	}
	s.actions.touch(s.now())
	return s.awaitDesktopRunAction(ctx, work, a.Seq, time.Duration(api.SandboxDesktopStepsTimeoutSec)*time.Second+2*sandboxActionSlack), a.Seq, ""
}

// awaitDesktopRunAction is the end of the session's action seq, or a failed
// one when it has none within limit.
func (s *Sandboxes) awaitDesktopRunAction(ctx context.Context, work *desktopRunWork, seq int, limit time.Duration) agentstore.SandboxActionResult {
	claim := work.as.ss.claim
	deadline := time.Now().Add(limit)
	for {
		res, err := work.store.SandboxActionResult(ctx, claim.AccountID, claim.ID, seq)
		if err == nil && res.State == agentstore.SandboxActionDone {
			return res
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			code := -1
			return agentstore.SandboxActionResult{ExitCode: &code, Output: []byte("the action did not end in time")}
		}
		time.Sleep(desktopRunPoll)
	}
}

// desktopRunActionError is why an action failed, as the model reads it.
func desktopRunActionError(res agentstore.SandboxActionResult) string {
	text := string(bytes.TrimSpace(res.Output))
	if text == "" {
		text = "the action failed"
		if res.ExitCode != nil {
			text += " (exit code " + strconv.Itoa(*res.ExitCode) + ")"
		}
	}
	return text
}

// desktopRunShotMaxPixels bounds the screenshots agentd decodes: the
// largest desktop screen.
var desktopRunShotMaxPixels = int64(api.SandboxDesktopWidthMax) * int64(api.SandboxDesktopHeightMax)

// desktopRunScreenshot is a kept screenshot as the model gets it: scaled
// to fit api.SandboxDesktopScaleWidth x api.SandboxDesktopScaleHeight, or
// its region crop at the screen's pixels scaled down to fit that box, as a
// base64 JPEG.
func (s *Sandboxes) desktopRunScreenshot(ctx context.Context, shot agentstore.SandboxScreenshot, crop *desktopscale.Region) (string, error) {
	if s.scfg.Workspaces == nil {
		return "", errors.New("this replica has no artifact store")
	}
	body, err := s.scfg.Workspaces.Get(ctx, shot.Key)
	if err != nil {
		return "", fmt.Errorf("open: %w", err)
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(body, int64(api.SandboxScreenshotMaxBytes)+1))
	if err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	return desktopRunImage(raw, crop)
}

// desktopRunImage scales or crops a screenshot JPEG for the model.
func desktopRunImage(raw []byte, crop *desktopscale.Region) (string, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return "", errors.New("not a JPEG")
	}
	if int64(cfg.Width)*int64(cfg.Height) > desktopRunShotMaxPixels {
		return "", errors.New("larger than any desktop screen")
	}
	iw, ih, f := desktopscale.Fit(cfg.Width, cfg.Height)
	if f == 1 && crop == nil {
		return base64.StdEncoding.EncodeToString(raw), nil
	}
	src, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", errors.New("not a JPEG")
	}
	var out image.Image
	if crop != nil {
		var ok bool
		if out, ok = desktopscale.Crop(src, *crop, api.SandboxDesktopScaleWidth, api.SandboxDesktopScaleHeight); !ok {
			return "", errors.New("the zoom's region is not on the screen")
		}
	} else {
		out = desktopscale.Downscale(src, iw, ih)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 85}); err != nil {
		return "", fmt.Errorf("encode: %w", err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// desktopRunMemberInput is a toolset member's input (only the fields a run
// uses).
type desktopRunMemberInput struct {
	Coordinate      []int   `json:"coordinate"`
	StartCoordinate []int   `json:"start_coordinate"`
	Region          []int   `json:"region"`
	Text            string  `json:"text"`
	ScrollDirection string  `json:"scroll_direction"`
	ScrollAmount    int     `json:"scroll_amount"`
	Repeat          int     `json:"repeat"`
	Duration        float64 `json:"duration"`
}

// desktopRunAction maps a toolset member to its desktop action on a w x h
// screen (§4), its points moved from the scaled screenshot to the screen.
// crop is a zoom's region in screen pixels. refusal says why the member
// cannot run.
func desktopRunAction(member string, raw json.RawMessage, w, h int) (kind string, args agentstore.SandboxActionArgs,
	crop *desktopscale.Region, refusal string) {
	var in desktopRunMemberInput
	if len(raw) > 0 && json.Unmarshal(raw, &in) != nil {
		return "", args, nil, member + "'s input is not what the tool takes"
	}
	point := func(c []int, what string) (*int, *int, string) {
		if len(c) != 2 {
			return nil, nil, member + " needs " + what + " as [x, y]"
		}
		x, y, ok := desktopscale.ScreenPoint(c[0], c[1], w, h)
		if !ok {
			return nil, nil, desktopscale.OffScreenshot(what, w, h)
		}
		return &x, &y, ""
	}
	switch member {
	case "screenshot":
		// vmmd keeps a screen only when the action asks for one.
		return "desktop_screenshot", agentstore.SandboxActionArgs{Screenshot: true}, nil, ""
	case "zoom":
		if len(in.Region) != 4 {
			return "", args, nil, "zoom needs region as [x0, y0, x1, y1]"
		}
		_, _, f := desktopscale.Fit(w, h)
		r, ok := desktopscale.ScreenRegion(in.Region[0], in.Region[1], in.Region[2]-in.Region[0], in.Region[3]-in.Region[1], w, h, f != 1)
		if !ok {
			iw, ih, _ := desktopscale.Fit(w, h)
			return "", args, nil, fmt.Sprintf("zoom's region must be a non-empty box on the %dx%d screenshot", iw, ih)
		}
		return "desktop_screenshot", agentstore.SandboxActionArgs{Screenshot: true}, &r, ""
	case "left_click", "right_click", "middle_click", "double_click", "triple_click":
		if in.Text != "" {
			return "", args, nil, "holding modifier keys during a click is not supported on this desktop yet; use a keyboard shortcut instead"
		}
		var p string
		if args.X, args.Y, p = point(in.Coordinate, "coordinate"); p != "" {
			return "", args, nil, p
		}
		switch member {
		case "right_click":
			args.Button = "right"
		case "middle_click":
			args.Button = "middle"
		case "double_click":
			args.Double = true
		case "triple_click":
			args.Triple = true
		}
		return "desktop_click", args, nil, ""
	case "left_click_drag":
		if in.Text != "" {
			return "", args, nil, "holding modifier keys during a drag is not supported on this desktop yet"
		}
		var p string
		if args.X, args.Y, p = point(in.StartCoordinate, "start_coordinate"); p != "" {
			return "", args, nil, p
		}
		if args.ToX, args.ToY, p = point(in.Coordinate, "coordinate"); p != "" {
			return "", args, nil, p
		}
		return "desktop_drag", args, nil, ""
	case "mouse_move":
		var p string
		if args.X, args.Y, p = point(in.Coordinate, "coordinate"); p != "" {
			return "", args, nil, p
		}
		return "desktop_move", args, nil, ""
	case "left_mouse_down":
		return "desktop_mouse_down", args, nil, ""
	case "left_mouse_up":
		return "desktop_mouse_up", args, nil, ""
	case "scroll":
		if in.Text != "" {
			return "", args, nil, "holding modifier keys during a scroll is not supported on this desktop yet"
		}
		if len(in.Coordinate) > 0 {
			var p string
			if args.X, args.Y, p = point(in.Coordinate, "coordinate"); p != "" {
				return "", args, nil, p
			}
		}
		args.Direction = in.ScrollDirection
		args.Amount = min(max(in.ScrollAmount, 1), api.SandboxDesktopScrollMax)
		return "desktop_scroll", args, nil, ""
	case "type":
		args.Text = in.Text
		return "desktop_type", args, nil, ""
	case "key":
		if in.Text == "" {
			return "", args, nil, "key needs text, a key name or a chord such as ctrl+s"
		}
		n := min(max(in.Repeat, 1), api.SandboxDesktopActionKeysMax)
		for range n {
			args.Keys = append(args.Keys, in.Text)
		}
		return "desktop_key", args, nil, ""
	}
	return "", args, nil, member + " is not available on this desktop"
}

// browserHumanControl is gregale-browser act's exit code while a person has
// control in the live view (ACT_HUMAN_CONTROL).
const browserHumanControl = 75

// runDesktopRunHelp sends a request_help call's help request; park is its
// reason once the request went out.
func (s *Sandboxes) runDesktopRunHelp(ctx context.Context, work *desktopRunWork, key string, u desktoprun.ToolUse) (agentstore.SandboxDesktopRunResult, string) {
	var in struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(u.Input, &in)
	kind, reasons := api.SandboxDesktopActionRequestHelp, api.SandboxDesktopHelpReasons
	if work.browser {
		kind, reasons = api.SandboxBrowserActionRequestHelp, api.SandboxBrowserHelpReasons
	}
	if !slices.Contains(reasons, in.Reason) {
		return desktopRunError(u, "request_help needs a reason: "+strings.Join(reasons, ", ")), ""
	}
	if work.browser {
		// The guest notes a hand-back only while a request is open, so it
		// opens before the person is asked (ADR-20261223230500 §4).
		arm, _, problem := s.desktopRunActionResult(ctx, work, key+":arm", api.SandboxBrowserActionHelpStatus,
			agentstore.SandboxActionArgs{Text: api.SandboxBrowserHelpArm})
		if problem != "" {
			return agentstore.SandboxDesktopRunResult{}, ""
		}
		if arm.ExitCode == nil || *arm.ExitCode != 0 {
			return desktopRunError(u, "this browser cannot wait for a person: "+desktopRunActionError(arm)), ""
		}
	}
	res, _, problem := s.desktopRunActionResult(ctx, work, key, kind, agentstore.SandboxActionArgs{Text: in.Reason})
	if problem != "" {
		return agentstore.SandboxDesktopRunResult{}, ""
	}
	if work.browser && res.ExitCode != nil && *res.ExitCode == browserHumanControl {
		// A person already has control: the run waits for their hand-back.
		return agentstore.SandboxDesktopRunResult{}, in.Reason
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		return desktopRunError(u, desktopRunActionError(res)), ""
	}
	return agentstore.SandboxDesktopRunResult{}, in.Reason
}

// checkDesktopHelp reads a waiting run's help request on the guest (§5).
// When the person handed the desktop back it answers the request_help call
// with the screen and resumes the run; when the hold ran out it fails the
// run. resumed is false while the run still waits.
func (s *Sandboxes) checkDesktopHelp(ctx context.Context, work *desktopRunWork, uses []desktoprun.ToolUse) (agentstore.SandboxDesktopRunResult, bool) {
	r := work.run
	help, i := pendingHelpCall(uses, r.Results)
	if help.ID == "" {
		s.failDesktopRun(ctx, work.store, r.ID, api.CodeSandboxDesktopRunFailed, "the run waits for a person but asked for none")
		return agentstore.SandboxDesktopRunResult{}, false
	}
	poll := "0"
	if r.HelpAskedAt != nil {
		poll = strconv.FormatInt(int64(s.now().Sub(*r.HelpAskedAt)/time.Second)/int64(api.SandboxDesktopRunHelpPollSec), 10)
	}
	statusKind, session := api.SandboxDesktopActionHelpStatus, "desktop"
	if work.browser {
		statusKind, session = api.SandboxBrowserActionHelpStatus, "browser"
	}
	base := "run:" + r.ID + ":" + strconv.Itoa(r.Steps) + ":" + strconv.Itoa(i)
	res, _, problem := s.desktopRunActionResult(ctx, work, base+":status:"+poll, statusKind, agentstore.SandboxActionArgs{})
	if problem != "" {
		return agentstore.SandboxDesktopRunResult{}, false
	}
	var status api.SandboxDesktopHelpStatus
	readable := res.ExitCode != nil && *res.ExitCode == 0 && json.Unmarshal(res.Output, &status) == nil
	expired := r.HelpAskedAt != nil && s.now().Sub(*r.HelpAskedAt) > time.Duration(api.SandboxDesktopHelpHoldSec)*time.Second+time.Minute
	switch {
	case readable && status.Ended == api.SandboxDesktopHelpHandedBack:
	case (readable && status.Ended == api.SandboxDesktopHelpExpired) || expired:
		s.failDesktopRun(ctx, work.store, r.ID, api.CodeSandboxDesktopRunHelpExpired,
			fmt.Sprintf("nobody handed the %s back within %d minutes of the run asking for help", session, api.SandboxDesktopHelpHoldSec/60))
		return agentstore.SandboxDesktopRunResult{}, false
	default:
		return agentstore.SandboxDesktopRunResult{}, false
	}
	if ok, err := work.store.ResumeSandboxDesktopRun(ctx, r); err != nil || !ok {
		return agentstore.SandboxDesktopRunResult{}, false
	}
	var shot agentstore.SandboxDesktopRunResult
	if work.browser {
		shot = s.runBrowserRunAction(ctx, work, base+":back", help, "snapshot", agentstore.SandboxActionArgs{Screenshot: true}, nil)
	} else {
		shot, _ = s.runDesktopRunAction(ctx, work, base+":back", help, "desktop_screenshot", agentstore.SandboxActionArgs{Screenshot: true}, nil)
	}
	if shot.ToolUseID == "" {
		return agentstore.SandboxDesktopRunResult{}, false
	}
	shot.Member, shot.IsError = help.Name, false
	back := "The person handed the " + session + " back."
	if work.browser && shot.Text != "" {
		back += "\n\n" + shot.Text
	}
	shot.Text = back
	return shot, true
}

// pendingHelpCall is the step's request_help call that has no result, and
// its index.
func pendingHelpCall(uses []desktoprun.ToolUse, results []agentstore.SandboxDesktopRunResult) (desktoprun.ToolUse, int) {
	answered := map[string]bool{}
	for _, res := range results {
		answered[res.ToolUseID] = true
	}
	for i, u := range uses {
		if u.Name == desktoprun.ToolRequestHelp && !answered[u.ID] {
			return u, i
		}
	}
	return desktoprun.ToolUse{}, 0
}
