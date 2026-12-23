package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Desktop actions (ADR-20261124075005 amendment 4): gregale_desktop drives
// a desktop session with the browser's action rows, one desktop_ kind per
// gregale-desktop command.

var (
	// desktopKeyChord is a key or chord gregale-desktop key takes: names of
	// letters, digits and underscores joined by +.
	desktopKeyChord = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}(\+[A-Za-z0-9_]{1,32}){0,4}$`)
	// desktopApp is a program name gregale-desktop launch takes.
	desktopApp = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
)

// IsDesktopAction reports whether kind is a desktop session's action.
func IsDesktopAction(kind string) bool { return slices.Contains(api.SandboxDesktopActionKinds, kind) }

// ValidateDesktopAction checks a desktop action's fields for kind with the
// rules vmmd applies, and returns why it is refused, or "". Points must be
// on the largest screen; gregale-desktop checks the session's own.
func ValidateDesktopAction(kind string, a SandboxActionArgs) string {
	point := func(x, y *int, what string) string {
		if x == nil || y == nil {
			return kind + " needs " + what
		}
		if *x < 0 || *y < 0 || *x >= api.SandboxDesktopWidthMax || *y >= api.SandboxDesktopHeightMax {
			return what + " must be a pixel on the screen, from 0,0 at its top left"
		}
		return ""
	}
	text := func(v string, max int) bool {
		return v != "" && len(v) <= max && utf8.ValidString(v) && !strings.ContainsRune(v, 0)
	}
	if a.SettleMS != nil && (*a.SettleMS < 0 || *a.SettleMS > api.SandboxDesktopSettleMaxMS) {
		return fmt.Sprintf("settle_ms must be 0-%d", api.SandboxDesktopSettleMaxMS)
	}
	if a.Button != "" && !slices.Contains(api.SandboxDesktopButtons, a.Button) {
		return "button must be left, middle or right"
	}
	switch kind {
	case "desktop_screenshot", "desktop_windows", api.SandboxDesktopActionHelpStatus:
	case "desktop_click":
		if a.Text != "" {
			// A click by text (amendment 25): the one place the text is.
			if a.X != nil || a.Y != nil {
				return "click takes x and y, or text, not both"
			}
			return findText(a.Text)
		}
		return point(a.X, a.Y, "x and y")
	case "desktop_move":
		return point(a.X, a.Y, "x and y")
	case api.SandboxDesktopActionFindText:
		return findText(a.Text)
	case "desktop_drag":
		if p := point(a.X, a.Y, "x and y"); p != "" {
			return p
		}
		return point(a.ToX, a.ToY, "to_x and to_y")
	case "desktop_mouse_down", "desktop_mouse_up":
		if a.X != nil || a.Y != nil {
			return point(a.X, a.Y, "both x and y, or neither")
		}
	case "desktop_scroll":
		if !slices.Contains([]string{"up", "down", "left", "right"}, a.Direction) {
			return "scroll needs direction up, down, left or right"
		}
		if a.Amount < 0 || a.Amount > api.SandboxDesktopScrollMax {
			return fmt.Sprintf("amount must be from 1 to %d, or omitted for 3", api.SandboxDesktopScrollMax)
		}
		if a.X != nil || a.Y != nil {
			return point(a.X, a.Y, "both x and y, or neither")
		}
	case "desktop_type":
		if a.Text == "" || !utf8.ValidString(a.Text) || strings.ContainsRune(a.Text, 0) ||
			utf8.RuneCountInString(a.Text) > api.SandboxDesktopActionTypeMaxChars {
			return fmt.Sprintf("type needs text of 1-%d characters", api.SandboxDesktopActionTypeMaxChars)
		}
	case "desktop_key":
		if len(a.Keys) == 0 || len(a.Keys) > api.SandboxDesktopActionKeysMax {
			return fmt.Sprintf("key needs 1-%d keys or chords", api.SandboxDesktopActionKeysMax)
		}
		for _, k := range a.Keys {
			if !desktopKeyChord.MatchString(k) {
				return "each key must be a key name or a chord like ctrl+shift+t; got " + fmt.Sprintf("%q", k)
			}
		}
	case "desktop_launch":
		if !desktopApp.MatchString(a.App) {
			return "launch needs app, a program name like chromium"
		}
		if len(a.AppArgs) > api.SandboxDesktopAppArgsMax {
			return fmt.Sprintf("launch takes at most %d app_args", api.SandboxDesktopAppArgsMax)
		}
		for _, arg := range a.AppArgs {
			if len(arg) > api.SandboxDesktopArgMaxBytes || !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
				return fmt.Sprintf("each app_arg must be at most %d bytes of text", api.SandboxDesktopArgMaxBytes)
			}
		}
	case "desktop_open":
		if !text(a.Target, api.SandboxDesktopTargetMaxBytes) || strings.HasPrefix(a.Target, "-") {
			return "open needs target, a file path or URL that does not start with -"
		}
	case api.SandboxDesktopActionChooseFile:
		// Amendment 26: a path the guest types into the file dialog.
		if !text(a.Target, api.SandboxDesktopTargetMaxBytes) || strings.ContainsAny(a.Target, "\r\n") {
			return "choose_file needs target, one line: the path of the file to choose"
		}
	case api.SandboxDesktopActionRequestHelp:
		// Amendment 27 §1: a reason word, never the model's text.
		if !slices.Contains(api.SandboxDesktopHelpReasons, a.Text) {
			return "request_help needs reason, one of " + strings.Join(api.SandboxDesktopHelpReasons, ", ")
		}
	case api.SandboxDesktopActionTypeSecret:
		// Amendment 27 §2: the name of one of the session's typed
		// credentials; vmmd opens its value.
		if !api.ValidSandboxTypedCredentialName(a.Text) {
			return "type_secret needs name, the name of one of the session's typed credentials"
		}
	case "desktop_tree":
		if a.Scope != "" && !slices.Contains(api.SandboxDesktopTreeScopes, a.Scope) {
			return "scope must be window (the focused window, the default) or all"
		}
		if a.App != "" && !desktopApp.MatchString(a.App) {
			return "app must be a program name like chromium"
		}
	case "desktop_element":
		return validateDesktopElement(a)
	case api.SandboxDesktopActionSteps:
		return validateDesktopSteps(a)
	default:
		return "kind must be one of " + strings.Join(api.SandboxDesktopActionKinds, ", ")
	}
	return ""
}

// findText checks the text a find_text action or a click by text looks for
// (ADR-20261124075005 amendment 25): one line of at most
// SandboxDesktopFindTextMaxChars characters.
func findText(t string) string {
	if strings.TrimSpace(t) == "" || !utf8.ValidString(t) || utf8.RuneCountInString(t) > api.SandboxDesktopFindTextMaxChars ||
		strings.ContainsFunc(t, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return fmt.Sprintf("text must be one line of 1-%d characters", api.SandboxDesktopFindTextMaxChars)
	}
	return ""
}

// validateDesktopSteps checks a desktop_steps action (ADR-20261124075005
// amendment 23): 1 to SandboxDesktopActionStepsMax steps, each a step kind
// valid as its own action, typing at most SandboxDesktopActionTypeMaxChars
// together; the action's own fields are its steps'.
func validateDesktopSteps(a SandboxActionArgs) string {
	if a.X != nil || a.Y != nil || a.ToX != nil || a.ToY != nil || a.Button != "" || a.Direction != "" || a.Amount != 0 || a.Text != "" ||
		len(a.Keys) > 0 || a.App != "" || len(a.AppArgs) > 0 || a.Target != "" || a.Ref != 0 || a.ElementAction != "" || a.Scope != "" {
		return "steps takes each action's fields in its step, not beside steps"
	}
	if len(a.Steps) == 0 || len(a.Steps) > api.SandboxDesktopActionStepsMax {
		return fmt.Sprintf("steps needs 1 to %d steps; got %d", api.SandboxDesktopActionStepsMax, len(a.Steps))
	}
	typed, textClicks, waits := 0, 0, 0
	for i, st := range a.Steps {
		if st.Kind == api.SandboxDesktopStepWait {
			if st.WaitMS < 0 || st.WaitMS > api.SandboxDesktopStepsWaitMaxMS {
				return fmt.Sprintf("step %d: wait_ms must be 0-%d", i+1, api.SandboxDesktopStepsWaitMaxMS)
			}
			waits += st.WaitMS
			continue
		}
		if !slices.Contains(api.SandboxDesktopStepKinds, st.Kind) {
			return fmt.Sprintf("step %d: kind must be one of %s", i+1, strings.Join(api.SandboxDesktopStepKinds, ", "))
		}
		if refusal := ValidateDesktopAction(st.Kind, st.Args()); refusal != "" {
			return fmt.Sprintf("step %d: %s", i+1, refusal)
		}
		if st.Kind != "desktop_click" {
			// A click's text is what it looks for, not what it types.
			typed += utf8.RuneCountInString(st.Text)
		}
		if api.SandboxDesktopReadsText(st.Kind, st.Text, st.X != nil) {
			if textClicks++; textClicks > api.SandboxDesktopStepsTextClicksMax {
				return fmt.Sprintf("steps click by text at most %d times; click the rest in a later call", api.SandboxDesktopStepsTextClicksMax)
			}
		}
	}
	if waits > api.SandboxDesktopStepsWaitMaxMS {
		return fmt.Sprintf("steps wait at most %d ms together; got %d", api.SandboxDesktopStepsWaitMaxMS, waits)
	}
	if typed > api.SandboxDesktopActionTypeMaxChars {
		return fmt.Sprintf("steps type at most %d characters together; got %d", api.SandboxDesktopActionTypeMaxChars, typed)
	}
	return ""
}

// validateDesktopElement checks an element action (ADR-20261124075005
// amendment 9): a ref from the last tree, an action name, and text only for
// set_text.
func validateDesktopElement(a SandboxActionArgs) string {
	switch {
	case a.Ref < 1 || a.Ref > api.SandboxDesktopTreeMaxElements:
		return fmt.Sprintf("element needs ref, a number from 1 to %d from the last tree", api.SandboxDesktopTreeMaxElements)
	case !api.ValidSandboxDesktopElementAction(a.ElementAction):
		return "element needs element_action: click, mouse_click, focus, set_text or one of the element's actions from the tree"
	case a.ElementAction != "set_text" && a.Text != "":
		return "only set_text takes text"
	case !utf8.ValidString(a.Text) || strings.ContainsRune(a.Text, 0) ||
		utf8.RuneCountInString(a.Text) > api.SandboxDesktopActionTypeMaxChars:
		return fmt.Sprintf("set_text takes text of at most %d characters", api.SandboxDesktopActionTypeMaxChars)
	}
	return ""
}

// CreateDesktopSession admits a gregale_desktop session for a tool call
// with its first action, a screenshot of the desktop once it is ready. A
// retried call finds the session its first try created.
func (s *Store) CreateDesktopSession(ctx context.Context, a SandboxAdmission, args SandboxActionArgs, call SandboxTaskCall) (sb Sandbox,
	existing bool, err error) {
	if a.DesktopResolution == "" || a.Browser || a.Task != nil {
		return Sandbox{}, false, errors.New("create desktop session: not a desktop")
	}
	return s.createActionSession(ctx, a, "desktop_screenshot", args, call)
}

// createActionSession inserts a session and its first action, kind, in one
// transaction, unless the call already did.
func (s *Store) createActionSession(ctx context.Context, a SandboxAdmission, kind string, args SandboxActionArgs, call SandboxTaskCall) (sb Sandbox,
	existing bool, err error) {
	if !isUUID(call.EndpointID) || call.ThreadID == "" || call.ToolCallID == "" {
		return Sandbox{}, false, errors.New("create action session: incomplete call")
	}
	labels, err := json.Marshal(nonNilLabels(a.Labels))
	if err != nil {
		return Sandbox{}, false, fmt.Errorf("encode labels: %w", err)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return Sandbox{}, false, fmt.Errorf("encode sandbox action: %w", err)
	}
	var id string
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		found, err := s.q.SandboxActionByCall(ctx, tx, sqlc.SandboxActionByCallParams{EndpointID: call.EndpointID,
			ThreadID: call.ThreadID, ToolCallID: call.ToolCallID})
		if err == nil {
			id, existing = found.SessionID, true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read sandbox action: %w", err)
		}
		if args.Exec != nil && a.WorkspaceSnapshotID != "" {
			// Account ownership alone cannot authorize an agent restore.
			if _, err := s.workspaceCheckpoints(ctx, tx, a.AccountID, call, a.WorkspaceSnapshotID, ""); err != nil {
				return err
			}
		}
		if id, err = s.insertSandbox(ctx, tx, a, labels); err != nil {
			return err
		}
		if _, err := s.q.InsertSandboxAction(ctx, tx, sqlc.InsertSandboxActionParams{SessionID: id, AccountID: a.AccountID,
			Kind: kind, Args: raw, EndpointID: call.EndpointID, ThreadID: call.ThreadID, ToolCallID: call.ToolCallID,
			IssuedAt: pgtype.Timestamptz{Time: call.IssuedAt, Valid: true}}); err != nil {
			return fmt.Errorf("insert sandbox action: %w", err)
		}
		return nil
	})
	if err != nil {
		return Sandbox{}, false, err
	}
	sb, err = s.Sandbox(ctx, a.AccountID, id)
	return sb, existing, err
}
