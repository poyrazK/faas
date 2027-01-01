package vmmdgrpc

// Desktop actions (ADR-20261124075005 amendment 4). A desktop session takes
// the desktop_ kinds gregale_desktop records: vmmd builds one
// gregale-desktop act command from the action's validated fields, which
// runs the command, waits the settle time and writes the screen as a JPEG
// where vmmd keeps an action's screenshot. Values travel as single argv
// entries after their flags or --, never as shell text.

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

const sandboxDesktopCmd = "gregale-desktop"

var (
	sandboxDesktopKeyChord = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}(\+[A-Za-z0-9_]{1,32}){0,4}$`)
	sandboxDesktopApp      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
)

// sessionActionCommand builds an action's command for the session it runs
// in: desktop kinds on a desktop, browser kinds on a browser, and on a
// browser too the desktop kinds that act at a point or on the focus.
func sessionActionCommand(a *vmmdpb.RunSandboxAction, wake fcvm.SandboxWakeRequest) ([]string, time.Duration, int64, string) {
	desktop := storagekey.IsSandboxDesktopBase(wake.BaseKey)
	switch {
	case slices.Contains(api.SandboxDesktopActionKinds, a.GetKind()):
		if wake.Browser && !desktop {
			return browserPointCommand(a, wake.Plan)
		}
		if !desktop {
			return nil, 0, 0, "this session takes no desktop actions"
		}
		return sandboxDesktopActionCommand(a, wake.Plan)
	case !wake.Browser:
		return nil, 0, 0, "this session takes no browser actions"
	}
	return sandboxActionCommand(a, wake.Plan, wake.Network)
}

// browserPointKinds are the desktop kinds a hosted run's screenshots view
// acts with in a browser (ADR-20261223230500 §2), as gregale-browser act's
// kinds. The run takes its screenshots with snapshot.
var browserPointKinds = map[string]string{"desktop_click": "click_at", "desktop_move": "move_to", "desktop_drag": "drag_to",
	"desktop_mouse_down": "mouse_down", "desktop_mouse_up": "mouse_up", "desktop_scroll": "scroll_at", "desktop_type": "type_text",
	"desktop_key": "keys"}

// browserPointCommand is gregale-browser act for a desktop kind on a
// browser session, checked as a desktop's is.
func browserPointCommand(a *vmmdpb.RunSandboxAction, plan api.Plan) (argv []string, timeout time.Duration, maxOutput int64, problem string) {
	kind, d := browserPointKinds[a.GetKind()], a.GetDesktop()
	if kind == "" || a.GetScreenshot() {
		return nil, 0, 0, "a browser session takes no " + a.GetKind()
	}
	if _, timeout, maxOutput, problem = sandboxDesktopActionCommand(a, plan); problem != "" {
		return nil, 0, 0, problem
	}
	point := func(x, y int32) string { return strconv.Itoa(int(x)) + "," + strconv.Itoa(int(y)) }
	argv = []string{sandboxBrowserCmd, "act", kind, "--max-chars", "1", "--timeout", strconv.Itoa(int(timeout.Seconds()))}
	var values []string
	switch kind {
	case "click_at":
		if !d.GetHasPoint() {
			return nil, 0, 0, "a click in a browser needs x and y"
		}
		argv = append(argv, "--at", point(d.GetX(), d.GetY()))
		if b := d.GetButton(); b != "" {
			argv = append(argv, "--button", b)
		}
		switch {
		case d.GetTriple():
			argv = append(argv, "--clicks", "3")
		case d.GetDouble():
			argv = append(argv, "--clicks", "2")
		}
		if answer := a.GetDialog(); answer != nil {
			dialog := api.SandboxBrowserDialogAnswer{Accept: answer.GetAccept(), Text: answer.GetText()}
			if problem := api.ValidateSandboxBrowserDialogAnswer("click", &dialog); problem != "" {
				return nil, 0, 0, problem
			}
			argv = append(argv, sandboxDialogFlags(dialog)...)
		}
	case "move_to":
		argv = append(argv, "--at", point(d.GetX(), d.GetY()))
	case "drag_to":
		argv = append(argv, "--at", point(d.GetX(), d.GetY()), "--to-at", point(d.GetToX(), d.GetToY()))
	case "mouse_down", "mouse_up":
		if d.GetHasPoint() || (d.GetButton() != "" && d.GetButton() != "left") {
			return nil, 0, 0, "a browser presses its left button where the pointer is"
		}
	case "scroll_at":
		argv = append(argv, "--direction", a.GetDirection())
		if n := d.GetAmount(); n > 0 {
			argv = append(argv, "--amount", strconv.Itoa(int(n)))
		}
		if d.GetHasPoint() {
			argv = append(argv, "--at", point(d.GetX(), d.GetY()))
		}
	case "type_text":
		values = []string{a.GetText()}
	case "keys":
		values = d.GetKeys()
	}
	if len(values) > 0 {
		argv = append(append(argv, "--"), values...)
	}
	return argv, timeout, maxOutput, ""
}

// sandboxDesktopActionCommand is gregale-desktop act for a desktop action,
// its timeout and output bound, or why it is refused.
func sandboxDesktopActionCommand(a *vmmdpb.RunSandboxAction, plan api.Plan) (argv []string, timeout time.Duration, maxOutput int64, problem string) {
	timeout = time.Duration(a.GetTimeoutMs()) * time.Millisecond
	d := a.GetDesktop()
	limit := time.Duration(api.SandboxBrowserActionTimeoutSec[plan.PlanIndex()]) * time.Second
	if a.GetKind() == api.SandboxDesktopActionSteps {
		limit = time.Duration(api.SandboxDesktopStepsTimeoutSec) * time.Second
	}
	if api.SandboxDesktopReadsText(a.GetKind(), a.GetText(), d.GetHasPoint()) {
		limit = max(limit, time.Duration(api.SandboxDesktopTextTimeoutSec)*time.Second)
	}
	switch {
	case timeout <= 0 || timeout > limit:
		return nil, 0, 0, "timeout_ms is outside the plan"
	case a.GetMaxOutputBytes() < 1 || a.GetMaxOutputBytes() > int64(api.SandboxTaskOutputMaxBytes):
		return nil, 0, 0, "max_output_bytes is out of range"
	case d == nil:
		return nil, 0, 0, "a desktop action needs its desktop fields"
	case d.GetSettleMs() < 0 || int(d.GetSettleMs()) > api.SandboxDesktopSettleMaxMS:
		return nil, 0, 0, "settle_ms is out of range"
	}
	argv = []string{sandboxDesktopCmd, "act", "--settle-ms", strconv.Itoa(int(d.GetSettleMs()))}
	if a.GetScreenshot() {
		path, ok := sandboxScreenshotPath(a.GetActionId())
		if !ok {
			return nil, 0, 0, "a screenshot needs an action_id that is a UUID"
		}
		argv = append(argv, "--screenshot", path)
	}
	inner, problem := desktopInnerCommand(a.GetKind(), a.GetText(), a.GetDirection(), d)
	if a.GetKind() == api.SandboxDesktopActionSteps {
		// The last step is the action's own command, answered with the
		// screen; runDesktopSteps runs the others before it (amendment 23).
		var steps []desktopStep
		if steps, problem = desktopSteps(d); problem == "" {
			inner = steps[len(steps)-1].inner
		}
	}
	if problem != "" {
		return nil, 0, 0, problem
	}
	if len(inner) > 0 {
		argv = append(append(argv, "--"), inner...)
	}
	return argv, timeout, a.GetMaxOutputBytes(), ""
}

// desktopFindTextOK is whether t is text a find_text or a click by text
// looks for: one line of at most SandboxDesktopFindTextMaxChars characters.
func desktopFindTextOK(t string) bool {
	return strings.TrimSpace(t) != "" && utf8.ValidString(t) && utf8.RuneCountInString(t) <= api.SandboxDesktopFindTextMaxChars &&
		!strings.ContainsFunc(t, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// desktopPointerMove is the command vmmd runs before a mouse_down or
// mouse_up with a point: gregale-desktop move to it (ADR-20261124075005
// amendment 22). A separate command rather than down/up --at, which a
// desktop on an older image, or restored from an older snapshot or
// template, refuses. nil for any other action.
func desktopPointerMove(a *vmmdpb.RunSandboxAction) []string {
	d := a.GetDesktop()
	if (a.GetKind() != "desktop_mouse_down" && a.GetKind() != "desktop_mouse_up") || !d.GetHasPoint() {
		return nil
	}
	return []string{sandboxDesktopCmd, "move", strconv.Itoa(int(d.GetX())), strconv.Itoa(int(d.GetY()))}
}

// desktopTreeCommand is gregale-desktop tree or element for an
// accessibility action (ADR-20261124075005 amendment 9).
func desktopTreeCommand(kind, text string, d *vmmdpb.RunSandboxDesktopAction) ([]string, string) {
	if kind == "desktop_tree" {
		scope := d.GetScope()
		if scope == "" {
			scope = "window"
		}
		if !slices.Contains(api.SandboxDesktopTreeScopes, scope) {
			return nil, "scope must be window or all"
		}
		argv := []string{"tree", "--scope", scope}
		if app := d.GetApp(); app != "" {
			if !sandboxDesktopApp.MatchString(app) {
				return nil, "app is not a program name"
			}
			argv = append(argv, "--app", app)
		}
		return argv, ""
	}
	action := d.GetElementAction()
	switch {
	case d.GetRef() < 1 || int(d.GetRef()) > api.SandboxDesktopTreeMaxElements:
		return nil, "ref is not an element of a tree"
	case !api.ValidSandboxDesktopElementAction(action):
		return nil, "element_action is not an element action"
	case action != "set_text" && text != "":
		return nil, "only set_text takes text"
	case !utf8.ValidString(text) || strings.ContainsRune(text, 0) || utf8.RuneCountInString(text) > api.SandboxDesktopActionTypeMaxChars:
		return nil, "text is too long or not text"
	}
	argv := []string{"element", strconv.Itoa(int(d.GetRef())), action}
	if action == "set_text" {
		argv = append(argv, "--", text)
	}
	return argv, ""
}

// desktopInnerCommand is the gregale-desktop command a desktop kind runs
// under act; desktop_screenshot runs none.
func desktopInnerCommand(kind, text, direction string, d *vmmdpb.RunSandboxDesktopAction) ([]string, string) {
	onScreen := func(x, y int32) bool {
		return x >= 0 && y >= 0 && int(x) < api.SandboxDesktopWidthMax && int(y) < api.SandboxDesktopHeightMax
	}
	itoa := func(v int32) string { return strconv.Itoa(int(v)) }
	point := func() ([]string, string) {
		if !d.GetHasPoint() || !onScreen(d.GetX(), d.GetY()) {
			return nil, kind + " needs x and y on the screen"
		}
		return []string{itoa(d.GetX()), itoa(d.GetY())}, ""
	}
	button := d.GetButton()
	if button == "" {
		button = "left"
	}
	if !slices.Contains(api.SandboxDesktopButtons, button) {
		return nil, "button must be left, middle or right"
	}
	switch kind {
	case "desktop_screenshot":
		return nil, ""
	case "desktop_windows":
		return []string{"windows"}, ""
	case "desktop_tree", "desktop_element":
		return desktopTreeCommand(kind, text, d)
	case "desktop_click":
		var argv []string
		if text != "" && !d.GetHasPoint() {
			// A click by text (amendment 25): click-text finds the one
			// place it is and clicks its middle.
			if !desktopFindTextOK(text) {
				return nil, "text is not one line of text to find"
			}
			argv = []string{"click-text", "--button", button}
		} else {
			xy, p := point()
			if p != "" {
				return nil, p
			}
			argv = append(append([]string{"click"}, xy...), "--button", button)
		}
		switch {
		case d.GetTriple():
			argv = append(argv, "--triple")
		case d.GetDouble():
			argv = append(argv, "--double")
		}
		if argv[0] == "click-text" {
			argv = append(argv, "--", text)
		}
		return argv, ""
	case api.SandboxDesktopActionFindText:
		if !desktopFindTextOK(text) {
			return nil, "text is not one line of text to find"
		}
		return []string{"find-text", "--", text}, ""
	case "desktop_move":
		xy, p := point()
		if p != "" {
			return nil, p
		}
		return append([]string{"move"}, xy...), ""
	case "desktop_drag":
		xy, p := point()
		if p != "" {
			return nil, p
		}
		if !onScreen(d.GetToX(), d.GetToY()) {
			return nil, "drag needs to_x and to_y on the screen"
		}
		return append(append([]string{"drag"}, xy...), itoa(d.GetToX()), itoa(d.GetToY())), ""
	case "desktop_mouse_down", "desktop_mouse_up":
		// A point is checked here and moved to by desktopPointerMove, before
		// this command; without one the button acts wherever the pointer is.
		if d.GetHasPoint() {
			if _, p := point(); p != "" {
				return nil, p
			}
		}
		return []string{strings.TrimPrefix(kind, "desktop_mouse_"), "--button", button}, ""
	case "desktop_scroll":
		if !slices.Contains([]string{"up", "down", "left", "right"}, direction) {
			return nil, "direction must be up, down, left or right"
		}
		amount := d.GetAmount()
		if amount == 0 {
			amount = 3
		}
		if amount < 1 || int(amount) > api.SandboxDesktopScrollMax {
			return nil, "amount is out of range"
		}
		argv := []string{"scroll", direction, itoa(amount)}
		if d.GetHasPoint() {
			xy, p := point()
			if p != "" {
				return nil, p
			}
			argv = append(append(argv, "--at"), xy...)
		}
		return argv, ""
	case "desktop_type":
		if text == "" || !utf8.ValidString(text) || strings.ContainsRune(text, 0) ||
			utf8.RuneCountInString(text) > api.SandboxDesktopActionTypeMaxChars {
			return nil, "text is empty, too long or not text"
		}
		return []string{"type", "--", text}, ""
	case "desktop_key":
		keys := d.GetKeys()
		if len(keys) == 0 || len(keys) > api.SandboxDesktopActionKeysMax {
			return nil, "keys is empty or too long"
		}
		for _, k := range keys {
			if !sandboxDesktopKeyChord.MatchString(k) {
				return nil, "a key is not a key name or chord"
			}
		}
		return append([]string{"key", "--"}, keys...), ""
	case "desktop_launch":
		if !sandboxDesktopApp.MatchString(d.GetApp()) || len(d.GetAppArgs()) > api.SandboxDesktopAppArgsMax {
			return nil, "app is not a program name, or app_args is too long"
		}
		for _, arg := range d.GetAppArgs() {
			if len(arg) > api.SandboxDesktopArgMaxBytes || !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
				return nil, "an app_arg is too long or not text"
			}
		}
		argv := []string{"launch", d.GetApp()}
		if len(d.GetAppArgs()) > 0 {
			argv = append(append(argv, "--"), d.GetAppArgs()...)
		}
		return argv, ""
	case "desktop_open":
		t := d.GetTarget()
		if t == "" || strings.HasPrefix(t, "-") || len(t) > api.SandboxDesktopTargetMaxBytes || !utf8.ValidString(t) || strings.ContainsRune(t, 0) {
			return nil, "target is not a file path or URL"
		}
		return []string{"open", t}, ""
	case api.SandboxDesktopActionChooseFile:
		// Amendment 26: choose-file types the path into the file dialog.
		t := d.GetTarget()
		if t == "" || len(t) > api.SandboxDesktopTargetMaxBytes || !utf8.ValidString(t) || strings.ContainsAny(t, "\x00\r\n") {
			return nil, "target is not one line of a file path"
		}
		return []string{"choose-file", "--", t}, ""
	case api.SandboxDesktopActionRequestHelp:
		// Amendment 27 §1: the reason stays with the action row; the
		// guest marks the request and names the page.
		if !slices.Contains(api.SandboxDesktopHelpReasons, text) {
			return nil, "reason must be one of " + strings.Join(api.SandboxDesktopHelpReasons, ", ")
		}
		return []string{"request-help"}, ""
	case api.SandboxDesktopActionHelpStatus:
		// ADR-20261215080439 §5: how the last help request ended.
		return []string{"help-status"}, ""
	case api.SandboxDesktopActionTypeSecret:
		// Amendment 27 §2: runTypeSecret adds the credential's sites and
		// hands the guest its value on standard input.
		if !api.ValidSandboxTypedCredentialName(text) {
			return nil, "name is not a typed credential's name"
		}
		return []string{"type-secret", "--name", text}, ""
	}
	return nil, "kind must be one of " + strings.Join(api.SandboxDesktopActionKinds, ", ")
}
