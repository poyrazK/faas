// adr: 20261224213000
package agentd_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestConversationTurnsFollowEachOther(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	backend, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSchedd{workspace: []byte("the archive")}
	replica := newAgentd(t, store, fake).WithWorkspaces(&agentd.Workspaces{Store: store, Storage: backend}).
		WithOutputFiles(&agentd.OutputFiles{Storage: backend}).
		WithConversations(store, func(context.Context) (storage.StorageBackend, error) { return backend, nil })
	queueRun(t, store, "ok") // creates the agent, and is claimed first
	limits := agentstore.ConversationLimits{Open: 5, Runs: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}}
	conv, _, err := store.StartConversation(ctx, agentstore.NewConversation{AccountID: account, Agent: "ok", Limits: limits,
		Message: &agentstore.NewMessage{Content: "one"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SendMessage(ctx, account, conv.ID, agentstore.NewMessage{Content: "two"}, limits); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed {
			t.Fatalf("claim %d: %v %v", i, claimed, err)
		}
	}
	if fake.run.Restore == nil || fake.run.KeepWorkspace == nil {
		t.Errorf("the second turn neither restored nor kept a workspace: %+v", fake.run)
	}
	found, err := store.ConversationMessages(ctx, account, conv.ID, 0, 10)
	if err != nil || len(found) != 4 {
		t.Fatalf("messages %+v %v", found, err)
	}
	for _, m := range found[2:] {
		if m.Role != agentstore.RoleAssistant || !strings.HasPrefix(m.Content, "working on") || m.RunState != agentstore.StateSucceeded {
			t.Errorf("reply %+v", m)
		}
	}

	if err := store.DeleteConversation(ctx, account, conv.ID); err != nil {
		t.Fatal(err)
	}
	out, err := store.RunOutputs(ctx, account, found[2].RunID)
	if err != nil || len(out.Files) != 1 {
		t.Fatalf("outputs %+v %v", out, err)
	}
	if err := replica.PruneConversationsOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Get(ctx, out.Files[0].Key); !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the output file is still there: %v", err)
	}
	if out, err := store.RunOutputs(ctx, account, found[2].RunID); !errors.Is(err, agentstore.ErrNotFound) {
		t.Errorf("outputs left %+v %v", out, err)
	}
}

// slowStorage stores a workspace only once stored returns.
type slowStorage struct {
	storage.StorageBackend
	stored func(key string) error
}

func (s slowStorage) Put(ctx context.Context, key string, r io.Reader) error {
	if strings.Contains(key, "workspace") {
		if err := s.stored(key); err != nil {
			return err
		}
	}
	return s.StorageBackend.Put(ctx, key, r)
}

// adr: 20261224213000 amendment 8 — the reply is there before the turn's files
// are stored, and the next turn starts after that, with them or without.
func TestReplyComesBeforeTheFiles(t *testing.T) {
	for name, failure := range map[string]error{"stored": nil, "not stored": errors.New("the store is down")} {
		t.Run(name, func(t *testing.T) {
			_, store := openStore(t)
			ctx := context.Background()
			local, err := storage.NewLocalStorageBackend(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			queueRun(t, store, "ok") // creates the agent, and is claimed first
			limits := agentstore.ConversationLimits{Open: 5, Runs: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}}
			conv, _, err := store.StartConversation(ctx, agentstore.NewConversation{AccountID: account, Agent: "ok", Limits: limits,
				Message: &agentstore.NewMessage{Content: "one"}})
			if err != nil {
				t.Fatal(err)
			}
			seen := 0
			backend := slowStorage{StorageBackend: local, stored: func(string) error {
				if seen++; seen > 1 {
					return nil
				}
				found, err := store.ConversationMessages(ctx, account, conv.ID, 0, 10)
				if err != nil || len(found) != 2 || found[1].Role != agentstore.RoleAssistant || found[1].RunState != agentstore.StateSucceeded {
					t.Errorf("no reply while the files are stored: %+v %v", found, err)
				}
				if m, _, err := store.SendMessage(ctx, account, conv.ID, agentstore.NewMessage{Content: "two"}, limits); err != nil || m.RunID != "" {
					t.Errorf("the next turn did not wait: %+v %v", m, err)
				}
				return failure
			}}
			fake := &fakeSchedd{workspace: []byte("the archive")}
			replica := newAgentdWith(t, store, fake, func(c *agentd.Config) { c.ReplyBeforeFiles = true }).
				WithWorkspaces(&agentd.Workspaces{Store: store, Storage: backend}).
				WithConversations(store, func(context.Context) (storage.StorageBackend, error) { return backend, nil })
			for i := range 3 {
				if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed {
					t.Fatalf("claim %d: %v %v", i, claimed, err)
				}
			}
			if restored := fake.run.Restore != nil; restored != (failure == nil) {
				t.Errorf("the next turn restored files: %v", restored)
			}
		})
	}
}

// Without the switch the files are stored first, as an older apid needs.
func TestFilesComeBeforeTheReply(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	local, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	queueRun(t, store, "ok")
	conv, _, err := store.StartConversation(ctx, agentstore.NewConversation{AccountID: account, Agent: "ok", Message: &agentstore.NewMessage{Content: "one"},
		Limits: agentstore.ConversationLimits{Open: 5, Runs: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}}})
	if err != nil {
		t.Fatal(err)
	}
	stored := 0
	backend := slowStorage{StorageBackend: local, stored: func(string) error {
		stored++
		if found, err := store.ConversationMessages(ctx, account, conv.ID, 0, 10); err != nil || len(found) != 1 {
			t.Errorf("the reply came first: %+v %v", found, err)
		}
		return nil
	}}
	replica := newAgentd(t, store, &fakeSchedd{workspace: []byte("the archive")}).WithWorkspaces(&agentd.Workspaces{Store: store, Storage: backend}).
		WithConversations(store, func(context.Context) (storage.StorageBackend, error) { return backend, nil })
	for i := range 2 {
		if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed {
			t.Fatalf("claim %d: %v %v", i, claimed, err)
		}
	}
	if found, err := store.ConversationMessages(ctx, account, conv.ID, 0, 10); err != nil || len(found) != 2 || stored == 0 {
		t.Errorf("stored %d times, messages %+v %v", stored, found, err)
	}
}

func TestSavedReply(t *testing.T) {
	long := strings.Repeat("a", api.AgentConversationReplyMaxBytes) + "END"
	for _, tc := range []struct {
		name, result, stdout string
		dropped              bool
		want                 string
		truncated            bool
	}{
		{name: "standard output", stdout: "\n It works.\n", want: "It works."},
		{name: "the harness named one", result: `{"reply":"Named.","x":1}`, stdout: "noise", want: "Named."},
		{name: "a reply that is not text", result: `{"reply":{"a":1}}`, stdout: "Printed.", want: "Printed."},
		{name: "claude code", stdout: `{"type":"result","subtype":"success","result":"Done.","usage":{"input_tokens":3}}` + "\n", want: "Done."},
		{name: "claude code without an answer", stdout: `{"type":"result","subtype":"error_max_turns","is_error":true}`, want: ""},
		{name: "JSON of its own", stdout: `{"result":"x","type":"other"}`, want: `{"result":"x","type":"other"}`},
		{name: "a credential", stdout: "key AKIAQQQQQQQQQQQQQQQQ found", want: "key [REDACTED] found"},
		{name: "a lost start", stdout: "half a line\nthe rest", dropped: true, want: "the rest", truncated: true},
		{name: "too long", stdout: long, want: long[3:], truncated: true},
	} {
		got := agentd.SavedReply(json.RawMessage(tc.result), []byte(tc.stdout), tc.dropped)
		if got.Truncated != tc.truncated || got.Text != tc.want && (tc.name != "a credential" || strings.Contains(got.Text, "AKIA")) {
			t.Errorf("%s: %.80q %v", tc.name, got.Text, got.Truncated)
		}
	}
}

// adr: 20261224213000 amendment 5
func TestSavedReplyQuestion(t *testing.T) {
	for result, want := range map[string]string{
		`{"reply":"Done.","question":{"text":"Ship it?","choices":["Yes","No"]}}`: "Ship it?",
		`{"question":{"text":" "}}`: "",
		`{"question":"Ship it?"}`:   "",
		`{"reply":"Done."}`:         "",
	} {
		got := agentd.SavedReply(json.RawMessage(result), nil, false).Question
		if want == "" && got != nil || want != "" && (got == nil || got.Text != want || len(got.Choices) != 2) {
			t.Errorf("%s: %+v", result, got)
		}
	}
}
