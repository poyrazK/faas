package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
)

const MaxPromotionPostgresWriterEvidenceBytes = 2048

const (
	CodePromotionPostgresWriterNeedsReview    = "promotion_postgres_writer_needs_review"
	CodePromotionPostgresWriterUnavailable    = "promotion_postgres_writer_unavailable"
	CodePromotionPostgresWriterAccessRequired = "promotion_postgres_writer_access_required"
)

// ProjectPromotionPostgresWriterSelection selects a tracked rehearsal and lets
// the preview resolve its expected commits from the two current releases.
type ProjectPromotionPostgresWriterSelection struct {
	App       string `json:"app"`
	PR        int64  `json:"pr"`
	Migration string `json:"migration"`
}

func (s ProjectPromotionPostgresWriterSelection) Valid() bool {
	return ValidAppSlug(s.App) && s.PR > 0 && ValidPostgresWriterMigrationPath(s.Migration)
}

// ProjectPromotionPostgresWriterEvidence selects one retained PR rehearsal.
// The commits identify the releases to compare, never a caller-supplied result.
type ProjectPromotionPostgresWriterEvidence struct {
	SchemaVersion int    `json:"schema_version"`
	App           string `json:"app"`
	PR            int64  `json:"pr"`
	Migration     string `json:"migration"`
	BaseSHA       string `json:"base_sha"`
	HeadSHA       string `json:"head_sha"`
}

func (e ProjectPromotionPostgresWriterEvidence) Valid() bool {
	return e.SchemaVersion == 1 && e.Selection().Valid() && ValidPromotionWriterCommit(e.BaseSHA) &&
		ValidPromotionWriterCommit(e.HeadSHA) && e.BaseSHA != e.HeadSHA
}

func (e ProjectPromotionPostgresWriterEvidence) Selection() ProjectPromotionPostgresWriterSelection {
	return ProjectPromotionPostgresWriterSelection{App: e.App, PR: e.PR, Migration: e.Migration}
}

func ValidPostgresWriterMigrationPath(file string) bool {
	return ValidPostgresMigrationLockRiskPath(file) && path.Base(path.Dir(file)) == "migrations" &&
		!strings.ContainsAny(file, "\u2028\u2029")
}

func ValidPromotionWriterCommit(value string) bool {
	if len(value) != 40 || value != strings.ToLower(value) || value == strings.Repeat("0", 40) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

type ProjectPromotionPostgresWriterRelease struct {
	ReleaseSetID string `json:"release_set_id,omitempty"`
	DeploymentID string `json:"deployment_id"`
	CommitSHA    string `json:"commit_sha,omitempty"`
}

// ProjectPromotionPostgresWriterPreflight is the verdict exposed to a
// qualification credential. Detailed evidence requires PostgreSQL read access.
type ProjectPromotionPostgresWriterPreflight struct {
	QualificationID string                                 `json:"qualification_id"`
	ManifestSHA256  string                                 `json:"manifest_sha256"`
	ReviewedBaseSHA string                                 `json:"reviewed_base_sha"`
	Status          string                                 `json:"status"`
	Code            string                                 `json:"code"`
	NextStep        string                                 `json:"next_step"`
	Retryable       bool                                   `json:"retryable"`
	Source          *ProjectPromotionPostgresWriterRelease `json:"source,omitempty"`
	Destination     *ProjectPromotionPostgresWriterRelease `json:"destination,omitempty"`
}

func ValidPromotionWriterQualificationID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

// ProjectPromotionPostgresWriterGate describes a read-only comparison against
// the selected releases and retained evidence.
type ProjectPromotionPostgresWriterGate struct {
	EnforcedAtPromotion bool                                   `json:"enforced_at_promotion,omitempty"`
	Evidence            ProjectPromotionPostgresWriterEvidence `json:"evidence"`
	Status              string                                 `json:"status"`
	Code                string                                 `json:"code"`
	NextStep            string                                 `json:"next_step"`
	Source              *ProjectPromotionPostgresWriterRelease `json:"source,omitempty"`
	Destination         *ProjectPromotionPostgresWriterRelease `json:"destination,omitempty"`
	RehearsalBaseSHA    string                                 `json:"rehearsal_base_sha,omitempty"`
	RehearsalHeadSHA    string                                 `json:"rehearsal_head_sha,omitempty"`
	WriterRunID         string                                 `json:"writer_run_id,omitempty"`
	Cases               []PostgresMigrationWriterCase          `json:"cases,omitempty"`
}

// Matches verifies a reported pass against the request and both selected
// deployment IDs. Clients use it to fail closed on older preview servers.
func (g *ProjectPromotionPostgresWriterGate) Matches(e ProjectPromotionPostgresWriterEvidence) bool {
	if g == nil || g.Evidence != e || !e.Valid() || g.Status != "passed" || g.Code != "writer_cases_passed" ||
		g.Source == nil || g.Destination == nil || g.Source.DeploymentID == "" || g.Destination.DeploymentID == "" ||
		g.Source.DeploymentID == g.Destination.DeploymentID || g.Source.CommitSHA != e.HeadSHA || g.Destination.CommitSHA != e.BaseSHA ||
		len(g.Cases) == 0 || len(g.Cases) > MaxPostgresMigrationWriterCases {
		return false
	}
	for _, item := range g.Cases {
		if !ValidPostgresMigrationWorkloadName(item.Name) || item.Status != "passed" || item.Code != "writer_case_passed" || item.RowsAffected < 1 {
			return false
		}
	}
	id, err := uuid.Parse(g.WriterRunID)
	return err == nil && id != uuid.Nil && id.String() == g.WriterRunID
}

func (e ProjectPromotionPostgresWriterEvidence) Fingerprint() string {
	raw, _ := json.Marshal(e)
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

type ProjectPromotionPostgresWriterObservation struct {
	CheckedAt time.Time                          `json:"checked_at"`
	Verdict   ProjectPromotionPostgresWriterGate `json:"verdict"`
}

type ProjectPromotionPostgresWriterReceipt struct {
	Admission ProjectPromotionPostgresWriterObservation  `json:"admission"`
	Dispatch  *ProjectPromotionPostgresWriterObservation `json:"dispatch,omitempty"`
}

// Retryable reports evidence that may become available without reviewing a new plan.
func (g ProjectPromotionPostgresWriterGate) Retryable() bool {
	return g.Status == "pending" || g.Code == "postgres_writer_evidence_unavailable" ||
		g.Code == "writer_rehearsal_unavailable" || g.Code == "rehearsal_database_unavailable"
}

func (g ProjectPromotionPostgresWriterGate) SamePassingRun(previous ProjectPromotionPostgresWriterGate) bool {
	return g.Matches(previous.Evidence) && previous.Matches(previous.Evidence) && g.WriterRunID == previous.WriterRunID &&
		*g.Source == *previous.Source && *g.Destination == *previous.Destination
}
