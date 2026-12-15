package postgresrehearsal

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestWriterGateRequiresExactMigrationEvidence(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const root = "apps/orders"
	const file = root + "/migrations/003.sql"
	const primary = "3226f622-5923-4b47-b5f6-b1a645274070"
	smoke := &api.PostgresMigrationSmoke{Status: "passed"}

	for _, tc := range []struct {
		name, status, code string
		change             func(*api.PostgresMigrationPullRequest, *string)
	}{
		{"pass", "passed", WriterGatePassed, nil},
		{"no fixture", "blocked", "writer_cases_not_configured", func(r *api.PostgresMigrationPullRequest, _ *string) {
			r.WriterCompatibility.Status, r.WriterCompatibility.Code = "not_configured", "writer_cases_not_configured"
		}},
		{"old server", "insufficient_evidence", "writer_rehearsal_unavailable", func(r *api.PostgresMigrationPullRequest, _ *string) {
			r.WriterCompatibility = nil
		}},
		{"wrong file", "blocked", "writer_migration_mismatch", func(_ *api.PostgresMigrationPullRequest, file *string) {
			*file = root + "/migrations/004.sql"
		}},
		{"queued after smoke", "pending", "writer_rehearsal_queued", func(r *api.PostgresMigrationPullRequest, _ *string) {
			r.WriterCompatibility.Status, r.WriterCompatibility.Code = "pending", "writer_rehearsal_queued"
			r.WriterCompatibility.Cases = nil
		}},
		{"expired writer", "expired", "writer_rehearsal_expired", func(r *api.PostgresMigrationPullRequest, _ *string) {
			r.WriterCompatibility.Status, r.WriterCompatibility.Code = "incomplete", "writer_rehearsal_expired"
		}},
		{"different writer run", "insufficient_evidence", "writer_rehearsal_evidence_invalid", func(r *api.PostgresMigrationPullRequest, _ *string) {
			r.WriterCompatibility.RunID = r.Run.RunID
		}},
		{"wrong major", "insufficient_evidence", "writer_rehearsal_evidence_invalid", func(r *api.PostgresMigrationPullRequest, _ *string) {
			r.WriterCompatibility.PostgresMajor++
		}},
		{"missing case evidence", "insufficient_evidence", "writer_rehearsal_evidence_invalid", func(r *api.PostgresMigrationPullRequest, _ *string) {
			r.WriterCompatibility.Cases = nil
		}},
		{"empty write", "insufficient_evidence", "writer_rehearsal_evidence_invalid", func(r *api.PostgresMigrationPullRequest, _ *string) {
			r.WriterCompatibility.Cases[0].RowsAffected = 0
		}},
		{"failed assertion", "failed", "writer_cases_failed", func(r *api.PostgresMigrationPullRequest, _ *string) {
			e := r.WriterCompatibility
			e.Status, e.Code = "failed", "writer_cases_failed"
			e.Cases[0].Status, e.Cases[0].Code, e.Cases[0].Check = "failed", "writer_parity_mismatch", "parity"
			e.Cases[0].VerifyArgs = []string{"unverified-command"}
		}},
		{"stale pair", "stale", "commit_pair_changed", func(r *api.PostgresMigrationPullRequest, _ *string) {
			r.BaseSHA = strings.Repeat("c", 40)
			r.Run.BaseSHA = r.BaseSHA
		}},
		{"failed primary", "failed", "runtime_incompatible", func(r *api.PostgresMigrationPullRequest, _ *string) {
			r.Status, r.Code = "failed", "runtime_incompatible"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := api.PostgresMigrationPullRequest{
				App: "orders", PR: 42, AppRoot: root, BaseSHA: base, HeadSHA: head, Status: "passed",
				Run: &api.PostgresMigrationRehearsal{RunID: primary, BaseSHA: base, HeadSHA: head,
					Status: "passed", Step: "complete", BaseSmoke: smoke, HeadSmoke: smoke, TestedPostgresMajor: 16},
				WriterCompatibility: &api.PostgresMigrationWriterCompatibility{
					Status: "passed", Code: WriterGatePassed, Path: file, FixturePath: root + "/rehearsal/writers/003.json",
					RunID: WriterRehearsalID(primary), PostgresMajor: 16,
					Cases: []api.PostgresMigrationWriterCase{{PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
						Name: "checkout", Status: "passed", Code: "writer_case_passed", RowsAffected: 1,
					}}},
				},
			}
			requested := file
			if tc.change != nil {
				tc.change(&r, &requested)
			}
			smokeVerdict := AssessPullRequest(r, base, head)
			got := smokeVerdict.RequireWriterCompatibility(requested)
			if got.Readiness.Status != tc.status || got.Readiness.Code != tc.code || got.Readiness.Passed != (tc.status == "passed") {
				t.Fatalf("unexpected gate verdict: %+v", got.Readiness)
			}
			if tc.code == "writer_cases_failed" {
				args := got.WriterCompatibility.Cases[0].VerifyArgs
				if !slices.Contains(args, base) || !slices.Contains(args, head) || !slices.Contains(args, file) || !slices.Contains(args, "--writer-case") ||
					!slices.Equal(r.WriterCompatibility.Cases[0].VerifyArgs, []string{"unverified-command"}) {
					t.Fatalf("rerun commands=%q evidence changed=%q", args, r.WriterCompatibility.Cases[0].VerifyArgs)
				}
			}
			if tc.status == "stale" && got.WriterCompatibility != nil {
				t.Fatalf("exposed stale advisory: %+v", got.WriterCompatibility)
			}
			if tc.code == WriterGatePassed {
				budget := api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficLockTimeout)
				smokeVerdict.TrafficBudget = &budget
				both := smokeVerdict.RequireTrafficBudget().RequireWriterCompatibility(requested)
				if both.Readiness.Passed || both.Readiness.Code != api.PostgresMigrationTrafficLockTimeout {
					t.Fatalf("writer pass masked required traffic failure: %+v", both.Readiness)
				}
			}
		})
	}
}
