package repairpatch

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

//go:embed runner.py
var runner string

const MaxArchiveBytes = 16 << 20

type Input struct {
	Path         string          `json:"path"`
	SourceRoot   string          `json:"source_root"`
	FailedTree   string          `json:"failed_tree"`
	BaseTree     string          `json:"base_tree"`
	PatchSHA256  string          `json:"patch_sha256"`
	ExpectedHTTP int             `json:"expected_http"`
	Fixture      json.RawMessage `json:"fixture"`
	SameBase     bool            `json:"same_base"`
	PassingTree  string          `json:"passing_tree,omitempty"`
}

type Result struct {
	BaselineHTTP         int      `json:"baseline_http_status"`
	FixedHTTP            int      `json:"fixed_http_status"`
	TestedTree           string   `json:"tested_source_tree"`
	FailureCode          string   `json:"failure_code"`
	PublicationSHA256    string   `json:"publication_sha256"`
	Changes              []Change `json:"-"`
	GeneratedPatchSHA256 string   `json:"generated_patch_sha256"`
	GeneratedPatch       string   `json:"-"`
}

func Validate(ctx context.Context, origin, sandboxID, token string, input Input, patch string, failed, base, passing []byte) (Result, error) {
	client := &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	endpoint := strings.TrimSuffix(origin, "/") + "/v1/sandboxes/" + url.PathEscape(sandboxID)
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"fix.diff", []byte(patch)}, {"failed.tar.gz", failed}, {"base.tar.gz", base}, {"passing.tar.gz", passing},
	} {
		if len(file.data) == 0 {
			continue
		}
		resp, err := call(ctx, client, http.MethodPut, endpoint+"/files?"+url.Values{"path": {file.name}}.Encode(), token, "application/octet-stream", file.data)
		if err != nil {
			return Result{}, err
		}
		_ = resp.Body.Close()
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return Result{}, err
	}
	body, err := json.Marshal(map[string]any{
		"cmd":        []string{"python3", "-I", "-c", runner, string(payload)},
		"timeout_ms": 295000, "max_output_bytes": 4096, "run_as": "root", "background": true,
	})
	if err != nil {
		return Result{}, err
	}
	var started sandboxproto.ExecResult
	if err := readSandboxJSON(ctx, client, http.MethodPost, endpoint+"/exec", token, body, &started); err != nil {
		return Result{}, err
	}
	if started.Handle == "" {
		return Result{}, errors.New("repair sandbox did not start")
	}
	output, err := waitSandboxCommand(ctx, client, endpoint, token, started.Handle)
	if err != nil {
		return Result{}, err
	}
	var result Result
	if json.Unmarshal(output, &result) != nil {
		return Result{}, errors.New("invalid repair sandbox result")
	}
	switch result.FailureCode {
	case "unsupported_source_tree", "source_too_large", "patch_does_not_apply", "source_tree_mismatch",
		"unsupported_fastapi_layout", "dependency_install_failed", "fastapi_start_failed", "request_unavailable",
		"patch_digest_mismatch", "empty_patch", "baseline_did_not_reproduce", "patch_check_failed", "sandbox_execution_failed",
		"proposal_unavailable", "proposal_base_handler_changed":
		return result, nil
	case "":
		if result.BaselineHTTP == input.ExpectedHTTP && result.FixedHTTP >= 200 && result.FixedHTTP < 300 &&
			api.ValidSourceConfigurationCommit(result.TestedTree) && result.TestedTree != input.BaseTree {
			if result.PublicationSHA256 != "" {
				raw, err := readSandboxArtifact(ctx, client, endpoint, token, "publication.json", maxPublicationJSON)
				if err != nil {
					return Result{}, err
				}
				result.Changes, err = ReadChanges(raw, result.PublicationSHA256)
				if err != nil {
					return Result{}, err
				}
			}
			if input.PassingTree != "" {
				raw, err := readSandboxArtifact(ctx, client, endpoint, token, "proposal.diff", api.PromotionRepairPatchMaxBytes)
				if err != nil {
					return Result{}, err
				}
				result.GeneratedPatch, err = ReadProposal(raw, result.GeneratedPatchSHA256)
				if err != nil || len(result.Changes) == 0 {
					return Result{}, errors.New("invalid verified repair proposal")
				}
			}
			return result, nil
		}
	}
	return Result{}, errors.New("invalid repair sandbox proof")
}

func readSandboxArtifact(ctx context.Context, client *http.Client, endpoint, token, name string, limit int64) ([]byte, error) {
	resp, err := call(ctx, client, http.MethodGet, endpoint+"/files?"+url.Values{"path": {name}}.Encode(), token, "application/octet-stream", nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return io.ReadAll(io.LimitReader(resp.Body, limit+1))
}

func waitSandboxCommand(ctx context.Context, client *http.Client, endpoint, token, handle string) ([]byte, error) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	endpoint += "/exec/" + url.PathEscape(handle) + "?max_bytes=4096"
	for {
		var value sandboxproto.ExecOutput
		if err := readSandboxJSON(ctx, client, http.MethodGet, endpoint, token, nil, &value); err != nil {
			return nil, err
		}
		if value.Handle != handle || value.SkippedOutput {
			return nil, errors.New("invalid repair sandbox command receipt")
		}
		if !value.Running {
			if value.ExitCode == nil || *value.ExitCode != 0 || value.Signal != 0 || value.StdoutOffset != int64(len(value.Stdout)) {
				return nil, errors.New("repair sandbox command failed")
			}
			return value.Stdout, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func readSandboxJSON(ctx context.Context, client *http.Client, method, endpoint, token string, data []byte, out any) error {
	resp, err := call(ctx, client, method, endpoint, token, "application/json", data)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return json.NewDecoder(io.LimitReader(resp.Body, 24<<10)).Decode(out)
}

func call(ctx context.Context, client *http.Client, method, endpoint, token, contentType string, data []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, errors.New("repair sandbox request failed")
	}
	return resp, nil
}
