package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
)

// Checked results and repository changes (ADR-20261224190100).

const (
	// agentBaselineDir and agentBaselineFile keep the checkout's file
	// versions under the working directory, so a kept workspace carries
	// them to the run that continues it.
	agentBaselineDir  = ".gregale"
	agentBaselineFile = "checkout.json"
	// agentChangesTimeout bounds the comparison, inside vmmd's slack after
	// the harness has exited.
	agentChangesTimeout = 15 * time.Second
)

// agentResultProblem says why the result in dir does not satisfy schema, or
// "" when it does. A problem with the other output files is not its concern.
func agentResultProblem(dir string, req agentrunproto.Request, schema *executionworkflow.Schema) (string, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return agentResultName + " is missing", nil
	}
	if err != nil {
		return "", fmt.Errorf("open %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(agentResultName)
	if err != nil || !info.Mode().IsRegular() {
		return agentResultName + " is missing", nil //nolint:nilerr // there is no result to read
	}
	data, tooBig, err := readBounded(root, agentResultName, req.MaxResultBytes)
	if err != nil {
		return "", fmt.Errorf("read the result: %w", err)
	}
	if tooBig || !agentrunproto.IsJSONObject(data) {
		return fmt.Sprintf("%s is not a JSON object of at most %d bytes", agentResultName, req.MaxResultBytes), nil
	}
	return executionworkflow.ValidateResult(data, schema), nil
}

// agentRepairPrompt asks the harness to fix its result.
func agentRepairPrompt(problem string) string {
	return "Your result was not accepted: " + problem + ". Write " + filepath.Join(agentOutputDir, agentResultName) +
		" again so that it matches the JSON Schema in " + filepath.Join(agentInputDir, api.AgentResultSchemaFile) +
		". Do not redo the rest of your work."
}

// agentRepairSeconds is what is left of the run's time for a repair turn; 0
// when that is too little. Time the host added for approval waits is not
// known here, so it does not count.
func agentRepairSeconds(req agentrunproto.Request, elapsed time.Duration) int {
	total := req.TimeoutSec
	if req.Repair != nil && req.Repair.TimeoutSec > 0 {
		total = min(total, req.Repair.TimeoutSec)
	}
	left := total - int(elapsed/time.Second)
	if left < api.AgentResultRepairMinSec {
		return 0
	}
	return left
}

// checkoutFailureMessage tells the run's owner why the checkout failed.
func checkoutFailureMessage(err error) string {
	return boundedFailure("the repository could not be unpacked: " + strings.ReplaceAll(err.Error(), "agentrunproto: ", ""))
}

// boundedFailure fits a message in a result.
func boundedFailure(message string) string {
	cut := agentrunproto.MaxFailureMessageBytes
	if len(message) <= cut {
		return message
	}
	for cut > 0 && !utf8.RuneStart(message[cut]) {
		cut--
	}
	return message[:cut]
}

func saveAgentBaseline(workDir string, base agentrunproto.CheckoutBaseline) error {
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(agentBaselineDir, 0o755); err != nil {
		return err
	}
	f, err := root.Create(agentBaselineDir + "/" + agentBaselineFile)
	if err != nil {
		return err
	}
	return errors.Join(agentrunproto.WriteBaseline(f, base), f.Close())
}

func loadAgentBaseline(workDir string) (agentrunproto.CheckoutBaseline, error) {
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(agentBaselineDir + "/" + agentBaselineFile)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return agentrunproto.ReadBaseline(f)
}

// addRepositoryChanges adds the checkout's changes to the outputs of a run
// that succeeded. When they do not fit beside the run's own files, the file
// says so and the pull request fails with that reason.
func addRepositoryChanges(ctx context.Context, out *agentOutputs, repo string, base agentrunproto.CheckoutBaseline, req agentrunproto.Request) error {
	ctx, cancel := context.WithTimeout(ctx, agentChangesTimeout)
	defer cancel()
	changes, err := agentrunproto.CollectChanges(ctx, repo, base, *req.Changes)
	if err != nil {
		return err
	}
	// The run's own file of that name, if any, gives way.
	kept, total := out.files[:0:0], 0
	for _, f := range out.files {
		if f.Name != api.AgentRepositoryChangesFile {
			kept, total = append(kept, f), total+f.Size
		}
	}
	content, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	if total+len(content) > req.MaxOutputBytes {
		if content, err = json.Marshal(agentrunproto.RepositoryChanges{Error: "the changes do not fit beside the run's output files"}); err != nil {
			return err
		}
	}
	if len(kept) == req.MaxOutputFiles || total+len(content) > req.MaxOutputBytes {
		return errors.New("the run's output files leave no room for its changes")
	}
	out.files = append(kept, agentrunproto.NewOutputFile(api.AgentRepositoryChangesFile, content))
	return nil
}
