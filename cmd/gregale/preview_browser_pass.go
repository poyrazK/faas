package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const browserRepairPassFilename = "browser-pass.json"

type browserRepairPass struct {
	CheckID      string `json:"failed_browser_check_id"`
	SpecSHA256   string `json:"spec_sha256"`
	Workload     string `json:"repair_app"`
	DeploymentID string `json:"baseline_deployment_id"`
	SourceTree   string `json:"tested_source_tree"`
}

func (w browserRepairWorkspace) repairWorkload() api.PreviewReproductionPlan {
	for _, workload := range w.Workloads {
		if workload.ParentApp == w.RepairApp {
			return workload
		}
	}
	return api.PreviewReproductionPlan{}
}

func readBrowserRepairPass(path string, workspace browserRepairWorkspace) (browserRepairPass, error) {
	var pass browserRepairPass
	raw, err := os.ReadFile(filepath.Join(path, browserRepairPassFilename))
	if errors.Is(err, os.ErrNotExist) {
		return pass, errors.New("run --check-fix successfully in this repair workspace before submitting the fix")
	}
	if err != nil {
		return pass, err
	}
	if err := json.Unmarshal(raw, &pass); err != nil {
		return pass, err
	}
	if pass.CheckID != workspace.Check.ID || pass.SpecSHA256 != workspace.Check.SpecSHA256 ||
		pass.Workload != workspace.RepairApp || pass.DeploymentID != workspace.repairWorkload().DeploymentID ||
		!api.ValidSourceConfigurationCommit(pass.SourceTree) {
		return pass, errors.New("the local pass does not match this repair workspace")
	}
	return pass, nil
}

// Use a temporary index and object directory. Git applies its usual
// ignore rules and content normalization without staging the user's files.
func localRepairSourceTree(ctx context.Context, root, envFile string) (string, error) {
	out, err := previewCheckoutGitCommand(ctx, root, "rev-parse", "--path-format=absolute", "--git-path", "objects").Output()
	if err != nil {
		return "", fmt.Errorf("locate the repair checkout objects: %w", err)
	}
	directory, err := os.MkdirTemp("", "gregale-repair-tree-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(directory) }()
	objects := filepath.Join(directory, "objects")
	if err := os.MkdirAll(filepath.Join(objects, "info"), 0700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(objects, "info", "alternates"), out, 0600); err != nil {
		return "", err
	}
	treeCommand := func(args ...string) ([]byte, error) {
		cmd := previewCheckoutGitCommand(ctx, root, append([]string{"-c", "core.splitIndex=false"}, args...)...)
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+filepath.Join(directory, "index"), "GIT_OBJECT_DIRECTORY="+objects)
		return cmd.Output()
	}
	if _, err := treeCommand("read-tree", "HEAD"); err != nil {
		return "", fmt.Errorf("read the repair checkout tree: %w", err)
	}
	args := []string{"add", "-A", "--", "."}
	if envFile != "" {
		relative, err := filepath.Rel(root, envFile)
		if err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			tracked, err := treeCommand("ls-files", "-z", "--", ":(top,literal)"+filepath.ToSlash(relative))
			if err != nil {
				return "", fmt.Errorf("check whether the test env file is tracked: %w", err)
			}
			if len(tracked) == 0 {
				args = append(args, ":(top,exclude,literal)"+filepath.ToSlash(relative))
			}
		}
	}
	if _, err := treeCommand(args...); err != nil {
		return "", fmt.Errorf("fingerprint the local repair source: %w", err)
	}
	out, err = treeCommand("write-tree")
	if err != nil {
		return "", fmt.Errorf("fingerprint the local repair tree: %w", err)
	}
	tree := strings.TrimSpace(string(out))
	if !api.ValidSourceConfigurationCommit(tree) {
		return "", errors.New("no source tree ID was returned by Git")
	}
	return tree, nil
}
