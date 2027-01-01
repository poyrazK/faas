package agentd_test

// adr: 20261224213000 — amendment 6: every turn gets the files users sent,
// and a file goes when its conversation does.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestConversationFilesReachTheTurn(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	backend, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSchedd{}
	replica := newAgentd(t, store, fake).WithOutputFiles(&agentd.OutputFiles{Storage: backend}).
		WithConversations(store, func(context.Context) (storage.StorageBackend, error) { return backend, nil })
	queueRun(t, store, "ok") // creates the agent, and is claimed first
	if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	limits := agentstore.ConversationLimits{Open: 5, Runs: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}}
	conv, _, err := store.StartConversation(ctx, agentstore.NewConversation{AccountID: account, Agent: "ok", Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	upload := func(name, content string) (id, key string) {
		t.Helper()
		id, key, err := store.ReserveConversationFile(ctx, account, conv.ID, agentstore.NewConversationFile{Name: name, Bytes: int64(len(content)), AccountBytes: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		if err := backend.Put(ctx, key, strings.NewReader(content)); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(content))
		if err := store.CompleteConversationFile(ctx, id, "sha256:"+hex.EncodeToString(sum[:])); err != nil {
			t.Fatal(err)
		}
		return id, key
	}
	turn := func(content string, files ...string) agentstore.Message {
		t.Helper()
		if _, _, err := store.SendMessage(ctx, account, conv.ID, agentstore.NewMessage{Content: content, Files: files}, limits); err != nil {
			t.Fatal(err)
		}
		if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed {
			t.Fatalf("claim: %v %v", claimed, err)
		}
		found, err := store.ConversationMessages(ctx, account, conv.ID, 0, 100)
		if err != nil || len(found) == 0 {
			t.Fatalf("messages: %v", err)
		}
		return found[len(found)-1]
	}

	id, key := upload("log.txt", "what broke")
	if reply := turn("one", id); reply.RunState != agentstore.StateSucceeded {
		t.Fatalf("reply %+v", reply)
	}
	sent := func() string {
		for _, f := range fake.run.Files {
			if f.Path == "files/1/log.txt" {
				return string(f.Content)
			}
		}
		return ""
	}
	if sent() != "what broke" || !strings.Contains(strings.Join(fake.run.Command, " "), "/input/files/1/log.txt") {
		t.Errorf("the first turn got files %+v, command %q", fake.run.Files, fake.run.Command)
	}
	turn("two")
	if sent() != "what broke" {
		t.Error("the second turn did not get the earlier file")
	}

	// Contents that are not what was sent never reach a run. Of an earlier
	// message they are left out; the message's own end the turn.
	if err := backend.Put(ctx, key, strings.NewReader("what BROKE")); err != nil {
		t.Fatal(err)
	}
	if reply := turn("three"); reply.RunState != agentstore.StateSucceeded || sent() != "" || !strings.HasSuffix(fake.run.Command[1], "\nthree") {
		t.Errorf("a changed earlier file: %s, prompt %q", reply.RunState, fake.run.Command[1])
	}
	lost, lostKey := upload("lost.txt", "gone")
	if err := backend.Delete(ctx, lostKey); err != nil {
		t.Fatal(err)
	}
	if reply := turn("four", lost); reply.RunState != agentstore.StateFailed || reply.OutcomeCode != "files_unavailable" {
		t.Errorf("a file that is gone: %+v", reply)
	}
	if reply := turn("five"); reply.RunState != agentstore.StateSucceeded {
		t.Errorf("the turn after it: %+v", reply)
	}

	if err := store.DeleteConversation(ctx, account, conv.ID); err != nil {
		t.Fatal(err)
	}
	if err := replica.PruneConversationsOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Get(ctx, key); err == nil {
		t.Error("the file outlived its conversation")
	}
	if left, err := store.LeftoverConversationFiles(ctx); err != nil || len(left) != 0 {
		t.Errorf("rows left: %+v %v", left, err)
	}
}
