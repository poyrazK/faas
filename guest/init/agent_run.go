package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// Agent run guests (ADR-20261027090010 §3, §6) boot from the shared agent-base drive0
// with a platform layer whose only workload file is /etc/faas/agent.json.
// The command and inputs arrive later over agentrunproto, after the resume
// hook, so nothing tenant-specific is ever in the image or a snapshot.
const (
	agentManifestRelativePath = "etc/faas/agent.json"
	agentManifestKind         = "agent"
	agentManifestVersion      = 1

	agentInputDir   = "/input"
	agentWorkDir    = "/work"
	agentOutputDir  = "/work/output"
	agentResultName = "result.json"
	// agentUID is the guest runtime user (spec §4.8).
	agentUID = 1000
)

// agentWorkspaceSkip is what a kept workspace leaves out, by its path in
// the archive.
var agentWorkspaceSkip = map[string]bool{agentrunproto.WorkspaceWork + "/output/" + agentResultName: true}

type agentManifest struct {
	Kind    string `json:"kind"`
	Version int    `json:"version"`
}

func validateAgentManifest(data []byte) error {
	var m agentManifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return fmt.Errorf("decode agent manifest: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("agent manifest has trailing data")
	}
	if m.Kind != agentManifestKind || m.Version != agentManifestVersion {
		return fmt.Errorf("agent manifest must be kind %q version %d", agentManifestKind, agentManifestVersion)
	}
	return nil
}

// agentImageEnv is the ENV an agent's own image declares, which imaged
// recorded in its app manifest (ADR-20261223120000 §6). The preset base has
// no such manifest.
func agentImageEnv(fsys fs.FS) (map[string]string, error) {
	data, err := fs.ReadFile(fsys, strings.TrimPrefix(api.AppManifestPath, "/"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read image manifest: %w", err)
	}
	var m api.AppManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("decode image manifest: %w", err)
	}
	return m.Env, nil
}

// stageAgentInputs writes the request's files under dir, read-only for the
// harness: owned by guest-init's user, directories 0755 and files 0644. The
// paths were validated by agentrunproto; os.Root keeps them inside dir anyway.
func stageAgentInputs(dir string, files []agentrunproto.File) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()
	for _, f := range files {
		if err := agentrunproto.ValidRelativePath(f.Path); err != nil {
			return fmt.Errorf("input %q: %w", f.Path, err)
		}
		if parent := path.Dir(f.Path); parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				return fmt.Errorf("create input directory %s: %w", parent, err)
			}
		}
		if err := root.WriteFile(f.Path, f.Content, 0o644); err != nil {
			return fmt.Errorf("write input %s: %w", f.Path, err)
		}
	}
	return nil
}

// agentOutputs is what a successful run returns, or why it may not.
type agentOutputs struct {
	result      json.RawMessage
	files       []agentrunproto.OutputFile
	failureCode string
	// dropped are files of the earlier run that no longer fit.
	dropped []string
}

// collectAgentOutputs reads dir after the harness has exited: result.json
// becomes the inline result and every other regular file a bounded output
// file. Symlinks and special files are skipped, never followed; os.Root keeps
// every read inside dir. partial is for a run that did not succeed: it takes
// what is valid and fits and leaves the rest, so it never has a failure code.
// restored is what a kept workspace had put in dir; what the run left as it
// was belongs to the earlier run, so it is neither returned nor counted.
func collectAgentOutputs(dir string, req agentrunproto.Request, restored map[string]fs.FileInfo, partial bool) (agentOutputs, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return agentOutputs{}, nil
	}
	if err != nil {
		return agentOutputs{}, fmt.Errorf("open %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()
	var out agentOutputs
	total := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if partial {
				return nil // removed by a process still exiting, or unreadable
			}
			return walkErr
		}
		if name == "." || entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		if name == agentResultName {
			data, tooBig, err := readBounded(root, name, req.MaxResultBytes)
			if err != nil {
				if partial {
					return nil
				}
				return err
			}
			if tooBig || !agentrunproto.IsJSONObject(data) {
				if partial {
					return nil
				}
				out.failureCode = agentrunproto.FailureInvalidResult
				return fs.SkipAll
			}
			out.result = data
			return nil
		}
		if unchangedOutput(entry, restored[name]) {
			return nil
		}
		if agentrunproto.ValidRelativePath(name) != nil || len(out.files) == req.MaxOutputFiles {
			if partial {
				return nil
			}
			out.failureCode = agentrunproto.FailureOutputLimit
			return fs.SkipAll
		}
		data, tooBig, err := readBounded(root, name, req.MaxOutputBytes-total)
		if err != nil {
			if partial {
				return nil
			}
			return err
		}
		if tooBig {
			if partial {
				return nil
			}
			out.failureCode = agentrunproto.FailureOutputLimit
			return fs.SkipAll
		}
		total += len(data)
		out.files = append(out.files, agentrunproto.NewOutputFile(name, data))
		return nil
	})
	if err != nil {
		return agentOutputs{}, fmt.Errorf("collect outputs: %w", err)
	}
	if out.failureCode != "" {
		return agentOutputs{failureCode: out.failureCode}, nil
	}
	return out, nil
}

// agentOutputsWithKept is collectAgentOutputs, and for a run that continues
// one that did not succeed also what that one had left in dir. Those files
// come last and only as far as they fit, so they never fail the run; dropped
// names the rest.
func agentOutputsWithKept(dir string, req agentrunproto.Request, restored map[string]fs.FileInfo, partial bool) (agentOutputs, error) {
	out, err := collectAgentOutputs(dir, req, restored, partial)
	if err != nil || out.failureCode != "" || len(restored) == 0 || req.Env[agentrunproto.ReturnKeptOutputsEnv] != "1" {
		return out, err
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return agentOutputs{}, fmt.Errorf("open %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()
	left := req.MaxOutputBytes
	for _, f := range out.files {
		left -= f.Size
	}
	for _, name := range slices.Sorted(maps.Keys(restored)) {
		info, err := root.Lstat(name)
		if err != nil || name == agentResultName || !unchangedOutput(fs.FileInfoToDirEntry(info), restored[name]) || agentrunproto.ValidRelativePath(name) != nil {
			continue
		}
		if len(out.files) == req.MaxOutputFiles {
			out.dropped = append(out.dropped, name)
			continue
		}
		data, tooBig, err := readBounded(root, name, left)
		if err != nil || tooBig {
			out.dropped = append(out.dropped, name)
			continue
		}
		left -= len(data)
		out.files = append(out.files, agentrunproto.NewOutputFile(name, data))
	}
	return out, nil
}

// droppedOutputsNamed is how many dropped files the run's log names.
const droppedOutputsNamed = 10

// noteDroppedOutputs says in the run's log which files of the earlier run it
// does not return.
func noteDroppedOutputs(log io.Writer, dropped []string) {
	if len(dropped) == 0 {
		return
	}
	more := ""
	if n := len(dropped) - droppedOutputsNamed; n > 0 {
		more = fmt.Sprintf(" and %d more", n)
	}
	_, _ = fmt.Fprintf(log, "gregale: not returned, past the run's output limits: files the earlier run left in output/: %q%s\n",
		dropped[:min(len(dropped), droppedOutputsNamed)], more)
}

// restoredOutputs lists the regular files a restored workspace put in dir, by
// their paths in it, before the harness starts.
func restoredOutputs(dir string) (map[string]fs.FileInfo, error) {
	files := map[string]fs.FileInfo{}
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		files[name], err = entry.Info()
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("list restored outputs: %w", err)
	}
	return files, nil
}

// unchangedOutput reports whether entry is still the restored file before.
func unchangedOutput(entry fs.DirEntry, before fs.FileInfo) bool {
	if before == nil {
		return false
	}
	now, err := entry.Info()
	return err == nil && os.SameFile(now, before) && now.Size() == before.Size() && now.ModTime().Equal(before.ModTime())
}

// readBounded reads at most limit bytes of name, reporting whether the file
// holds more.
func readBounded(root *os.Root, name string, limit int) ([]byte, bool, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > limit {
		return nil, true, nil
	}
	return data, false, nil
}

// agentRunStatus maps the job supervisor's exit report to a run state. The
// kernel OOM killer's SIGKILL looks like any other signal death, so the
// guest's oom_kill counter decides it.
func agentRunStatus(payload JobExitPayload, oomKilled bool) (agentrunproto.Status, string) {
	switch payload.ErrorClass {
	case "succeeded":
		return agentrunproto.StatusSucceeded, ""
	case "timeout":
		return agentrunproto.StatusTimedOut, ""
	case "cancelled":
		return agentrunproto.StatusCancelled, ""
	}
	if oomKilled && (payload.Signal == 9 || payload.ExitCode == 137) {
		return agentrunproto.StatusOutOfMemory, ""
	}
	if payload.ErrorClass == "infra" && (payload.ExitCode == 126 || payload.ExitCode == 127) {
		return agentrunproto.StatusFailed, agentrunproto.FailureInfra
	}
	return agentrunproto.StatusFailed, ""
}

// oomKillCount reads the kernel's oom_kill counter from /proc/vmstat text.
func oomKillCount(vmstat io.Reader) int64 {
	scanner := bufio.NewScanner(vmstat)
	for scanner.Scan() {
		if name, value, ok := strings.Cut(scanner.Text(), " "); ok && name == "oom_kill" {
			n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err == nil {
				return n
			}
		}
	}
	return 0
}

// agentRunEnv is the harness environment: a fixed base, then the request's
// variables (the preset's env and the relay URLs the host sets).
// image is the ENV of the agent's own image, nil on the preset base; it wins
// over the defaults, except for the identity the harness runs as.
func agentRunEnv(home string, image, requested map[string]string) []string {
	env := map[string]string{
		"PATH":   "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"LANG":   "C.UTF-8",
		"TMPDIR": "/tmp",
	}
	maps.Copy(env, image)
	env["HOME"], env["USER"] = home, "app"
	for k, v := range requested {
		env[k] = v
	}
	// The relay URL is platform-owned and set after the run's values, like
	// an app's (ADR-989); the model base URLs agentd sets point under it.
	env["GREGALE_OUTBOUND_URL"] = OutboundRelayEndpoint
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// agentRunTrustEnv installs the CA of the run's broker under root and returns
// the request's variables with the exposed secrets and the placeholders
// beneath them (ADR-20261226200000 §6).
func agentRunTrustEnv(root string, req agentrunproto.Request) (map[string]string, error) {
	if len(req.SecretEnv) > 0 {
		env := maps.Clone(req.SecretEnv)
		maps.Copy(env, req.Env)
		req.Env = env
	}
	if req.EgressTrust == nil {
		return req.Env, nil
	}
	caPEM, spki, err := egressCA(req.EgressTrust.CA)
	if err != nil {
		return nil, err
	}
	env, _, err := installEgressTrust(root, caPEM, spki, req.EgressTrust.Env)
	if err != nil {
		return nil, err
	}
	maps.Copy(env, req.Env)
	return env, nil
}

// agentRunDeadline adds the time the run is stopped at, in Unix seconds, when
// the host said how long the run may take: the host cannot know when the
// harness starts. Time a person takes to approve a tool call only moves the
// real deadline later.
func agentRunDeadline(env []string, requested map[string]string, now time.Time) []string {
	seconds, err := strconv.Atoi(requested[api.AgentRunTimeoutEnv])
	if err != nil || seconds < 1 {
		return env
	}
	return append(env, api.AgentRunDeadlineEnv+"="+strconv.FormatInt(now.Add(time.Duration(seconds)*time.Second).Unix(), 10))
}

// agentContextLower is the overlay's lowerdir: source first, so it wins
// over a dependency path of the same name.
func agentContextLower(root string, deps bool) string {
	lower := path.Join(root, "src")
	if deps {
		lower += ":" + path.Join(root, "deps")
	}
	return lower
}
