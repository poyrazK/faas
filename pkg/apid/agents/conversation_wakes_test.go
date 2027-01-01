package agents_test

// adr: 20261224213000

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type nudgedConversations struct {
	followed
	nudges chan string
}

func (n *nudgedConversations) ConversationNudges(context.Context, *slog.Logger) (<-chan string, error) {
	return n.nudges, nil
}

// An idle conversation's stream sends a new message as it is announced, not
// at its next poll, and other conversations' announcements do not wake it.
func TestStreamConversationWakes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	idle := agentstore.LiveConversation{LastSeq: 0}
	f := &nudgedConversations{nudges: make(chan string)}
	f.states, f.end = []agentstore.LiveConversation{idle, {LastSeq: 1}}, cancel
	f.messages = []agentstore.Message{{Seq: 1, Role: "user", Content: "new"}}
	h := newHandler(&fakeStore{})
	h.Conversations = f
	h.StartStream = func(w http.ResponseWriter, _ *http.Request) (http.ResponseWriter, context.Context, context.CancelFunc) {
		go func() {
			f.nudges <- "88888888-8888-8888-8888-888888888888"
			f.nudges <- conversationID
		}()
		return w, ctx, func() {}
	}
	go h.RunConversationWakes(ctx)
	began := time.Now()
	rec := serve(h.StreamConversation, api.PlanPro, http.MethodGet, "/x", "", map[string]string{"id": strings.ToUpper(conversationID)})
	if took := time.Since(began); took > api.AgentConversationStreamIdlePollMillis*time.Millisecond/2 {
		t.Errorf("the message took %s", took)
	}
	if !strings.Contains(rec.Body.String(), `"content":"new"`) {
		t.Errorf("no message in\n%s", rec.Body)
	}
	close(f.nudges)
}
