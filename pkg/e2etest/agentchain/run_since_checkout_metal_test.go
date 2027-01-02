//go:build metal

// adr: 20261224211500 amendment 3 — a run on a commit larger than a run may
// save goes back to its steps, and is continued: its VM sends only what it
// changed, and agentd puts the commit back in front of that.
package agentchain_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// largeCommit is a GitHub-shaped archive that does not compress below bytes.
func largeCommit(t *testing.T, bytesTotal int) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	tw, random, when := tar.NewWriter(gz), rand.NewChaCha8([32]byte{1}), time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	add := func(name string, body []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: "acme-app-1/" + name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body)), ModTime: when}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	add("old", []byte("deleted by the run"))
	add("edited", []byte("0"))
	const files = 2000
	body := make([]byte, bytesTotal/files)
	for i := range files {
		_, _ = random.Read(body)
		add(fmt.Sprintf("src/%d/%d", i%50, i), body)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// storeCommit puts a commit where agentd looks before it asks GitHub.
func storeCommit(t *testing.T, storageRoot, accountID, repository, commit string, installation int64, archive []byte) {
	t.Helper()
	sum, repo := sha256.Sum256(archive), sha256.Sum256([]byte(repository))
	digest := hex.EncodeToString(sum[:])
	var image bytes.Buffer
	if err := agentrunproto.WriteInputImage(&image, bytes.NewReader(archive), int64(len(archive)), sum); err != nil {
		t.Fatal(err)
	}
	ref := fmt.Sprintf("%srefs/%s/%d/%x/%s.json", agentrunproto.InputKeyPrefix, accountID, installation, repo, commit)
	for key, body := range map[string][]byte{agentrunproto.InputImageKey(accountID, digest): image.Bytes(),
		ref: fmt.Appendf(nil, `{"sha256":%q,"bytes":%d}`, digest, len(archive))} {
		p := filepath.Join(storageRoot, key)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, body, 0o644)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMetalAgentRunRewindsALargeCheckout(t *testing.T) {
	ctx := context.Background()
	// Each step also edits the checkout; the first deletes a file of it.
	claude := strings.NewReplacer(
		`fs.writeFileSync("/work/step"+i,"step "+i);`, `fs.writeFileSync("/work/step"+i,"step "+i);fs.writeFileSync("/input/repo/edited",""+i);fs.rmSync("/input/repo/old",{force:true});`,
		`{resumed,status,`, `{resumed,status,edited:fs.readFileSync("/input/repo/edited","utf8"),old:fs.existsSync("/input/repo/old"),unchanged:unchanged(),`,
		`const session=`, `const unchanged=()=>{const h=require("crypto").createHash("sha256");let n=0;for(let i=0;i<2000;i++){const f="/input/repo/src/"+i%50+"/"+i;h.update(fs.readFileSync(f));n+=fs.statSync(f).mtimeMs===Date.UTC(2026,0,2,3,4,5)?1:0}return n+" "+h.digest("hex")};const session=`,
	).Replace(steppingClaude)
	c := startWorkspaceChain(t, map[string]string{"usr/local/bin/claude": claude}, "FAAS_AGENTD_RUN_CHECKPOINTS=1", "FAAS_AGENTD_SAVE_SINCE_CHECKOUT=1", "FAAS_AGENTD_CHECKOUTS=1")
	releaseFlag(t, ctx, c.pool, platformflags.AgentRunCheckpoints)
	var accountID string
	if err := c.pool.QueryRow(ctx, `SELECT account_id::text FROM outbound_integrations WHERE id=$1`, c.integration).Scan(&accountID); err != nil {
		t.Fatal(err)
	}
	const repository, commit, installation = "acme/app", "0123456789abcdef0123456789abcdef01234567", 42
	if _, err := c.pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id, default_branch, sealed_install_token, token_expires_at, audit_github_login)
		VALUES ($1, $2, 'main', '\x00', now() + interval '1 day', 'acme')`, accountID, installation); err != nil {
		t.Fatal(err)
	}
	archive := largeCommit(t, 140<<20)
	limit := api.AgentRunCheckpointsMaxBytes[api.PlanPro.PlanIndex()]
	if int64(len(archive)) <= limit {
		t.Fatalf("the commit is %d bytes; want more than a run may save, %d", len(archive), limit)
	}
	storeCommit(t, c.storageRoot, accountID, repository, commit, installation, archive)
	c.client.do("POST", "/v1/agents", api.CreateAgentRequest{Name: "coder", AgentVersionSpec: api.AgentVersionSpec{
		Harness: api.AgentHarness{Preset: "claude-code"}, PromptTemplate: "{{prompt}}", TimeoutSec: 300,
		Integrations: map[string]string{"anthropic": c.integration}, AIBudgetMillicents: 200_000, KeepWorkspace: true, Checkpoints: true}}, nil)

	type result struct {
		steppingResult
		Edited, Unchanged string
		Old               bool
	}
	var whole string // the files no run changed
	run := func(from string, step *int, prompt, edited string, files ...string) api.AgentRun {
		t.Helper()
		started := time.Now()
		req := api.CreateAgentRunRequest{Prompt: &prompt, ContinueFrom: from, FromStep: step}
		if from == "" {
			req.Checkout = &api.AgentCheckout{Repository: repository, Commit: commit}
		}
		var created api.AgentRun
		c.client.do("POST", "/v1/agents/coder/runs", req, &created)
		ended := c.client.awaitRun(created)
		var got result
		outputs := c.client.outputs(ended.ID)
		if ended.State != "succeeded" || json.Unmarshal(outputs.Result, &got) != nil || got.Edited != edited || got.Old != (edited == "0") ||
			!slices.Equal(got.Files, files) {
			t.Fatalf("%s: run %s is %s %+v and left %s\nwant edited %s, files %v\n%s", prompt, ended.ID, ended.State, ended.Outcome, outputs.Result, edited, files, outputs.LogTail)
		}
		if whole == "" {
			whole = got.Unchanged
		}
		if got.Unchanged != whole || !strings.HasPrefix(whole, "2000 ") {
			t.Errorf("%s: unchanged files are %q, were %q; want 2000 with the commit's time", prompt, got.Unchanged, whole)
		}
		if ended.Workspace == nil || ended.Workspace.Status != "kept" {
			t.Errorf("%s: workspace %+v", prompt, ended.Workspace)
		}
		var saved, first int64
		if err := c.pool.QueryRow(ctx, `SELECT coalesce(sum(size_bytes),0)::bigint, count(*) FILTER (WHERE step=0 AND checkout_bytes=$2)
			FROM agent_run_checkpoints WHERE run_id=$1 AND status='kept'`, ended.ID, len(archive)).Scan(&saved, &first); err != nil || first != 1 || saved > 1<<20 {
			t.Errorf("%s: checkpoints hold %d bytes, %d start from the commit: %v", prompt, saved, first, err)
		}
		t.Logf("%s: %v, checkpoints %d bytes of a %d byte commit", prompt, time.Since(started).Round(time.Millisecond), saved, len(archive))
		return ended
	}
	first := run("", nil, "first", "4", "step1", "step2", "step3", "step4")
	second := run(first.ID, new(3), "back to step 3", "2", "step1", "step2")
	run(first.ID, new(1), "back to step 1", "4", "step1", "step2", "step3", "step4") // no conversation yet: the harness starts afresh
	run(second.ID, new(1), "back to a step of that run", "2", "step1", "step2")
	third := run(first.ID, nil, "continue", "4", "step1", "step2", "step3", "step4")
	run(third.ID, nil, "continue that", "4", "step1", "step2", "step3", "step4")
}
