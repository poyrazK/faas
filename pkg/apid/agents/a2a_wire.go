package agents

// ADR-20261218143724 slice 5a: the A2A 1.0 wire shapes (proto3 JSON of
// lf.a2a.v1) and how a handoff reads as an A2A task.
import (
	"encoding/json"
	"fmt"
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
func a2aTaskOf(h agentstore.Handoff) a2aTask {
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

// a2aTaskRequest turns a message into the handoff's task and context.
// Text parts are the task; one object data part is the context. Files and
// other data shapes wait for slice 5b.
func a2aTaskRequest(m a2aMessage, skill string) (handoffTask, *a2aError) {
	out := handoffTask{Skill: skill}
	var texts []string
	for _, p := range m.Parts {
		switch {
		case p.Text != nil:
			texts = append(texts, *p.Text)
		case len(p.Data) > 0 && out.Context == nil:
			if json.Unmarshal(p.Data, &out.Context) != nil {
				return out, errA2AContent("a data part must be a JSON object")
			}
		default:
			return out, errA2AContent("send text parts and at most one JSON object data part; files are not accepted yet")
		}
	}
	out.Task = strings.TrimSpace(strings.Join(texts, "\n\n"))
	if out.Task == "" {
		return out, errA2AParams("send a text part that describes the task")
	}
	return out, nil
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
