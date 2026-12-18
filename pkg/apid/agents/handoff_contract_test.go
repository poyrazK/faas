package agents_test

// ADR-20261218143724 slice 2b: output contracts on handoffs and
// gregale_decline_handoff, against migrated Postgres.
import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestHandoffContractAndDecline(t *testing.T) {
	f, _ := newArtifactFixture(t)
	schema := map[string]any{"type": "object", "required": []string{"findings"}, "properties": map[string]any{"findings": map[string]any{"type": "integer"}}}
	if text := f.call(t, "worker", "handoff", "bad-contract", map[string]any{"agent": "other-app", "task": "x", "required_artifacts": []string{"../x"}}); !strings.HasPrefix(text, "invalid handoff arguments") {
		t.Fatal(text)
	}
	hid := handoffID(t, f.call(t, "worker", "handoff", "send", map[string]any{"agent": "other-app", "task": "Review",
		"result_schema": schema, "required_artifacts": []string{"report"}}), "pending")
	thread := "handoff-" + hid
	f.deliverHandoff(t, 1)
	link := map[string]string{"handoff_id": hid}
	accepted := f.receiveHandoff(t, thread, "accept_handoff", "accept", link)
	handoffID(t, accepted, "accepted")
	if !strings.Contains(accepted, `"required_artifacts":["report"]`) || !strings.Contains(accepted, `"result_schema":{`) {
		t.Fatalf("contract not shown to the receiver: %s", accepted)
	}
	f.deliverHandoff(t, 1)

	queueFileCall(t, f, thread, "sandbox", "open", map[string]string{"action": "open"})
	sb := claimExec(t, f, "contract")
	finishExec(t, f, sb, nextExec(t, f, sb, api.SandboxExecActionFileList), map[string]any{})
	queueFileCall(t, f, thread, "save_artifact", "save", map[string]string{"session_id": sb.ID, "path": "report"})
	a := nextExec(t, f, sb, api.SandboxExecActionArtifactSave)
	finishExec(t, f, sb, a, api.AgentArtifactReceipt{SHA256: agentartifacts.Digest(nil)})

	for call, args := range map[string]map[string]any{
		"text":     {"handoff_id": hid, "result": "done", "files": map[string]string{"report": a.ID}},
		"no-file":  {"handoff_id": hid, "result": map[string]any{"findings": 2}},
		"extra":    {"handoff_id": hid, "result": map[string]any{"findings": 2}, "files": map[string]string{"report": a.ID, "other": a.ID}},
		"not-mine": {"handoff_id": hid, "result": map[string]any{"findings": 2}, "files": map[string]string{"report": "aaaaaaaa-0000-4000-8000-0000000000ff"}},
	} {
		text := f.receiveHandoff(t, thread, "complete_handoff", call, args)
		if !strings.Contains(text, `"completed":false`) || !strings.Contains(text, `"errors":[`) || !strings.Contains(text, `"expires_at"`) {
			t.Fatalf("%s: %s", call, text)
		}
	}
	if text := f.call(t, "worker", "get_handoff", "still", link); !strings.Contains(text, `"state":"accepted"`) {
		t.Fatalf("a failed check finished the handoff: %s", text)
	}
	done := map[string]any{"handoff_id": hid, "result": map[string]any{"findings": 2}, "files": map[string]string{"report": a.ID}}
	completed := f.receiveHandoff(t, thread, "complete_handoff", "done", done)
	handoffID(t, completed, "completed")
	if !strings.Contains(completed, `"result":{"findings":2}`) || !strings.Contains(completed, `"files":{"report":"`+a.ID+`"}`) {
		t.Fatalf("completion: %s", completed)
	}
	if got := f.call(t, "worker", "get_artifact", "shared", map[string]string{"artifact_id": a.ID}); !strings.Contains(got, a.ID) || !strings.Contains(got, `"owned":false`) {
		t.Fatalf("required file not shared with the sender: %s", got)
	}
	f.deliverHandoff(t, 1)

	// The receiver declines pending work without accepting it.
	hid = handoffID(t, f.call(t, "worker", "handoff", "send-2", map[string]any{"agent": "other-app", "task": "Deploy prod"}), "pending")
	thread = "handoff-" + hid
	f.deliverHandoff(t, 1)
	link = map[string]string{"handoff_id": hid}
	if text := f.call(t, "worker", "decline_handoff", "sender-decline", map[string]any{"handoff_id": hid, "reason": "no"}); !strings.Contains(text, "No such handoff") {
		t.Fatalf("the sender declined: %s", text)
	}
	decline := map[string]any{"handoff_id": hid, "reason": "I do not deploy to production."}
	declined := f.receiveHandoff(t, thread, "decline_handoff", "decline", decline)
	handoffID(t, declined, "declined")
	if again := f.receiveHandoff(t, thread, "decline_handoff", "decline", decline); again != declined {
		t.Fatalf("replay: %s", again)
	}
	if text := f.receiveHandoff(t, thread, "accept_handoff", "late", link); !strings.Contains(text, "conflict") {
		t.Fatalf("accepted after decline: %s", text)
	}
	if text := f.call(t, "worker", "get_handoff", "seen", link); !strings.Contains(text, `"state":"declined"`) || !strings.Contains(text, "do not deploy") {
		t.Fatalf("sender view: %s", text)
	}
	f.deliverHandoff(t, 1)
}
