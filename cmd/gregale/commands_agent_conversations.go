package main

// `gregale agent conversation` (dispatched as `agents conversations`;
// ADR-20261224213000): talk with a hosted agent, one turn per message.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

const agentConversationsUsage = "usage: gregale agent conversation start <agent> [MESSAGE|-] | list | get <id> | message list <id> | send <id> <MESSAGE|-> | retry <id> [MESSAGE|-] | version <id> <N|latest> | file get <id> <SEQ> <NAME> | budget <id> <USD|none> | watch <id> | stop <id> | delete <id> | token create <id> --origin ORIGIN | token revoke <id> [--json]"

// agentConversationFlags is every flag of the group; each command takes its own.
type agentConversationFlags struct {
	fs                              *flag.FlagSet
	version, maxMessages            int
	after                           int64
	tenant, inputs, agent, before   string
	budget, output                  string
	files                           repeatedFlag
	pageFiles                       bool
	noWait, untrusted, history, yes bool
	ttl                             time.Duration
	origins                         repeatedFlag
}

type agentConversationCommand struct {
	flags    func(*agentConversationFlags)
	min, max int // positional arguments
	run      func(context.Context, *Client, *agentConversationFlags) int
}

var agentConversationCommands = map[string]agentConversationCommand{
	"start": {min: 1, max: 2, run: startAgentConversation, flags: func(f *agentConversationFlags) {
		f.fs.IntVar(&f.version, "agent-version", 0, "agent version every turn runs")
		f.fs.StringVar(&f.tenant, "tenant", "", "platform tenant the conversation belongs to")
		f.fs.StringVar(&f.inputs, "inputs", "", "JSON file the agent reads on every turn")
		f.fs.StringVar(&f.budget, "budget", "", "model spend cap in US dollars for the whole conversation")
		f.fs.BoolVar(&f.untrusted, "untrusted", false, "an outsider may have written the messages")
		f.fs.Var(&f.files, "file", "file to send with the message")
		f.fs.BoolVar(&f.noWait, "no-wait", false, "do not wait for the reply")
	}},
	"send": {min: 2, max: 2, run: sendAgentConversation, flags: func(f *agentConversationFlags) {
		f.fs.Var(&f.files, "file", "file to send with the message")
		f.fs.BoolVar(&f.noWait, "no-wait", false, "do not wait for the reply")
	}},
	"list": {run: listAgentConversations, flags: func(f *agentConversationFlags) {
		f.fs.StringVar(&f.agent, "agent", "", "only this agent's conversations")
		f.fs.StringVar(&f.tenant, "tenant", "", "only this platform tenant's conversations")
		f.fs.StringVar(&f.before, "before", "", "continue after this conversation ID")
	}},
	"get": {min: 1, max: 1, run: func(ctx context.Context, c *Client, f *agentConversationFlags) int {
		got, err := c.GetAgentConversation(ctx, f.fs.Arg(0))
		return showAgentConversation(got, err, "Could not read the conversation")
	}},
	"messages": {min: 1, max: 1, run: listAgentConversationMessages, flags: func(f *agentConversationFlags) {
		f.fs.Int64Var(&f.after, "after", 0, "continue after this message's seq")
	}},
	"watch": {min: 1, max: 1, run: watchAgentConversation, flags: func(f *agentConversationFlags) {
		f.fs.BoolVar(&f.history, "history", false, "show the earlier messages first")
	}},
	"stop": {min: 1, max: 1, run: func(ctx context.Context, c *Client, f *agentConversationFlags) int {
		got, err := c.StopAgentConversation(ctx, f.fs.Arg(0))
		return showAgentConversation(got, err, "Could not stop the conversation")
	}},
	"delete": {min: 1, max: 1, run: deleteAgentConversation, flags: func(f *agentConversationFlags) {
		f.fs.BoolVar(&f.yes, "yes", false, "delete without asking")
	}},
	"file-get": {min: 3, max: 3, run: getAgentConversationFile, flags: func(f *agentConversationFlags) {
		f.fs.StringVar(&f.output, "output", "", "where to save it; - prints it")
	}},
	"budget": {min: 2, max: 2, run: setAgentConversationBudget},
	"retry": {min: 1, max: 2, run: retryAgentConversation, flags: func(f *agentConversationFlags) {
		f.fs.Var(&f.files, "file", "file to send instead of the message's files")
		f.fs.BoolVar(&f.noWait, "no-wait", false, "do not wait for the reply")
	}},
	"move": {min: 2, max: 2, run: moveAgentConversation},
	"token-create": {min: 1, max: 1, run: createAgentConversationToken, flags: func(f *agentConversationFlags) {
		f.fs.Var(&f.origins, "origin", "web origin that may use the token")
		f.fs.DurationVar(&f.ttl, "ttl", 0, "how long the token lasts")
		f.fs.IntVar(&f.maxMessages, "max-messages", 0, "messages the token may send")
		f.fs.BoolVar(&f.pageFiles, "files", false, "let the page send files and read those of the conversation")
	}},
	"token-revoke": {min: 1, max: 1, run: revokeAgentConversationTokens},
}

func cmdAgentConversations(args []string) int {
	usage := func() int {
		PrintUsage(os.Stderr, agentConversationsUsage, "agents")
		return 1
	}
	if len(args) == 0 {
		return usage()
	}
	command, ok := agentConversationCommands[args[0]]
	if !ok {
		return usage()
	}
	f := &agentConversationFlags{fs: newFlagSet("agent conversation "+args[0], flag.ContinueOnError)}
	if command.flags != nil {
		command.flags(f)
	}
	if err := parseInterspersed(f.fs, args[1:]); err != nil {
		return 1
	}
	if n := f.fs.NArg(); n < command.min || n > command.max || n > 0 && f.fs.Arg(0) == "" {
		return usage()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return command.run(ctx, client, f)
}

// agentMessageArgument is a message from the command line, or from standard
// input when it is "-".
func agentMessageArgument(arg string) (string, error) {
	if arg == "-" {
		raw, err := io.ReadAll(io.LimitReader(osStdin, api.AgentConversationMessageMaxBytes+1))
		if err != nil {
			return "", fmt.Errorf("read standard input: %w", err)
		}
		arg = string(raw)
	}
	if strings.TrimSpace(arg) == "" {
		return "", errors.New("the message is empty")
	}
	if len(arg) > api.AgentConversationMessageMaxBytes {
		return "", fmt.Errorf("a message has at most %d bytes", api.AgentConversationMessageMaxBytes)
	}
	return arg, nil
}

type agentConversationStarted struct {
	Conversation api.AgentConversation         `json:"conversation"`
	Reply        *api.AgentConversationMessage `json:"reply,omitempty"`
}

func startAgentConversation(ctx context.Context, client *Client, f *agentConversationFlags) int {
	req := api.CreateAgentConversationRequest{Version: f.version, Tenant: f.tenant, InputUntrusted: f.untrusted}
	if f.inputs != "" {
		raw, err := os.ReadFile(f.inputs)
		if err == nil && !json.Valid(raw) {
			err = fmt.Errorf("%s is not JSON", f.inputs)
		}
		if err != nil {
			return printErr("Could not read the inputs", err)
		}
		req.Inputs = raw
	}
	var err error
	if req.AIBudgetMillicents, err = gregalemanifest.AgentUSDMillicents("--budget", f.budget); err != nil {
		return printErr("Could not start the conversation", err)
	}
	if err := checkConversationFiles(f.files); err != nil {
		return printErr("Could not start the conversation", err)
	}
	var message *api.SendAgentMessageRequest
	if f.fs.NArg() == 2 {
		content, err := agentMessageArgument(f.fs.Arg(1))
		if err != nil {
			return printErr("Could not start the conversation", err)
		}
		message = &api.SendAgentMessageRequest{Content: content}
	} else if len(f.files) > 0 {
		return printErr("Could not start the conversation", errors.New("--file needs a message to go with"))
	}
	if len(f.files) == 0 {
		req.Message = message // else it follows its files, which need a conversation
	}
	conv, err := client.CreateAgentConversation(ctx, f.fs.Arg(0), req)
	if err != nil {
		return printErr("Could not start the conversation", err)
	}
	if !jsonOutput {
		// On stderr: standard output holds only the reply.
		_, _ = fmt.Fprintf(osStderr, "Conversation %s\n", terminalSafe(conv.ID))
	}
	if len(f.files) > 0 {
		message.Files, err = uploadConversationFiles(ctx, client, conv.ID, f.files)
		if err == nil {
			_, err = client.SendAgentConversationMessage(ctx, conv.ID, *message)
		}
		if err != nil {
			return printErr("The conversation started, but the message was not sent", err)
		}
	}
	if message == nil || f.noWait {
		if jsonOutput {
			return jsonOut(writeJSON(agentConversationStarted{Conversation: conv}))
		}
		_, _ = fmt.Fprintf(osStderr, "Next: gregale agent conversation send %s \"...\"\n", terminalSafe(conv.ID))
		return 0
	}
	reply, code := awaitAgentReply(ctx, client, conv.ID, 1, f.fs.Arg(1) != "-")
	if reply != nil && jsonOutput {
		if err := writeJSON(agentConversationStarted{Conversation: conv, Reply: reply}); err != nil {
			return jsonOut(err)
		}
	}
	return code
}

func sendAgentConversation(ctx context.Context, client *Client, f *agentConversationFlags) int {
	content, err := agentMessageArgument(f.fs.Arg(1))
	if err != nil {
		return printErr("Could not send the message", err)
	}
	if err := checkConversationFiles(f.files); err != nil {
		return printErr("Could not send the message", err)
	}
	id := f.fs.Arg(0)
	files, err := uploadConversationFiles(ctx, client, id, f.files)
	if err != nil {
		return printErr("Could not send the message", err)
	}
	return sendAgentMessage(ctx, client, f, id, api.SendAgentMessageRequest{Content: content, Files: files})
}

// sendAgentMessage sends the message and, unless --no-wait is set, waits for
// its reply.
func sendAgentMessage(ctx context.Context, client *Client, f *agentConversationFlags, id string, req api.SendAgentMessageRequest) int {
	sent, err := client.SendAgentConversationMessage(ctx, id, req)
	if err != nil {
		return printErr("Could not send the message", err)
	}
	if f.noWait {
		if jsonOutput {
			return jsonOut(writeJSON(sent))
		}
		PrintOK(osStdout, "Message %d is %s", sent.Seq, terminalSafe(sent.State))
		return 0
	}
	if sent.State == api.AgentMessageQueued && !jsonOutput {
		_, _ = fmt.Fprintln(osStderr, "The agent is still working on an earlier message; this one waits.")
	}
	reply, code := awaitAgentReply(ctx, client, id, sent.Seq, f.fs.Arg(1) != "-")
	if reply != nil && jsonOutput {
		if err := writeJSON(reply); err != nil {
			return jsonOut(err)
		}
	}
	return code
}

// awaitAgentReply follows the conversation until message seq is answered or
// will not be. The reply is printed, live on a terminal, unless the output is
// JSON. The message itself is returned when it ended without a reply. A call
// that waits for approval is asked about when a person can answer on standard
// input.
func awaitAgentReply(ctx context.Context, client *Client, id string, seq int64, canAsk bool) (*api.AgentConversationMessage, int) {
	w := &agentReplyWaiter{seq: seq, print: agentReplyPrinter{w: osStdout, live: !jsonOutput && stdoutIsTTY()},
		approvals: agentTurnApprovals{client: client, ask: canAsk && !jsonOutput && stdinIsTTY(), answers: make(chan agentApprovalAnswer, 1)},
		lookup: func(ctx context.Context) (api.AgentConversationMessage, error) {
			page, err := client.ListAgentConversationMessages(ctx, id, seq-1, 1)
			if err == nil && len(page.Items) == 0 {
				err = fmt.Errorf("message %d is gone", seq)
			}
			if err != nil {
				return api.AgentConversationMessage{}, err
			}
			return page.Items[0], nil
		}}
	err := followAgentConversation(ctx, client, id, seq-1, w.approvals.answers, w.event)
	w.approvals.close()
	if err != nil {
		w.print.endLine()
	}
	if ctx.Err() != nil {
		PrintWarn(osStderr, "The agent goes on. See its reply with `gregale agent conversation message list %s`, or stop it with `gregale agent conversation stop %s`.",
			terminalSafe(id), terminalSafe(id))
		return nil, 130
	}
	if err != nil {
		return nil, printErr("Could not follow the conversation", err)
	}
	if w.replaced {
		w.print.endLine()
		return nil, printErr("No reply", fmt.Errorf("another message took the place of message %d; see them with `gregale agent conversation message list %s`", seq, id))
	}
	m := w.end
	if !jsonOutput && m.Role == agentConversationAssistant {
		w.print.reply(*m)
		if m.Question != nil && w.print.live {
			_, _ = fmt.Fprintf(osStderr, "Answer: gregale agent conversation send %s \"...\"\n", terminalSafe(id))
		}
	}
	if m.State == api.AgentMessageDone {
		return m, 0
	}
	if !jsonOutput {
		_, _ = fmt.Fprintln(osStderr, agentMessageEnd(*m))
	}
	return m, 1
}

const agentConversationAssistant = "assistant"

// agentMessageEnd says how a message that did not succeed ended.
func agentMessageEnd(m api.AgentConversationMessage) string {
	line := "The turn " + m.State
	if m.State == api.AgentMessageCancelled {
		line = "The turn was cancelled"
	}
	if m.Error != nil {
		line = strings.TrimSpace(line + ": " + m.Error.Code + " " + m.Error.Message)
	}
	return terminalSafe(terminalSafeLine(line, 500))
}

// agentReplyWaiter reads a conversation's events until message seq has ended.
type agentReplyWaiter struct {
	seq       int64
	runID     string // the message's turn, once it has started
	lookup    func(context.Context) (api.AgentConversationMessage, error)
	print     agentReplyPrinter
	approvals agentTurnApprovals
	held      []agentConversationEvent // what came while a question about a call is open
	end       *api.AgentConversationMessage
	replaced  bool // another message took its place, so nothing answers it
}

func (w *agentReplyWaiter) event(ctx context.Context, e agentConversationEvent) (bool, error) {
	if w.approvals.asked != nil && (e.Draft != nil || e.Activity != nil) {
		w.held = append(w.held, e)
		return false, nil
	}
	if err := w.take(ctx, e); err != nil || w.end != nil || w.replaced {
		return w.end != nil || w.replaced, err
	}
	if w.approvals.asked == nil {
		held := w.held
		w.held = nil
		for _, e := range held {
			if err := w.take(ctx, e); err != nil {
				return false, err
			}
		}
	}
	return false, nil
}

func (w *agentReplyWaiter) take(ctx context.Context, e agentConversationEvent) error {
	switch {
	case e.Answer != nil:
		w.approvals.answer(ctx, *e.Answer)
	case e.Message != nil && e.Message.Role == agentConversationAssistant && e.Message.ReplyTo == w.seq:
		w.end = e.Message
	case e.Message != nil && e.Message.Seq > w.seq && e.Message.Replaces != 0 && e.Message.Replaces <= w.seq:
		w.replaced = true
	case e.Message != nil && e.Message.Seq == w.seq:
		w.own(*e.Message)
	case e.State != nil && w.runID == "":
		// It started, or was refused or cancelled while it waited: neither
		// is an event of its own.
		m, err := w.lookup(ctx)
		if err != nil {
			return err
		}
		w.own(m)
	case e.Draft != nil && w.runID != "" && e.Draft.RunID == w.runID:
		w.print.draft(*e.Draft)
	case e.Activity != nil && (e.Activity.RunID == "" || e.Activity.RunID == w.runID):
		w.print.activity(*e.Activity)
	case e.Approvals != nil && w.runID != "":
		if len(e.Approvals.Items) > 0 {
			w.print.endLine()
		}
		w.approvals.show(w.runID, e.Approvals.Items)
	}
	return nil
}

func (w *agentReplyWaiter) own(m api.AgentConversationMessage) {
	if m.Seq != w.seq { // the list leaves replaced messages out
		w.replaced = true
		return
	}
	w.runID = m.RunID
	// One that never got a run gets no reply either.
	if m.RunID == "" && (m.State == api.AgentMessageFailed || m.State == api.AgentMessageCancelled) {
		w.end = &m
	}
}

// agentReplyPrinter writes a reply as it grows, and then only what the draft
// did not show yet.
type agentReplyPrinter struct {
	w     io.Writer
	live  bool
	shown string
	broke bool   // a line end that is not in shown follows it
	doing string // the line below the text: what the agent does
}

var agentActivityLabels = map[string]string{
	api.AgentActivityReadingFiles: "Reading files", api.AgentActivityEditingFiles: "Editing files",
	api.AgentActivityRunningCommands: "Running commands", api.AgentActivityBrowsing: "Browsing", api.AgentActivityPlanning: "Planning",
}

// activity shows what the agent does until something else is printed.
func (p *agentReplyPrinter) activity(a api.AgentConversationActivity) {
	if !p.live {
		return
	}
	if a.Kind == "" {
		p.clearActivity()
		return
	}
	p.endLine()
	label := agentActivityLabels[a.Kind]
	if label == "" {
		label = "Using a tool"
	}
	p.doing = terminalSafe(terminalSafeLine(fmt.Sprintf("%s (%s)…", label, strings.TrimPrefix(a.Tool, "mcp__gregale__")), 70))
	_, _ = io.WriteString(p.w, p.doing)
}

func (p *agentReplyPrinter) clearActivity() {
	if p.doing != "" {
		_, _ = io.WriteString(p.w, "\r\x1b[K")
		p.doing = ""
	}
}

func (p *agentReplyPrinter) draft(d api.AgentConversationDraft) {
	if !p.live {
		return
	}
	next := p.shown + d.Text
	if d.Reset {
		next = strings.TrimLeft(d.Text, "\r\n")
	}
	p.show(next)
}

func (p *agentReplyPrinter) reply(m api.AgentConversationMessage) {
	content := strings.TrimSpace(m.Content)
	if m.Truncated {
		_, _ = fmt.Fprintln(osStderr, "The start of this long reply is missing.")
	}
	if content != "" && strings.TrimSpace(p.shown) != content {
		p.show(content)
	}
	p.endLine()
	printConversationFiles(osStderr, "", m.Files)
	if q := m.Question; q != nil {
		if content != "" {
			_, _ = fmt.Fprintln(p.w)
		}
		printConversationQuestion(p.w, "", *q)
	}
}

func printConversationQuestion(w io.Writer, prefix string, q api.AgentConversationQuestion) {
	_ = printTerminalSafeLines(w, prefix, q.Text)
	for i, choice := range q.Choices {
		_, _ = fmt.Fprintf(w, "%s  %d. %s\n", prefix, i+1, terminalSafe(choice))
	}
}

// show writes text: what it adds when it goes on from what is shown, else all
// of it on a new line.
func (p *agentReplyPrinter) show(text string) {
	p.clearActivity()
	more, ok := strings.CutPrefix(text, p.shown)
	if !ok {
		p.endLine()
		more = text
	} else if p.broke {
		more = strings.TrimPrefix(more, "\n")
	}
	p.shown = text
	if more == "" {
		return
	}
	p.broke = false
	parts := strings.Split(more, "\n")
	for i, part := range parts {
		parts[i] = terminalSafe(strings.TrimSuffix(part, "\r"))
	}
	_, _ = io.WriteString(p.w, strings.Join(parts, "\n"))
}

func (p *agentReplyPrinter) endLine() {
	p.clearActivity()
	if p.shown != "" && !p.broke && !strings.HasSuffix(p.shown, "\n") {
		_, _ = fmt.Fprintln(p.w)
		p.broke = true
	}
}

// next starts another reply on a new line.
func (p *agentReplyPrinter) next() {
	p.endLine()
	p.shown, p.broke = "", false
}

// agentTurnApprovals shows each call of a turn that waits for approval once,
// and asks for the decision when ask is set. The answer arrives on answers, so
// that the stream is read while the question is open.
type agentTurnApprovals struct {
	client  *Client
	ask     bool
	seen    map[string]bool
	queue   []api.AgentRunApproval // not shown yet
	asked   *api.AgentRunApproval  // the open question
	answers chan agentApprovalAnswer
	reading bool // a line is being read; a read of a terminal cannot be stopped
}

// agentApprovalAnswer is a typed line, and the call that was asked about when
// its read began.
type agentApprovalAnswer struct{ id, line string }

// show takes the calls that wait now. Those of another run are not shown when
// runID is set.
func (t *agentTurnApprovals) show(runID string, waiting []api.AgentRunApproval) {
	t.queue = nil
	open := false
	for _, a := range waiting {
		if t.asked != nil && a.ID == t.asked.ID {
			open = true
		}
		if !t.seen[a.ID] && (runID == "" || a.RunID == runID) {
			t.queue = append(t.queue, a)
		}
	}
	if t.asked != nil && !open {
		_, _ = fmt.Fprintln(osStderr, "\nIt was decided elsewhere, or it expired.")
		t.asked = nil
	}
	t.next()
}

// next shows the calls in the queue, up to the first it asks about.
func (t *agentTurnApprovals) next() {
	for t.asked == nil && len(t.queue) > 0 {
		a := t.queue[0]
		t.queue = t.queue[1:]
		if t.seen == nil {
			t.seen = map[string]bool{}
		}
		t.seen[a.ID] = true
		_, _ = fmt.Fprintf(osStderr, "The agent waits for your approval, until %s, to call %s with:\n", a.ExpiresAt.Local().Format(time.TimeOnly),
			terminalSafe(terminalSafeLine(a.Tool, 200)))
		_ = printTerminalSafeLines(osStderr, "  ", a.ArgumentsSummary)
		if a.ArgumentsIncomplete {
			PrintWarn(osStderr, "The call sends more than this shows. Deny it unless you know what the rest is.")
		}
		if !t.ask {
			printApprovalCommands(a)
			continue
		}
		t.asked = &a
		t.prompt()
	}
}

func printApprovalCommands(a api.AgentRunApproval) {
	ids := terminalSafe(a.RunID) + " " + terminalSafe(a.ID)
	_, _ = fmt.Fprintf(osStderr, "  Approve: gregale agent run approve %s\n  Deny:    gregale agent run deny %s\n", ids, ids)
}

func (t *agentTurnApprovals) prompt() {
	_, _ = fmt.Fprint(osStderr, "Approve it? [y]es, [n]o, or Enter to decide later: ")
	if t.reading {
		return
	}
	t.reading = true
	id, in, answers := t.asked.ID, osStdin, t.answers
	go func() {
		line, _ := readConfirmationLine(in)
		answers <- agentApprovalAnswer{id: id, line: strings.ToLower(strings.TrimSpace(line))}
	}()
}

// answer takes a typed line. One whose read began for an earlier call may
// have been meant for that call, so it decides nothing.
func (t *agentTurnApprovals) answer(ctx context.Context, got agentApprovalAnswer) {
	t.reading = false
	if t.asked == nil {
		return
	}
	if got.id != t.asked.ID {
		_, _ = fmt.Fprintln(osStderr, "This is another call than the one before, so please answer again.")
		t.prompt()
		return
	}
	a := *t.asked
	t.asked = nil
	if !t.decide(ctx, a, got.line) {
		printApprovalCommands(a)
	}
	t.next()
}

// close leaves the line of a question that is still open.
func (t *agentTurnApprovals) close() {
	if t.asked != nil {
		_, _ = fmt.Fprintln(osStderr)
		t.asked = nil
	}
}

// decide sends the decision a line gives. It returns false when the call
// still waits.
func (t *agentTurnApprovals) decide(ctx context.Context, a api.AgentRunApproval, line string) bool {
	decision := ""
	switch line {
	case "y", "yes":
		decision = api.AgentRunApprovalDecisionApprove
	case "n", "no":
		decision = api.AgentRunApprovalDecisionDeny
	default:
		return false
	}
	got, err := t.client.DecideAgentRunApproval(ctx, a.RunID, a.ID, api.DecideAgentRunApprovalRequest{Decision: decision})
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeAgentRunApprovalClosed {
		_, _ = fmt.Fprintln(osStderr, "It was decided elsewhere, or it expired.")
		return true
	}
	if err != nil {
		_ = printErr("Could not "+decision+" the call", err)
		return false
	}
	_, _ = fmt.Fprintf(osStderr, "The call is %s.\n", terminalSafe(got.State))
	return true
}

// agentConversationEvent is one event of a conversation's stream; one field is
// set.
type agentConversationEvent struct {
	Message   *api.AgentConversationMessage   `json:"message,omitempty"`
	State     *api.AgentConversationStatus    `json:"state,omitempty"`
	Draft     *api.AgentConversationDraft     `json:"draft,omitempty"`
	Activity  *api.AgentConversationActivity  `json:"activity,omitempty"`
	Approvals *api.AgentConversationApprovals `json:"approvals,omitempty"`
	Answer    *agentApprovalAnswer            `json:"-"` // typed here, not from the stream
}

func parseAgentConversationEvent(e api.Event) (agentConversationEvent, error) {
	var out agentConversationEvent
	var err error
	switch e.Event {
	case "message":
		err = json.Unmarshal([]byte(e.Data), &out.Message)
	case "state":
		err = json.Unmarshal([]byte(e.Data), &out.State)
	case "draft":
		err = json.Unmarshal([]byte(e.Data), &out.Draft)
	case "activity":
		err = json.Unmarshal([]byte(e.Data), &out.Activity)
	case "approvals":
		err = json.Unmarshal([]byte(e.Data), &out.Approvals)
	}
	if err != nil {
		return out, fmt.Errorf("read a %s event: %w", e.Event, err)
	}
	return out, nil
}

// agentConversationRetries is how many streams in a row may bring nothing.
const agentConversationRetries = 5

// followAgentConversation gives on every event after a seq until it reports
// done. A stream that closes continues after its last message. Lines that a
// person types come between the events; answers may be nil.
func followAgentConversation(ctx context.Context, client *Client, id string, after int64, answers <-chan agentApprovalAnswer,
	on func(context.Context, agentConversationEvent) (bool, error)) error {
	failures := 0
	for {
		got, done, err := readAgentConversation(ctx, client, id, &after, answers, on)
		if done || ctx.Err() != nil {
			return ctx.Err()
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Status < 500 && apiErr.Problem.Status != 429 {
			return err
		}
		if got {
			failures = 0
		}
		if failures++; failures > agentConversationRetries {
			if err == nil {
				err = errors.New("the event stream keeps closing")
			}
			return err
		}
		for retry := time.After(time.Duration(failures) * time.Second); retry != nil; {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case a := <-answers:
				if done, err := on(ctx, agentConversationEvent{Answer: &a}); done || err != nil {
					return err
				}
			case <-retry:
				retry = nil
			}
		}
	}
}

// readAgentConversation reads one stream. got reports that it sent something.
func readAgentConversation(ctx context.Context, client *Client, id string, after *int64, answers <-chan agentApprovalAnswer,
	on func(context.Context, agentConversationEvent) (bool, error)) (got, done bool, err error) {
	stream, err := client.StreamAgentConversation(ctx, id, *after)
	if err != nil {
		return false, false, err
	}
	dec := api.NewDecoder(stream)
	dec.SetCloseFn(stream.Close)
	defer func() { _ = dec.Close() }()
	for {
		select {
		case <-ctx.Done():
			return got, false, ctx.Err()
		case a := <-answers:
			if done, err = on(ctx, agentConversationEvent{Answer: &a}); done || err != nil {
				return got, done, err
			}
		case raw, ok := <-dec.Events():
			if !ok {
				if err := <-dec.Errors(); !errors.Is(err, io.EOF) {
					return got, false, err
				}
				return got, false, nil
			}
			e, err := parseAgentConversationEvent(raw)
			if err != nil {
				return got, false, err
			}
			got = true
			if done, err = on(ctx, e); done || err != nil {
				return got, done, err
			}
			if e.Message != nil {
				*after = max(*after, e.Message.Seq)
			}
		}
	}
}

func watchAgentConversation(ctx context.Context, client *Client, f *agentConversationFlags) int {
	id, after := f.fs.Arg(0), int64(0)
	if !f.history {
		conv, err := client.GetAgentConversation(ctx, id)
		if err != nil {
			return printErr("Could not read the conversation", err)
		}
		after = int64(conv.MessageCount)
	}
	watcher := agentConversationWatcher{print: agentReplyPrinter{w: osStdout, live: stdoutIsTTY()}}
	err := followAgentConversation(ctx, client, id, after, nil, watcher.event)
	if !jsonOutput {
		watcher.print.endLine()
	}
	if ctx.Err() != nil {
		return 0 // Ctrl-C is how a watch ends
	}
	return printErr("Could not follow the conversation", err)
}

// agentConversationWatcher prints a conversation as it goes on.
type agentConversationWatcher struct {
	print     agentReplyPrinter
	approvals agentTurnApprovals
	working   bool
}

func (w *agentConversationWatcher) event(ctx context.Context, e agentConversationEvent) (bool, error) {
	if jsonOutput {
		if e == (agentConversationEvent{}) {
			return false, nil
		}
		return false, json.NewEncoder(osStdout).Encode(e)
	}
	switch {
	case e.Message != nil && e.Message.Role == agentConversationAssistant:
		w.print.reply(*e.Message)
		if e.Message.State != api.AgentMessageDone {
			_, _ = fmt.Fprintln(w.print.w, agentMessageEnd(*e.Message))
		}
		w.print.next()
	case e.Message != nil:
		w.print.next()
		if e.Message.Replaces != 0 {
			_, _ = fmt.Fprintf(w.print.w, "In place of message %d and its reply:\n", e.Message.Replaces)
		}
		_ = printTerminalSafeLines(w.print.w, "> ", e.Message.Content)
		printConversationFiles(w.print.w, "> ", e.Message.Files)
	case e.State != nil:
		w.working = e.State.State == api.AgentConversationWorking
	case e.Draft != nil && w.working:
		w.print.draft(*e.Draft)
	case e.Activity != nil:
		w.print.activity(*e.Activity)
	case e.Approvals != nil:
		if len(e.Approvals.Items) > 0 {
			w.print.endLine()
		}
		w.approvals.show("", e.Approvals.Items)
	}
	return false, nil
}

func listAgentConversations(ctx context.Context, client *Client, f *agentConversationFlags) int {
	out, err := client.ListAgentConversations(ctx, f.agent, f.tenant, f.before)
	if err != nil {
		return printErr("Could not list conversations", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No conversations.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tAGENT\tVERSION\tSTATE\tMESSAGES\tCREATED\tEXPIRES")
	for _, c := range out.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%d\t%s\t%s\n", c.ID, terminalSafe(c.Agent), c.AgentVersion, c.State, c.MessageCount,
			c.CreatedAt.UTC().Format(time.RFC3339), c.ExpiresAt.UTC().Format(time.RFC3339))
	}
	_ = tw.Flush()
	if out.NextBefore != "" {
		_, _ = fmt.Fprintf(osStdout, "More: add --before %s\n", out.NextBefore)
	}
	return 0
}

func showAgentConversation(c api.AgentConversation, err error, failed string) int {
	if err != nil {
		return printErr(failed, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(c))
	}
	_, _ = fmt.Fprintf(osStdout, "Conversation %s  %s\n  Agent %s, version %d\n  Messages %d, waiting %d\n", c.ID, c.State,
		terminalSafe(c.Agent), c.AgentVersion, c.MessageCount, c.QueuedMessages)
	if c.Tenant != "" {
		_, _ = fmt.Fprintf(osStdout, "  Tenant %s\n", terminalSafe(c.Tenant))
	}
	if c.RunID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Running turn %s\n", c.RunID)
		if c.WaitingFor == api.AgentConversationWaitsApproval {
			_, _ = fmt.Fprintf(osStdout, "  Waits for approval: gregale agent run approval list %s\n", c.RunID)
		}
	}
	_, _ = fmt.Fprintf(osStdout, "  Model calls %s\n", conversationSpend(c))
	_, _ = fmt.Fprintf(osStdout, "  Created %s  expires %s\n", c.CreatedAt.UTC().Format(time.RFC3339), c.ExpiresAt.UTC().Format(time.RFC3339))
	return 0
}

func listAgentConversationMessages(ctx context.Context, client *Client, f *agentConversationFlags) int {
	id := f.fs.Arg(0)
	out, err := client.ListAgentConversationMessages(ctx, id, f.after, 0)
	if err != nil {
		return printErr("Could not read the messages", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No messages.")
	}
	for _, m := range out.Items {
		_, _ = fmt.Fprintf(osStdout, "%d  %s  %s  %s\n", m.Seq, m.Role, m.State, m.CreatedAt.UTC().Format(time.RFC3339))
		_ = printTerminalSafeLines(osStdout, "    ", m.Content)
		printConversationFiles(osStdout, "    ", m.Files)
		if m.Question != nil {
			printConversationQuestion(osStdout, "    ", *m.Question)
		}
		if m.Error != nil {
			_, _ = fmt.Fprintf(osStdout, "    %s\n", agentMessageEnd(m))
		}
	}
	if out.NextAfter != 0 {
		_, _ = fmt.Fprintf(osStdout, "More: gregale agent conversation message list %s --after %d\n", terminalSafe(id), out.NextAfter)
	}
	return 0
}

func deleteAgentConversation(ctx context.Context, client *Client, f *agentConversationFlags) int {
	id := f.fs.Arg(0)
	if !f.yes {
		if code := confirmYesNo("Delete conversation "+terminalSafe(id)+" with its messages, files and logs?", "--yes", "agent conversation delete"); code != 0 {
			return code
		}
	}
	if err := client.DeleteAgentConversation(ctx, id); err != nil {
		return printErr("Could not delete the conversation", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"id": id, "deleted": true}))
	}
	PrintOK(osStdout, "Conversation %s deleted", terminalSafe(id))
	return 0
}

func createAgentConversationToken(ctx context.Context, client *Client, f *agentConversationFlags) int {
	if len(f.origins) == 0 {
		return printErr("Could not create a token", errors.New("--origin is required: the web origin of the page, like https://app.example.com"))
	}
	token, err := client.CreateAgentConversationToken(ctx, f.fs.Arg(0), api.CreateAgentConversationTokenRequest{
		AllowedOrigins: f.origins, TTLSeconds: int(math.Ceil(f.ttl.Seconds())), MaxMessages: f.maxMessages, Files: f.pageFiles})
	if err != nil {
		return printErr("Could not create a token", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(token))
	}
	_, _ = fmt.Fprintln(osStdout, token.Token)
	_, _ = fmt.Fprintf(osStderr, "Shown once. It sends up to %d messages from %s until %s.\n", token.MaxMessages,
		terminalSafe(strings.Join(token.AllowedOrigins, ", ")), token.ExpiresAt.UTC().Format(time.RFC3339))
	return 0
}

func revokeAgentConversationTokens(ctx context.Context, client *Client, f *agentConversationFlags) int {
	id := f.fs.Arg(0)
	if err := client.RevokeAgentConversationTokens(ctx, id); err != nil {
		return printErr("Could not revoke the tokens", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"id": id, "tokens_revoked": true}))
	}
	PrintOK(osStdout, "Every browser token of conversation %s is revoked", terminalSafe(id))
	return 0
}
