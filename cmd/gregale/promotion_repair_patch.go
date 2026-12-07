package main

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

func cmdPromotionPatch(app, attempt, patch, id, fixture string, propose, revalidate bool) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	slug, err := previewParentFilter(app)
	if err != nil || slug == "" {
		return printErr("Could not resolve the repair app", errors.New("pass --app or run from a linked checkout"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var result api.PromotionRepairPatchRun
	if revalidate {
		result, err = client.RevalidatePromotionRepairPatch(ctx, slug, attempt)
		if err != nil {
			return printErr("Could not revalidate the saved repair", err)
		}
	} else if id == "" {
		var data []byte
		if !propose {
			data, err = readRepairPatchFile(patch, api.PromotionRepairPatchMaxBytes)
			if err != nil {
				return printErr("Could not read the repair patch", err)
			}
		}
		var seed []byte
		if fixture != "" {
			seed, err = readRepairPatchFile(fixture, api.PromotionRepairFixtureMaxBytes)
			if err != nil {
				return printErr("Could not read the synthetic fixture", err)
			}
		}
		result, err = client.StartPromotionRepairPatch(ctx, slug, attempt, api.PromotionRepairPatchRequest{Patch: string(data), Propose: propose, Fixture: seed})
		if err != nil {
			return printErr("Could not start hosted repair validation", err)
		}
	} else {
		result, err = client.GetPromotionRepairPatch(ctx, slug, attempt, id)
		if err != nil {
			return printErr("Could not reopen hosted repair validation", err)
		}
	}
	if !api.ValidDeploymentAttemptID(result.ID) || result.PromotionAttempt != attempt || result.App != slug || id != "" && result.ID != id {
		return printErr("Could not verify the run identity", errors.New("the server returned a different repair validation"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	label := "Repair validation"
	if result.PassingCommit != "" {
		label = "Repair proposal"
	}
	PrintProgress(osStdout, "%s %s · %s", label, result.ID, safetext.Clean(result.Status))
	if revalidate {
		PrintProgress(osStdout, "Production base %s", safetext.Clean(result.BaseCommit))
	}
	if result.PassingCommit != "" {
		PrintProgress(osStdout, "Passing commit %s · deployment %s", result.PassingCommit, result.PassingDeploymentID)
	}
	if result.Status == "verified" {
		PrintProgress(osStdout, "GET %s · HTTP %d → %d · tested tree %s", safetext.Clean(result.Path), result.BaselineHTTP, result.FixedHTTP, result.TestedSourceTree)
		if result.PublicationExpiresAt != nil {
			PrintProgress(osStdout, "%s", configuredPreviewRepairCommand("gregale release submit-fix --app "+safetext.ShellSingleQuote(slug)+
				" --from-promotion "+attempt+" --patch-run "+result.ID))
			return 0
		}
	} else if result.FailureCode != "" {
		PrintProgress(osStdout, "Sandbox result %s", safetext.Clean(result.FailureCode))
	}
	PrintProgress(osStdout, "%s", configuredPreviewRepairCommand("gregale release repair --app "+safetext.ShellSingleQuote(slug)+
		" --from-promotion "+attempt+" --patch-run "+result.ID))
	return 0
}

func readRepairPatchFile(path string, limit int64) ([]byte, error) {
	f, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("the file exceeds the allowed size")
	}
	return data, nil
}
