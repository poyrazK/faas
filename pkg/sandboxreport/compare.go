package sandboxreport

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

type JobComparison struct {
	Before       ComparedJob      `json:"before"`
	After        ComparedJob      `json:"after"`
	SetupChanges []string         `json:"setup_changes"`
	JUnit        *JUnitComparison `json:"junit,omitempty"`
}

type ComparedJob struct {
	JobID           string              `json:"job_id"`
	State           string              `json:"state"`
	Source          JobSource           `json:"source"`
	Template        string              `json:"template,omitempty"`
	TemplateBuildID string              `json:"template_build_id,omitempty"`
	Network         *api.SandboxNetwork `json:"network,omitempty"`
	ExitCode        *int                `json:"exit_code,omitempty"`
	Signal          int                 `json:"signal,omitempty"`
	Failure         *JobFailure         `json:"failure,omitempty"`
	Phases          []JobPhase          `json:"phases,omitempty"`
}

type JobSource struct {
	Repository string `json:"repository,omitempty"`
	CommitSHA  string `json:"commit_sha,omitempty"`
	SnapshotID string `json:"snapshot_id,omitempty"`
}

type JobFailure struct {
	Phase string `json:"phase"`
	Code  string `json:"code"`
}

type JobPhase struct {
	Name       string `json:"name"`
	DurationMS *int64 `json:"duration_ms,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
}

// CompareJobs reads both authorized receipts before opening either report archive.
func CompareJobs(ctx context.Context, beforeID, afterID, junitPath string, getJob func(context.Context, string) (api.SandboxJob, error), readVerified VerifiedArchiveReader) (JobComparison, error) {
	if junitPath != "" {
		if err := ValidatePath(junitPath); err != nil {
			return JobComparison{}, err
		}
	}
	before, err := getJob(ctx, beforeID)
	if err != nil {
		return JobComparison{}, fmt.Errorf("read before job: %w", err)
	}
	after := before
	if beforeID != afterID {
		after, err = getJob(ctx, afterID)
		if err != nil {
			return JobComparison{}, fmt.Errorf("read after job: %w", err)
		}
	}
	result := JobComparison{
		Before: comparedJob(before), After: comparedJob(after),
		SetupChanges: []string{},
	}
	if result.Before.Source != result.After.Source {
		result.SetupChanges = append(result.SetupChanges, "source")
	}
	if before.Template != after.Template || before.TemplateBuildID != after.TemplateBuildID {
		result.SetupChanges = append(result.SetupChanges, "template")
	}
	if !sameNetwork(result.Before.Network, result.After.Network) {
		result.SetupChanges = append(result.SetupChanges, "network")
	}
	if junitPath != "" {
		result.JUnit, err = compareJUnit(ctx, before, after, junitPath, readVerified)
		if err != nil {
			return JobComparison{}, err
		}
	}
	return result, nil
}

func comparedJob(job api.SandboxJob) ComparedJob {
	view := ComparedJob{
		JobID: job.ID, State: job.State, Source: JobSource{Repository: job.Repository},
		Template: job.Template, TemplateBuildID: job.TemplateBuildID,
		ExitCode: job.ExitCode, Signal: job.Signal,
	}
	if job.Checkout != nil {
		view.Source.CommitSHA = job.Checkout.CommitSHA
	}
	if job.SourceSnapshot != nil {
		view.Source.SnapshotID = job.SourceSnapshot.ID
	}
	if job.Network != nil {
		network := *job.Network
		network.Allow = sortedDomains(network.Allow)
		network.Deny = sortedDomains(network.Deny)
		view.Network = &network
	}
	if job.Failure != nil {
		view.Failure = &JobFailure{Phase: job.Failure.Phase, Code: job.Failure.Code}
	}
	for _, phase := range job.Timeline {
		item := JobPhase{Name: phase.Name, Outcome: phase.Outcome}
		if !phase.StartedAt.IsZero() && phase.FinishedAt != nil && !phase.FinishedAt.Before(phase.StartedAt) {
			duration := phase.FinishedAt.Sub(phase.StartedAt).Milliseconds()
			item.DurationMS = &duration
		}
		view.Phases = append(view.Phases, item)
	}
	return view
}

func sortedDomains(domains []string) []string {
	sorted := slices.Clone(domains)
	slices.Sort(sorted)
	return slices.Compact(sorted)
}

func sameNetwork(before, after *api.SandboxNetwork) bool {
	if before == nil || after == nil {
		return before == after
	}
	return before.Mode == after.Mode && before.EgressProxy == after.EgressProxy &&
		slices.Equal(before.Allow, after.Allow) && slices.Equal(before.Deny, after.Deny) &&
		(len(before.RequestRules)+len(after.RequestRules) == 0 || reflect.DeepEqual(before.RequestRules, after.RequestRules))
}
