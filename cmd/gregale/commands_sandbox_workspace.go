package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func cmdSandboxSessionWorkspace(args []string) int {
	const usage = "usage: gregale sandbox session workspace <baseline|plan|apply|undo> <id> [--retain-text] [--file PATH] [--out PATH] [--plan PATH] [--require-undo] [--receipt PATH] [--dry-run] [--idempotency-key KEY] [--wait-services [--timeout DURATION] [--rollback-on-failure]]"
	if len(args) < 2 {
		PrintUsage(os.Stderr, usage, "sandbox-sessions")
		return 1
	}
	op := args[0]
	fs := newFlagSet("sandbox session workspace "+op, flag.ContinueOnError)
	var base api.SandboxWorkspaceBaselineRequest
	var plan api.SandboxWorkspacePlanRequest
	var apply api.SandboxWorkspaceApplyRequest
	var undo api.SandboxWorkspaceUndoRequest
	var file, key, planPath, output string
	var preview, requireUndo, waitServices, rollback bool
	var timeout time.Duration
	switch op {
	case "baseline":
		fs.StringVar(&base.Path, "path", "", "workspace directory to capture")
		fs.BoolVar(&base.RetainText, "retain-text", false, "keep small text files in guest memory for undo")
		fs.Func("exclude-dir", "directory name to skip (repeatable)", func(name string) error {
			base.ExcludeDirs = append(base.ExcludeDirs, name)
			return nil
		})
	case "plan", "apply":
		fs.StringVar(&file, "file", "", "YAML or JSON edits")
		fs.BoolVar(&requireUndo, "require-undo", false, "require retained originals for every file")
		if op == "plan" {
			fs.StringVar(&output, "out", "", "write the plan to a new private JSON file")
		} else {
			fs.BoolVar(&rollback, "rollback-on-failure", false, "restore retained files after a confirmed service startup failure")
			fs.Func("plan", "saved JSON plan", func(path string) error {
				if path == "" || planPath != "" {
					return errors.New("provide one plan path")
				}
				planPath = path
				return nil
			})
		}
	case "undo":
		fs.StringVar(&file, "receipt", "", "JSON receipt from workspace apply")
	default:
		PrintUsage(os.Stderr, usage, "sandbox-sessions")
		return 1
	}
	if op == "apply" || op == "undo" {
		fs.BoolVar(&preview, "dry-run", false, "preview without writing")
		fs.StringVar(&key, "idempotency-key", "", "replay a guarded write")
		fs.BoolVar(&waitServices, "wait-services", false, "wait for matching service restarts")
		fs.DurationVar(&timeout, "timeout", 30*time.Second, "maximum wait for all services")
	}
	flags, pos := splitArgsForFlags(args[1:], "dry-run", "retain-text", "require-undo", "wait-services", "rollback-on-failure")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || (op != "baseline" && file == "") || (op == "plan" && output == "" && !jsonOutput) {
		PrintUsage(os.Stderr, usage, "sandbox-sessions")
		return 1
	}
	var usedTimeout bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			usedTimeout = true
		}
	})
	if usedTimeout && (!waitServices || timeout < time.Millisecond || timeout%time.Millisecond != 0 || timeout.Milliseconds() > api.SandboxWorkspaceMaxWaitMillis) {
		return printErr("Invalid workspace timeout", errors.New("use --timeout with --wait-services and specify 1ms to 60s in whole milliseconds"))
	}
	id, err := uuid.Parse(pos[0])
	if err != nil {
		return printErr("Invalid sandbox session ID", err)
	}
	var req interface{ Validate() *api.Problem }
	switch op {
	case "baseline":
		req = base
	case "plan":
		if err := readSandboxDocument(file, api.SandboxWorkspaceApplyRequestBytes, &plan); err != nil {
			return printErr("Invalid workspace edits", err)
		}
		plan.RequireUndo = plan.RequireUndo || requireUndo
		req = plan
	case "apply":
		if err := readSandboxDocument(file, api.SandboxWorkspaceApplyRequestBytes, &apply); err != nil {
			return printErr("Invalid workspace edits", err)
		}
		apply.DryRun = apply.DryRun || preview
		apply.RollbackOnFailure = apply.RollbackOnFailure || rollback
		apply.RequireUndo = apply.RequireUndo || requireUndo || apply.RollbackOnFailure
		if waitServices && (usedTimeout || apply.WaitServicesMillis == 0) {
			apply.WaitServicesMillis = timeout.Milliseconds()
		}
		if apply.RollbackOnFailure && apply.WaitServicesMillis == 0 {
			return printErr("Invalid workspace apply", errors.New("--rollback-on-failure requires --wait-services"))
		}
		if key != "" {
			apply.IdempotencyKey = key
		}
		if planPath != "" {
			if apply.Plan != nil {
				return printErr("Invalid workspace plan", errors.New("supply the plan only once"))
			}
			apply.Plan, err = readWorkspacePlan(planPath)
			if err != nil {
				return printErr("Invalid workspace plan", err)
			}
		}
		if apply.Plan != nil && apply.Plan.SandboxID != id.String() {
			return printErr("Invalid workspace plan", errors.New("the plan belongs to a different sandbox"))
		}
		req = apply
	case "undo":
		data, err := readBoundedFile(file, api.SandboxWorkspaceMaxResponseBytes)
		if err != nil {
			return printErr("Could not read workspace receipt", err)
		}
		if !utf8.Valid(data) || sandboxproto.DecodeStrict(data, &undo.Receipt) != nil {
			return printErr("Invalid workspace receipt", errors.New("provide the JSON output of a successful workspace apply"))
		}
		undo.DryRun, undo.IdempotencyKey = preview, key
		if waitServices {
			undo.WaitServicesMillis = timeout.Milliseconds()
		}
		req = undo
	}
	if prob := req.Validate(); prob != nil {
		return printErr("Invalid workspace "+op, prob)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	session, err := openSandboxCommandSession(ctx, client, id.String())
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	var raw json.RawMessage
	if err := session.call(ctx, http.MethodPost, "/workspace:"+op, nil, req, &raw); err != nil {
		return printErr("Workspace "+op+" failed", err)
	}
	if op == "plan" {
		out, err := api.DecodeSandboxWorkspacePlan(raw, id.String(), plan)
		if err != nil {
			return printErr("Invalid workspace plan", err)
		}
		return printSandboxWorkspacePlan(out, output)
	}
	if op == "baseline" {
		out, err := api.DecodeSandboxWorkspaceBaseline(raw, base)
		if err != nil {
			return printErr("Invalid workspace baseline", err)
		}
		if jsonOutput {
			return writeJSONStdout(out)
		}
		if _, err := fmt.Fprintf(osStdout, "Workspace baseline %s  path=%s files=%d bytes=%d retained_files=%d retained_bytes=%d\n", out.BaselineID, terminalSafe(out.Path), out.Files, out.Bytes, out.RetainedFiles, out.RetainedBytes); err != nil {
			return jsonOut(err)
		}
		return 0
	}
	var out api.SandboxWorkspaceApplyResult
	if op == "undo" {
		out, err = api.DecodeSandboxWorkspaceUndo(raw, undo)
	} else {
		out, err = api.DecodeSandboxWorkspaceApply(raw, apply)
	}
	if err != nil {
		return printErr("Invalid workspace receipt", err)
	}
	return printSandboxWorkspaceBatch(op, out)
}

func readWorkspacePlan(path string) (*api.SandboxWorkspacePlan, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, api.SandboxWorkspacePlanMaxBytes+1))
	if err != nil {
		return nil, err
	}
	var plan api.SandboxWorkspacePlan
	if len(data) > api.SandboxWorkspacePlanMaxBytes || !utf8.Valid(data) || sandboxproto.DecodeStrict(data, &plan) != nil {
		return nil, errors.New("provide the JSON plan saved by workspace plan --out")
	}
	return &plan, nil
}

func printSandboxWorkspacePlan(out api.SandboxWorkspacePlanResult, path string) int {
	if out.Plan != nil && path != "" {
		if err := writeNewPrivateJSONFile(path, out.Plan); err != nil {
			return printErr("Could not save workspace plan", err)
		}
	}
	if jsonOutput {
		if err := writeJSON(out); err != nil {
			return jsonOut(err)
		}
		if !out.Success() {
			return 1
		}
		return 0
	}
	if code := printSandboxWorkspaceBatch("plan", out.SandboxWorkspaceApplyResult); code != 0 {
		return code
	}
	if _, err := fmt.Fprintf(osStdout, "Saved plan %s  expires_at=%s\n", terminalSafe(path), out.Plan.ExpiresAt); err != nil {
		return jsonOut(err)
	}
	return 0
}

func printSandboxWorkspaceBatch(op string, out api.SandboxWorkspaceApplyResult) int {
	if jsonOutput {
		if err := writeJSON(out); err != nil {
			return jsonOut(err)
		}
	} else {
		var b strings.Builder
		b.WriteString("Workspace ")
		if op == "undo" {
			b.WriteString("undo ")
		}
		b.WriteString(out.State)
		if out.Replayed {
			b.WriteString(" (replayed)")
		}
		b.WriteByte('\n')
		for _, item := range out.Items {
			fmt.Fprintf(&b, "%s\t%s", terminalSafe(item.Path), item.State)
			if item.Operation != "" {
				fmt.Fprintf(&b, " operation=%s", item.Operation)
				if item.To != "" {
					fmt.Fprintf(&b, " to=%s", terminalSafe(item.To))
				}
			}
			if item.Reason != "" {
				fmt.Fprintf(&b, " %s", item.Reason)
			}
			if item.Matches != 0 {
				fmt.Fprintf(&b, " matches=%d", item.Matches)
			}
			if item.BeforeSHA256 != "" {
				fmt.Fprintf(&b, " before_sha256=%s", item.BeforeSHA256)
			}
			if item.AfterSHA256 != "" {
				fmt.Fprintf(&b, " after_sha256=%s", item.AfterSHA256)
			}
			if item.PatchOmitted != "" {
				fmt.Fprintf(&b, " patch_omitted=%s", item.PatchOmitted)
			}
			b.WriteByte('\n')
			if item.Patch != "" {
				for _, line := range terminalSafeLines(strings.TrimSuffix(item.Patch, "\n")) {
					fmt.Fprintln(&b, line)
				}
			}
		}
		writeWorkspaceServices(&b, out.ServiceRestarts, out.ServiceVerification)
		if r := out.ServiceRollback; r != nil {
			fmt.Fprintf(&b, "Service rollback %s", r.State)
			if r.Reason != "" {
				fmt.Fprintf(&b, " reason=%s", r.Reason)
			}
			b.WriteByte('\n')
			for _, failed := range r.Failures {
				fmt.Fprintf(&b, "%s\t%s\n", terminalSafe(out.Items[failed.Index].Path), failed.Reason)
			}
			writeWorkspaceServices(&b, r.ServiceRestarts, r.ServiceVerification)
		}
		if _, err := fmt.Fprint(osStdout, b.String()); err != nil {
			return jsonOut(err)
		}
	}
	if !out.Success() {
		return 1
	}
	return 0
}

func writeWorkspaceServices(b *strings.Builder, notices []api.SandboxEditRestartNotice, verification *api.SandboxServiceVerification) {
	for _, service := range notices {
		fmt.Fprintf(b, "Service %s\trestart=%s", service.Name, service.State)
		if service.RestartID != "" {
			fmt.Fprintf(b, " restart_id=%s", service.RestartID)
		}
		if service.Reason != "" {
			fmt.Fprintf(b, " reason=%s", service.Reason)
		}
		b.WriteByte('\n')
	}
	if v := verification; v != nil {
		fmt.Fprintf(b, "Service verification %s\n", v.Outcome)
		for _, item := range v.Items {
			fmt.Fprintf(b, "%s\t%s", item.Name, item.State)
			if item.Replacement != "" {
				fmt.Fprintf(b, " replacement=%s", item.Replacement)
			}
			if item.Reason != "" {
				fmt.Fprintf(b, " reason=%s", item.Reason)
			}
			b.WriteByte('\n')
		}
	}
}
