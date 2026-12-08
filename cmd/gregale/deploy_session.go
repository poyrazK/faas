package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/onebox-faas/faas/pkg/api"
)

const deploySessionVersion = 1

// Save only recovery metadata and explicitly selected, non-secret settings.
// In particular, never save a deployment request, manifest or environment map.
type deploySessionRecord struct {
	PostgresChanges           *deployPostgresChangesStep         `json:"postgres_changes,omitempty"`
	Project                   *savedProjectDeploy                `json:"project,omitempty"`
	CronConfiguration         *api.DeploymentConfigurationStatus `json:"cron_configuration,omitempty"`
	UploadAcceptanceUncertain bool                               `json:"upload_acceptance_uncertain,omitempty"`
	CronJournal               *deployCronJournal                 `json:"cron_journal,omitempty"`
	PolicyJournal             *deployPolicyJournal               `json:"policy_journal,omitempty"`
	Version                   int                                `json:"version"`
	AttemptID                 string                             `json:"submission_attempt_id,omitempty"`
	ID                        string                             `json:"session_id"`
	Connection                string                             `json:"connection_sha256"`
	Intent                    string                             `json:"intent_sha256"`
	AppSlug                   string                             `json:"app_slug"`
	AppID                     string                             `json:"app_id,omitempty"`
	DeploymentID              string                             `json:"deployment_id,omitempty"`
	Outcome                   deploySubmissionOutcome            `json:"submission_outcome"`
	CreatedAt                 time.Time                          `json:"created_at"`
	WaitForRollout            bool                               `json:"wait_for_rollout,omitempty"`
	DarkDeploy                bool                               `json:"dark_deploy,omitempty"`
	SourceSHA256              string                             `json:"source_sha256,omitempty"`
	CommitSHA                 string                             `json:"commit_sha,omitempty"`
	Dirty                     bool                               `json:"dirty,omitempty"`
	SimpleAppPlan             *SimpleAppReceiptPlan              `json:"simple_app_plan,omitempty"`
	Upload                    *deploySessionUpload               `json:"upload,omitempty"`
	Settings                  []deploySettingsStep               `json:"settings,omitempty"`
}

type deploySessionUpload struct {
	ID        string `json:"id"`
	TotalSize int64  `json:"total_size"`
	ChunkSize int64  `json:"chunk_size"`
}

type savedDeploySession struct {
	record         deploySessionRecord
	path           string
	resuming       bool
	key            string
	resumeOverride string
	// warnings are this run's advisory notices for the receipt (for
	// example credential-looking files in a local-files upload). They are
	// not saved: a resume does not upload again.
	warnings []string
}

func (s *savedDeploySession) addWarning(warning string) {
	if warning != "" {
		s.warnings = append(s.warnings, warning)
	}
}

type deploySessionContextKey struct{}

func sessionFromContext(ctx context.Context) *savedDeploySession {
	session, _ := ctx.Value(deploySessionContextKey{}).(*savedDeploySession)
	return session
}

func deployConnection(c *Client) string {
	data, _ := json.Marshal([]string{c.BaseURL(), currentProfile(), c.Token()})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func deploySessionDir(c *Client) (string, error) {
	base, _, err := gregaleStateHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "gregale", "deploys", deployConnection(c)), nil
}

// preflightDeploySessionStorage proves the deploy-session directory is
// writable before a deploy changes anything remotely. The session was first
// written after the app was created, so a read-only state directory left a
// new app behind with "Could not save deploy session" and no word on whether
// to retry or pick another name (CLI journey 2026-11-05, #6625). When the
// default state directory is read-only (a coding agent's sandbox), the
// session goes to a temp directory instead and the deploy says where.
func preflightDeploySessionStorage(c *Client) error {
	_, fallbackFrom, err := gregaleStateHome()
	var dir string
	if err == nil {
		dir, err = deploySessionDir(c)
	}
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	if err == nil {
		var probe *os.File
		if probe, err = os.CreateTemp(dir, ".preflight-*"); err == nil {
			name := probe.Name()
			_ = probe.Close()
			_ = os.Remove(name)
		}
	}
	if err != nil {
		return fmt.Errorf("the local deploy-session directory is not writable (%w); nothing was created or deployed. Set XDG_STATE_HOME to a writable directory and run the command again", err)
	}
	if fallbackFrom != "" {
		PrintWarn(osStderr, "%s is not writable, so this deploy's session is kept in %s, which a reboot may clear. Set XDG_STATE_HOME to keep it elsewhere.", fallbackFrom, dir)
	}
	return nil
}

// appExistsNothingDeployed tells the customer what a failure after app
// creation left behind: the app exists, nothing was deployed, and the same
// command reuses the app rather than creating another.
func appExistsNothingDeployed(slug string, err error) error {
	return fmt.Errorf("%w; app %s exists but nothing was deployed. Fix the error and run the same command again: it reuses %s", err, slug, slug)
}

func validDeploySessionID(id string) bool {
	decoded, err := hex.DecodeString(id)
	return err == nil && len(decoded) == 16 && strings.ToLower(id) == id
}

func newSavedDeploySession(ctx context.Context, c *Client, slug, appID, sourceDir, intent string, prov *zeroConfigProvenance, rollout, dark bool) (*savedDeploySession, *flock.Flock, error) {
	if _, err := validateConfigAPIBase(c.BaseURL()); err != nil {
		return nil, nil, err
	}
	steps, err := prepareDeploySettings(ctx, c, slug, sourceDir)
	if err != nil {
		return nil, nil, err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, nil, err
	}
	dir, err := deploySessionDir(c)
	if err != nil {
		return nil, nil, err
	}
	intentDigest := sha256.Sum256([]byte(intent))
	s := &savedDeploySession{key: intent, record: deploySessionRecord{
		Version: deploySessionVersion, ID: hex.EncodeToString(random[:]),
		Connection: deployConnection(c), Intent: hex.EncodeToString(intentDigest[:]),
		AppSlug: slug, AppID: appID, Outcome: deploySubmissionUnknown,
		CreatedAt: time.Now().UTC(), Settings: steps, WaitForRollout: rollout, DarkDeploy: dark,
	}}
	s.record.AttemptID = s.record.ID
	if prov != nil {
		s.record.CommitSHA, s.record.Dirty = prov.SHA, prov.Dirty
	}
	s.path = filepath.Join(dir, s.record.ID+".json")
	lock, err := lockDeploySession(s.path)
	if err != nil {
		return nil, nil, err
	}
	if err := s.save(); err != nil {
		_ = lock.Close()
		return nil, nil, err
	}
	return s, lock, nil
}

func lockDeploySession(path string) (*flock.Flock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lock := flock.New(path+".lock", flock.SetPermissions(0o600))
	locked, err := lock.TryLock()
	if err != nil || !locked {
		_ = lock.Close()
		if err == nil {
			err = errors.New("another Gregale process is using this deploy session")
		}
		return nil, err
	}
	return lock, nil
}

func (s *savedDeploySession) save() error {
	return writePrivateDeployState(s.path, s.record)
}

func writePrivateDeployState(path string, record any) error {
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".deploy-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return api.SyncPrivateDeploymentSessionDirectory(dir)
}

func loadSavedDeploySession(c *Client, path string) (*savedDeploySession, error) {
	return loadDeploySessionForConnection(deployConnection(c), path)
}

func loadDeploySessionForConnection(connection, path string) (*savedDeploySession, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s := &savedDeploySession{path: path, resuming: true}
	if err := json.Unmarshal(data, &s.record); err != nil {
		return nil, fmt.Errorf("decode deploy session: %w", err)
	}
	r := s.record
	slugValid := api.ValidAppSlug(r.AppSlug)
	if r.Project != nil {
		slugValid = api.ValidProjectSlug(r.AppSlug)
	}
	if r.Version != deploySessionVersion || !validDeploySessionID(r.ID) || filepath.Base(path) != r.ID+".json" || r.Connection != connection || !slugValid || r.CreatedAt.IsZero() {
		return nil, errors.New("deploy session has an unsupported format or a different connection")
	}
	if r.AttemptID != "" && !api.ValidDeploymentAttemptID(r.AttemptID) {
		return nil, errors.New("deploy session has an invalid submission attempt ID")
	}
	if r.Outcome != deploySubmissionAccepted && r.Outcome != deploySubmissionRejected && r.Outcome != deploySubmissionUnknown {
		return nil, errors.New("deploy session has an invalid submission outcome")
	}
	if r.Project != nil {
		if err := validateSavedProjectDeploy(r); err != nil {
			return nil, err
		}
		return s, nil
	}
	if step := r.PostgresChanges; step != nil && step.Desired != nil {
		if err := step.Desired.Validate(); err != nil || step.Desired.RestoreSourceID != "" {
			return nil, errors.New("deploy session has an invalid Postgres Changes declaration")
		}
	}
	for _, step := range r.Settings {
		if err := validateDeploySettingsStep(step); err != nil {
			return nil, err
		}
	}
	if err := validateCronJournal(r); err != nil {
		return nil, err
	}
	if err := validatePolicyJournal(r); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *savedDeploySession) submitted(dep api.DeploymentResponse, err error) error {
	s.record.Outcome = submissionOutcome(dep, err)
	if dep.ID != "" && s.record.PolicyJournal != nil {
		s.record.PolicyJournal.Phase = deployPoliciesSubmissionStarted
	}
	if dep.ID != "" {
		s.record.DeploymentID = dep.ID
	}
	if dep.AppID != "" {
		if s.record.AppID != "" && s.record.AppID != dep.AppID {
			return errors.New("accepted deployment returned a different app identity")
		}
		s.record.AppID = dep.AppID
	}
	return s.save()
}

func saveSessionUpload(ctx context.Context, c *Client, state resumableUploadState) error {
	s := sessionFromContext(ctx)
	if s == nil {
		return nil
	}
	if state.CommitAttempted && s.record.PolicyJournal != nil {
		s.record.PolicyJournal.Phase = deployPoliciesSubmissionStarted
	}
	s.record.Upload = &deploySessionUpload{ID: state.UploadID, TotalSize: state.TotalSize, ChunkSize: state.ChunkSize}
	s.record.SourceSHA256 = state.ArchiveSHA256
	if j := s.record.CronJournal; j != nil && j.Managed && j.Deferred {
		s.record.UploadAcceptanceUncertain = true
	}
	if err := s.save(); err != nil {
		return err
	}
	if j := s.record.CronJournal; j != nil && j.Managed && j.Deferred {
		request := j.Intent
		request.Operation = "track_upload"
		request.UploadID = state.UploadID
		_, err := c.ApplyDeploymentCronStaging(ctx, s.record.AppSlug, request)
		return err
	}
	return nil
}

func (s *savedDeploySession) resumeCommand() string {
	return s.resumeCommandWithTimeout(0)
}

func (s *savedDeploySession) resumeCommandWithTimeout(timeout time.Duration) string {
	command := deployRecoveryCLI() + " release resume " + s.record.ID
	if seconds := int(timeout / time.Second); seconds > 0 && seconds != defaultDeployWaitTimeoutSeconds {
		command = fmt.Sprintf("%s --timeout %d", command, seconds)
	}
	return command
}

func (s *savedDeploySession) recovery(stage string) *deployRecovery {
	return s.recoveryWithTimeout(stage, 0)
}

// Keep the same wait budget when the caller resumes. Zero means the default.
func (s *savedDeploySession) recoveryWithTimeout(stage string, timeout time.Duration) *deployRecovery {
	r := newDeployRecovery(stage, s.record.AppSlug, s.record.DeploymentID, s.key, timeout, s.record.WaitForRollout)
	r.SessionID, r.SubmissionOutcome = s.record.ID, s.record.Outcome
	r.Configuration = s.record.CronConfiguration
	r.setResumeCommand(s.resumeCommandWithTimeout(timeout))
	r.Hint = "The server continues processing an accepted deployment. Resume this saved deploy to reconnect and complete its pending settings. Resume does not submit another deployment."
	if s.record.Outcome == deploySubmissionUnknown {
		r.Hint = "Acceptance remains uncertain. Resume checks the saved submission or upload receipt without submitting another build; inspect deployment history if acceptance cannot be confirmed."
	}
	if s.record.Outcome == deploySubmissionRejected {
		// Resume refuses a rejected submission, so offering its command
		// contradicted this hint (Hunt 14 H14-10).
		r.setResumeCommand("")
		r.Hint = "Submission stopped before acceptance. Correct the error and rerun the original deploy."
	}
	if s.shouldCleanPolicies() && s.hasStagedSettingsToRestore() {
		r.setResumeCommand(s.resumeCommandWithTimeout(timeout))
		r.Hint = "No deployment needs to be submitted to recover this attempt. Resume the saved deploy to finish saved deployment settings cleanup; concurrent edits are preserved."
	}
	if s.resumeOverride != "" && !s.shouldCleanPolicies() && s.record.Outcome != deploySubmissionRejected {
		r.setResumeCommand(s.resumeOverride)
	}
	return r
}

type deployRecoveryConflict string

func (e deployRecoveryConflict) Error() string { return string(e) }

func (s *savedDeploySession) recoveryForError(stage string, timeout time.Duration, err error) *deployRecovery {
	r := s.recoveryWithTimeout(stage, timeout)
	var conflict deployRecoveryConflict
	var remote *APIError
	blocked := errors.As(err, &conflict)
	if errors.As(err, &remote) {
		switch remote.Problem.Code {
		case api.CodeDeploySettingsConflict, api.CodeDeploymentCronConflict, api.CodeDeploymentStagingConflict:
			blocked = true
		}
	}
	if blocked {
		r.InspectCommand = deployRecoveryCLI() + " app get " + recoveryArgument(s.record.AppSlug)
		r.setResumeCommand("")
		r.Hint = "Recovery stopped because the saved deployment or app state no longer matches. Inspect the current app before taking further action."
	}
	return r
}

// hasStagedSettingsToRestore reports whether a stopped deploy staged policies
// or crons that resume would restore. A frozen deploy of an app without
// gregale.yaml said it had settings cleanup to finish (Hunt 12 H12-31).
func (s *savedDeploySession) hasStagedSettingsToRestore() bool {
	if j := s.record.PolicyJournal; j != nil && !j.Cleaned && len(j.Intent.Desired) > 0 {
		return true
	}
	j := s.record.CronJournal
	return j != nil && j.Managed && !j.Cleaned
}

func (s *savedDeploySession) failure(title, stage string, err error) int {
	return printErr(title, &deployRecoveryError{err: err, recovery: s.recoveryForError(stage, 0, err)})
}

func (s *savedDeploySession) decorate(receipt *DeployReceipt) {
	receipt.SessionID = s.record.ID
	receipt.Warnings = append([]string(nil), s.warnings...)
	if receipt.SimpleAppPlan == nil {
		receipt.SimpleAppPlan = s.record.SimpleAppPlan
	}
	receipt.ConfigurationComplete = new(bool)
	*receipt.ConfigurationComplete = true
	if s.record.CronConfiguration != nil {
		receipt.Configuration = s.record.CronConfiguration
	}
	if receipt.Configuration != nil {
		*receipt.ConfigurationComplete = receipt.Configuration.Complete
	}
	if j := s.record.CronJournal; j != nil && j.Managed && j.Deferred {
		receipt.CronActivation = j.Status
		if j.Status != "activated" {
			*receipt.ConfigurationComplete = false
		}
	}
	if s.record.PostgresChanges.pending() {
		*receipt.ConfigurationComplete = false
	}
	for _, step := range s.record.Settings {
		if !step.Done {
			*receipt.ConfigurationComplete = false
		}
	}
	receipt.ResumeCommand = s.resumeCommand()
	if receipt.Recovery != nil {
		receipt.Recovery.SessionID = s.record.ID
		receipt.ResumeCommand = receipt.Recovery.ResumeCommand
	}
}

func sessionDeployReceipt(ctx context.Context, receipt *DeployReceipt) *DeployReceipt {
	if s := sessionFromContext(ctx); s != nil {
		s.decorate(receipt)
	}
	return receipt
}

func printSessionWaitRecovery(ctx context.Context, err error, dep api.DeploymentResponse, slug, stage string, timeout time.Duration, rollout bool, exit int) int {
	if s := sessionFromContext(ctx); s != nil {
		return printErr(fmt.Sprintf("Deployment %s stopped during %s", dep.ID, stage), &deployRecoveryError{err: err, recovery: s.recoveryWithTimeout(stage, timeout), exit: exit})
	}
	return printDeploymentWaitRecovery(err, dep, slug, stage, timeout, rollout, exit)
}
