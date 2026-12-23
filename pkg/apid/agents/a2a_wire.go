package agents

// ADR-20261218143724 slice 5a: the A2A 1.0 wire shapes (proto3 JSON of
// lf.a2a.v1) and how a handoff reads as an A2A task.
import (
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const a2aVersion = "1.0"

type a2aPart struct {
	Text      *string         `json:"text,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	URL       string          `json:"url,omitempty"`
	Raw       []byte          `json:"raw,omitempty"`
	Filename  string          `json:"filename,omitempty"`
	MediaType string          `json:"mediaType,omitempty"`
}

type a2aMessage struct {
	MessageID string                     `json:"messageId"`
	ContextID string                     `json:"contextId,omitempty"`
	TaskID    string                     `json:"taskId,omitempty"`
	Role      string                     `json:"role"`
	Parts     []a2aPart                  `json:"parts"`
	Metadata  map[string]json.RawMessage `json:"metadata,omitempty"`
}

type a2aStatus struct {
	State     string      `json:"state"`
	Message   *a2aMessage `json:"message,omitempty"`
	Timestamp time.Time   `json:"timestamp"`
}

type a2aArtifact struct {
	ArtifactID string    `json:"artifactId"`
	Name       string    `json:"name,omitempty"`
	Parts      []a2aPart `json:"parts"`
}

type a2aTask struct {
	ID        string         `json:"id"`
	ContextID string         `json:"contextId"`
	Status    a2aStatus      `json:"status"`
	Artifacts []a2aArtifact  `json:"artifacts,omitempty"`
	History   []a2aMessage   `json:"history,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

type a2aSendParams struct {
	Message       a2aMessage `json:"message"`
	Configuration *struct {
		HistoryLength              *int32          `json:"historyLength"`
		ReturnImmediately          bool            `json:"returnImmediately"`
		TaskPushNotificationConfig json.RawMessage `json:"taskPushNotificationConfig"`
	} `json:"configuration"`
	Metadata map[string]json.RawMessage `json:"metadata"`
}

type a2aStatusUpdate struct {
	TaskID    string    `json:"taskId"`
	ContextID string    `json:"contextId"`
	Status    a2aStatus `json:"status"`
}

type a2aArtifactUpdate struct {
	TaskID    string      `json:"taskId"`
	ContextID string      `json:"contextId"`
	Artifact  a2aArtifact `json:"artifact"`
	LastChunk bool        `json:"lastChunk"`
}

// a2aState maps handoff states to A2A task states. An offer that expires
// before anyone accepts it is canceled; accepted work that misses its
// deadline failed.
func a2aState(h agentstore.Handoff) string {
	switch h.State {
	case agentstore.HandoffPending:
		return "TASK_STATE_SUBMITTED"
	case agentstore.HandoffAccepted:
		if h.InputTurns > h.Answered {
			return "TASK_STATE_INPUT_REQUIRED"
		}
		return "TASK_STATE_WORKING"
	case agentstore.HandoffCompleted:
		return "TASK_STATE_COMPLETED"
	case agentstore.HandoffDeclined:
		return "TASK_STATE_REJECTED"
	case agentstore.HandoffExpired:
		if !h.AcceptedAt.IsZero() && h.AcceptedAt.Year() > 1 {
			return "TASK_STATE_FAILED"
		}
	}
	return "TASK_STATE_CANCELED"
}

func a2aTerminal(h agentstore.Handoff) bool {
	return h.State != agentstore.HandoffPending && h.State != agentstore.HandoffAccepted
}

// a2aSettled is where a blocking send or a stream stops: the task ended
// or waits for the caller's input.
func a2aSettled(h agentstore.Handoff) bool {
	return a2aTerminal(h) || a2aState(h) == "TASK_STATE_INPUT_REQUIRED"
}

func textPart(s string) a2aPart { return a2aPart{Text: &s} }

// a2aTaskOf renders a handoff as an A2A task: the result as one artifact,
// a decline reason as the status message.
func a2aTaskOf(h agentstore.Handoff, base string) a2aTask {
	at := h.CreatedAt
	switch {
	case !h.FinishedAt.IsZero() && h.FinishedAt.Year() > 1:
		at = h.FinishedAt
	case !h.AcceptedAt.IsZero() && h.AcceptedAt.Year() > 1:
		at = h.AcceptedAt
	}
	t := a2aTask{ID: h.ID, ContextID: h.ContextID, Status: a2aStatus{State: a2aState(h), Timestamp: at.UTC()},
		Metadata: map[string]any{"gregale": a2aMeta(h)}}
	if user, ok := a2aRequestMessage(h); ok {
		t.History = []a2aMessage{user}
	}
	if answer, ok := a2aAnswerMessage(h); ok {
		t.History = append(t.History, answer)
	}
	if t.Status.State == "TASK_STATE_INPUT_REQUIRED" {
		t.Status.Message = &a2aMessage{MessageID: fmt.Sprintf("%s-input-%d", h.ID, h.InputTurns), ContextID: h.ContextID, TaskID: h.ID,
			Role: "ROLE_AGENT", Parts: []a2aPart{textPart(string(h.Question))}}
	}
	var out handoffOutcome
	if len(h.Result) == 0 || json.Unmarshal(h.Result, &out) != nil {
		return t
	}
	if out.Reason != "" {
		t.Status.Message = &a2aMessage{MessageID: h.ID + "-status", ContextID: h.ContextID, TaskID: h.ID, Role: "ROLE_AGENT",
			Parts: []a2aPart{textPart(out.Reason)}}
	}
	if len(out.Result) > 0 {
		var text string
		part := a2aPart{Data: out.Result}
		if json.Unmarshal(out.Result, &text) == nil {
			part = textPart(text)
		}
		t.Artifacts = append(t.Artifacts, a2aArtifact{ArtifactID: "result", Name: "result", Parts: []a2aPart{part}})
	}
	if h.State == agentstore.HandoffCompleted && len(out.Files) > 0 {
		// Files are links to the caller's authenticated download route,
		// open while the task record is kept.
		parts := make([]a2aPart, 0, len(out.Files))
		for _, name := range slices.Sorted(maps.Keys(out.Files)) {
			kind := mime.TypeByExtension(path.Ext(name))
			if kind == "" {
				kind = "application/octet-stream"
			}
			parts = append(parts, a2aPart{URL: base + "/tasks/" + h.ID + "/files/" + url.PathEscape(name), Filename: name, MediaType: kind})
		}
		t.Artifacts = append(t.Artifacts, a2aArtifact{ArtifactID: "files", Name: "files", Parts: parts})
	}
	if len(out.Artifacts) > 0 {
		parts := make([]a2aPart, 0, len(out.Artifacts))
		for _, ref := range out.Artifacts {
			parts = append(parts, textPart(ref))
		}
		t.Artifacts = append(t.Artifacts, a2aArtifact{ArtifactID: "references", Name: "references", Parts: parts})
	}
	return t
}

func a2aMeta(h agentstore.Handoff) map[string]any {
	m := map[string]any{"agent": h.Recipient.App, "expiresAt": h.ExpiresAt.UTC()}
	if h.Skill != "" {
		m["skill"] = h.Skill
	}
	if h.PriceCents > 0 {
		m["priceCents"] = h.PriceCents
	}
	return m
}

// a2aRequestMessage rebuilds the caller's message from the stored task.
func a2aRequestMessage(h agentstore.Handoff) (a2aMessage, bool) {
	var task handoffTask
	if json.Unmarshal(h.Request, &task) != nil {
		return a2aMessage{}, false
	}
	m := a2aMessage{MessageID: strings.TrimPrefix(h.Sender.CallID, h.A2AConsumer+":"), ContextID: h.ContextID, TaskID: h.ID, Role: "ROLE_USER", Parts: []a2aPart{textPart(task.Task)}}
	if len(task.Context) > 0 {
		if data, err := json.Marshal(task.Context); err == nil {
			m.Parts = append(m.Parts, a2aPart{Data: data})
		}
	}
	return m, true
}

// a2aAnswerMessage rebuilds the caller's latest answer (input-required).
func a2aAnswerMessage(h agentstore.Handoff) (a2aMessage, bool) {
	var task handoffTask
	if h.Answered == 0 || json.Unmarshal(h.Answer, &task) != nil {
		return a2aMessage{}, false
	}
	m := a2aMessage{MessageID: h.AnswerMessage, ContextID: h.ContextID, TaskID: h.ID, Role: "ROLE_USER", Parts: []a2aPart{textPart(task.Task)}}
	if len(task.Context) > 0 {
		if data, err := json.Marshal(task.Context); err == nil {
			m.Parts = append(m.Parts, a2aPart{Data: data})
		}
	}
	return m, true
}

// a2aInFile is a file part sent inline (raw). URL parts are refused:
// fetching them would be outbound traffic (slice 5c).
type a2aInFile struct {
	Name string
	Data []byte
}

func a2aFileNames(files []a2aInFile) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Name
	}
	return out
}

// a2aTaskRequest turns a message into the handoff's task and context.
// Text parts are the task; one object data part is the context; raw file
// parts become the task's input files (slice 5b-2).
func a2aTaskRequest(m a2aMessage, skill string) (handoffTask, []a2aInFile, *a2aError) {
	out := handoffTask{Skill: skill}
	var texts []string
	var files []a2aInFile
	for _, p := range m.Parts {
		switch {
		case p.Text != nil:
			texts = append(texts, *p.Text)
		case len(p.Data) > 0 && out.Context == nil:
			if json.Unmarshal(p.Data, &out.Context) != nil {
				return out, nil, errA2AContent("a data part must be a JSON object")
			}
		case p.Raw != nil:
			name, e := a2aFileName(p.Filename, len(files), files)
			if e != nil {
				return out, nil, e
			}
			if len(p.Raw) == 0 || len(p.Raw) > api.AgentArtifactMaxBytes {
				return out, nil, errA2AContent(fmt.Sprintf("a file part must hold 1 to %d bytes", api.AgentArtifactMaxBytes))
			}
			files = append(files, a2aInFile{Name: name, Data: p.Raw})
		case p.URL != "":
			return out, nil, errA2AContent("send files inline as raw parts; URL parts are not fetched")
		default:
			return out, nil, errA2AContent("send text parts, raw file parts and at most one JSON object data part")
		}
	}
	if len(files) > api.AgentA2AFilesPerTask {
		return out, nil, errA2AContent(fmt.Sprintf("a task takes at most %d files", api.AgentA2AFilesPerTask))
	}
	out.Task = strings.TrimSpace(strings.Join(texts, "\n\n"))
	if out.Task == "" {
		return out, nil, errA2AParams("send a text part that describes the task")
	}
	return out, files, nil
}

// a2aFileName is a part's filename as an artifact name: its base name, or
// file-N when it has none. Names are distinct within a task.
func a2aFileName(name string, i int, prior []a2aInFile) (string, *a2aError) {
	name = path.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	if name == "." || name == "/" || name == "" {
		name = fmt.Sprintf("file-%d", i+1)
	}
	if len(name) > api.AgentArtifactMaxNameBytes || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", errA2AContent(fmt.Sprintf("a filename is at most %d bytes of printable text", api.AgentArtifactMaxNameBytes))
	}
	if slices.ContainsFunc(prior, func(f a2aInFile) bool { return f.Name == name }) {
		return "", errA2AContent("each file part needs a distinct filename")
	}
	return name, nil
}

// a2aSkill is the card skill a message is for: metadata "skill", or the
// card's only skill.
func a2aSkill(p a2aSendParams, card api.AgentCard) (*api.AgentCardSkill, *a2aError) {
	var id string
	for _, md := range []map[string]json.RawMessage{p.Message.Metadata, p.Metadata} {
		if raw, ok := md["skill"]; ok && id == "" {
			if json.Unmarshal(raw, &id) != nil {
				return nil, errA2AParams("metadata.skill must be a string")
			}
		}
	}
	if id == "" && len(card.Skills) == 1 {
		id = card.Skills[0].ID
	}
	if id == "" {
		return nil, nil
	}
	for i := range card.Skills {
		if card.Skills[i].ID == id {
			return &card.Skills[i], nil
		}
	}
	return nil, errA2AParams("metadata.skill names no skill on this agent's card")
}
