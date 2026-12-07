package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

type devLocalPreviewCheckResult struct {
	Preview            string `json:"preview"`
	DeploymentID       string `json:"deployment_id"`
	CommitSHA          string `json:"commit_sha"`
	Method             string `json:"method"`
	Path               string `json:"path"`
	RecordedHTTPStatus int    `json:"recorded_http_status"`
	LocalHTTPStatus    int    `json:"local_http_status,omitempty"`
	Matched            bool   `json:"matched"`
}

func devLocalPreviewCheckEvidence(plan previewrepro.DeploymentPlan) devLocalPreviewCheckResult {
	check := plan.RecordedCheck
	return devLocalPreviewCheckResult{Preview: plan.PreviewSlug, DeploymentID: plan.DeploymentID,
		CommitSHA: plan.CommitSHA, Method: http.MethodGet, Path: check.Path, RecordedHTTPStatus: check.HTTPStatus}
}

func serveDevLocalPreviewCheck(ctx context.Context, opts devLocalAppOptions, plan previewrepro.DeploymentPlan) (devLocalPreviewCheckResult, error) {
	result := devLocalPreviewCheckEvidence(plan)
	opts.check = func(ctx context.Context, address string) error {
		status, err := probeDevLocalPreview(ctx, address, result.Path, nil, api.DeploymentResponseCheckTimeout)
		if err == nil {
			result.LocalHTTPStatus = status
			result.Matched = status == result.RecordedHTTPStatus
		}
		return err
	}
	err := serveDevLocalApp(ctx, opts)
	return result, err
}

type devLocalPreviewFixResult struct {
	Preview              string `json:"preview"`
	BaselineDeploymentID string `json:"baseline_deployment_id"`
	BaselineCommitSHA    string `json:"baseline_commit_sha"`
	LocalCommitSHA       string `json:"local_commit_sha"`
	LocalDirty           bool   `json:"local_dirty"`
	Method               string `json:"method"`
	Path                 string `json:"path"`
	RecordedHTTPStatus   int    `json:"recorded_http_status"`
	LocalHTTPStatus      int    `json:"local_http_status,omitempty"`
	Status               string `json:"status"`
	Reason               string `json:"reason,omitempty"`
}

type devLocalPreviewFix struct {
	result  devLocalPreviewFixResult
	headers http.Header
	timeout time.Duration
}

func prepareDevLocalPreviewFix(plan previewrepro.DeploymentPlan, root, source, head string, env []string) (*devLocalPreviewFix, error) {
	status, err := runGitCmd(root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	baseline := plan.RecordedCheck
	fix := &devLocalPreviewFix{result: devLocalPreviewFixResult{
		Preview: plan.PreviewSlug, BaselineDeploymentID: plan.DeploymentID, BaselineCommitSHA: plan.CommitSHA,
		LocalCommitSHA: head, LocalDirty: status != "", Method: http.MethodGet, Path: baseline.Path,
		RecordedHTTPStatus: baseline.HTTPStatus, Status: "contract_changed",
	}}
	contractPath := filepath.Join(source, verifycontract.FileName)
	info, err := os.Lstat(contractPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		fix.result.Reason = "missing_contract"
		return fix, nil
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		fix.result.Reason = "invalid_contract"
		return fix, nil
	}
	file, err := openCustomerFile(contractPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, verifycontract.MaxContractBytes+1))
	if err != nil {
		return nil, err
	}
	contract, err := verifycontract.ParseYAML(raw)
	if err != nil {
		fix.result.Reason = "invalid_contract"
		return fix, nil
	}
	_, digest, err := contract.Canonical()
	if err != nil {
		fix.result.Reason = "invalid_contract"
		return fix, nil
	}
	if digest != baseline.ContractSHA256 || contract.PreviewResponseCheck != baseline.Name {
		fix.result.Reason = "different_contract"
		return fix, nil
	}
	for _, check := range contract.Checks {
		if check.Name == baseline.Name && check.HTTP != nil && check.HTTP.Path == baseline.Path {
			fix.headers, err = localPreviewFixHeaders(check.HTTP.Headers, env)
			if err != nil {
				return nil, err
			}
			fix.timeout = time.Duration(contract.Timeout()) * time.Second
			fix.result.Status = ""
			return fix, nil
		}
	}
	fix.result.Reason = "different_check"
	return fix, nil
}

func localPreviewFixHeaders(config map[string]string, env []string) (http.Header, error) {
	values := make(map[string]string)
	for _, assignment := range environWithout(env, tokenEnvVar, legacyTokenEnvVar) {
		if key, value, ok := strings.Cut(assignment, "="); ok {
			values[key] = value
		}
	}
	headers := make(http.Header, len(config))
	for name, value := range config {
		resolved, err := verifycontract.ExpandSecrets(value, values)
		if err != nil {
			var missing *verifycontract.MissingSecretError
			if errors.As(err, &missing) {
				return nil, fmt.Errorf("missing local check configuration %s. Supply a test value in the shell or with --env-file", missing.Name)
			}
			return nil, err
		}
		headers.Set(name, resolved)
	}
	return headers, nil
}

func (f *devLocalPreviewFix) check(ctx context.Context, address string) error {
	status, err := probeDevLocalPreview(ctx, address, f.result.Path, f.headers, f.timeout)
	if err != nil {
		return err
	}
	f.result.LocalHTTPStatus = status
	f.result.Status = verifycontract.StatusPassed
	if len(verifycontract.EvaluateHTTP(verifycontract.HTTPExpect{}, verifycontract.HTTPResponse{StatusCode: status})) != 0 {
		f.result.Status = verifycontract.StatusFailed
	}
	return nil
}

func (f *devLocalPreviewFix) printResult() int {
	result := f.result
	switch {
	case jsonOutput:
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	case result.Status == "contract_changed":
		_, _ = fmt.Fprintf(osStdout, "Local verification contract changed (%s). Use the recorded version of %s to check the fix.\n", result.Reason, verifycontract.FileName)
	default:
		_, _ = fmt.Fprintf(osStdout, "GET %s · recorded HTTP %d · local HTTP %d · %s\n", result.Path, result.RecordedHTTPStatus, result.LocalHTTPStatus, result.Status)
	}
	if result.Status == verifycontract.StatusPassed {
		return 0
	}
	return 1
}

func probeDevLocalPreview(ctx context.Context, address, path string, headers http.Header, timeout time.Duration) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+path, nil)
	if err != nil {
		return 0, err
	}
	if headers != nil {
		req.Header = headers
	}
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_ = response.Body.Close()
	return response.StatusCode, nil
}
