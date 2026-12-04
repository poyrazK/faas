package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const debugIncidentBundleName = "incident.json"
const debugIncidentResumedBaseline = "baseline.json"
const debugIncidentCapturePrefix = "capture-"
const debugIncidentVerificationPrefix = "verification-"

var errNoIncidentVerificationReports = errors.New("the incident directory has no verification reports for this bundle. Run debug verify with --incident-dir first")

type debugIncidentDirectory struct {
	path string
	root *os.Root
}

type debugIncidentCapture struct {
	name   string
	review debugBundleReview
}

type debugBundleOutput struct {
	path          string
	dir           *debugIncidentDirectory
	resumeScope   *debugCaptureScope
	resumeRetryAt *time.Time
	resumeBundle  []byte
	beforeCapture func() error
	apiBase       string
}

func newDebugBundleOutput(path, directory string) (debugBundleOutput, error) {
	if directory == "" {
		return debugBundleOutput{path: path}, nil
	}
	dir, err := openDebugIncidentDirectory(directory, true)
	if err != nil {
		return debugBundleOutput{}, err
	}
	if err := dir.checkNewBundle(); err != nil {
		_ = dir.root.Close()
		return debugBundleOutput{}, err
	}
	return debugBundleOutput{path: dir.bundlePath(), dir: dir}, nil
}

func (o debugBundleOutput) close() {
	if o.dir != nil {
		_ = o.dir.root.Close()
	}
}

func (o *debugBundleOutput) save(data []byte) error {
	if o.resumeScope != nil {
		capture, err := decodeDebugBundleReview(bytes.NewReader(data), o.path)
		if err != nil {
			return err
		}
		if capture.Verification.Ready {
			err := o.dir.writeArtifactIf(debugIncidentResumedBaseline, data, o.beforeCapture)
			if err == nil {
				o.path = filepath.Join(o.dir.path, debugIncidentResumedBaseline)
				return nil
			}
			if !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		name := debugIncidentArtifactName(debugIncidentCapturePrefix)
		o.path = filepath.Join(o.dir.path, name)
		return o.dir.writeArtifactIf(name, data, o.beforeCapture)
	}
	if o.dir != nil {
		return o.dir.writeArtifact(debugIncidentBundleName, data)
	}
	return writeDebugIncidentBundleFile(o.path, data)
}

func openDebugIncidentDirectory(path string, create bool) (*debugIncidentDirectory, error) {
	path = filepath.Clean(path)
	if create {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, err
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("use a private incident directory with owner-only permissions")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) || opened.Mode().Perm()&0o077 != 0 {
		_ = root.Close()
		return nil, errors.New("the incident directory changed while opening it")
	}
	return &debugIncidentDirectory{path: path, root: root}, nil
}

func (d *debugIncidentDirectory) openFile(name string) (*os.File, error) {
	return openDebugSavedFile(d.root, name)
}

func openDebugSavedFile(root *os.Root, name string) (*os.File, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("use a regular file at %q", filepath.Join(root.Name(), name))
	}
	return file, nil
}

func (d *debugIncidentDirectory) bundlePath() string {
	return filepath.Join(d.path, debugIncidentBundleName)
}

func (d *debugIncidentDirectory) readBundleReview(name string) (debugBundleReview, error) {
	file, err := d.openFile(name)
	if err != nil {
		return debugBundleReview{}, err
	}
	defer func() { _ = file.Close() }()
	return decodeDebugBundleReview(file, filepath.Join(d.path, name))
}

func (d *debugIncidentDirectory) checkNewBundle() error {
	if _, err := d.root.Lstat(debugIncidentBundleName); err == nil {
		return errors.New("the incident directory already has a bundle. Choose a new directory for a new capture")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	reports, err := d.reportNames()
	if err != nil {
		return err
	}
	if len(reports) > 0 {
		return errors.New("the directory has verification history. Restore its original bundle or choose a new directory")
	}
	return nil
}

func (d *debugIncidentDirectory) reportNames() ([]string, error) {
	return d.artifactNames(debugIncidentVerificationPrefix)
}

func (d *debugIncidentDirectory) readArtifact(name string) ([]byte, string, error) {
	data, err := d.readIncidentArtifact(name, debugIncidentArtifactLimit(name))
	return data, "", err
}

func (d *debugIncidentDirectory) artifactNames(prefix string) ([]string, error) {
	file, err := d.root.OpenFile(".", os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	entries, err := file.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var reports []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".json") {
			reports = append(reports, name)
		}
	}
	slices.Sort(reports)
	return reports, nil
}

func (d *debugIncidentDirectory) readReport(name string) (debugVerificationReport, error) {
	file, err := d.openFile(name)
	if err != nil {
		return debugVerificationReport{}, err
	}
	defer func() { _ = file.Close() }()
	report, err := decodeDebugVerificationReport(file)
	report.artifactName = name
	return report, err
}

func (d *debugIncidentDirectory) latestReport(digest string) (debugVerificationReport, error) {
	return d.verificationReport(digest, nil)
}

func (d *debugIncidentDirectory) verificationReport(digest string, pinned *debugVerificationReport) (debugVerificationReport, error) {
	var selected debugVerificationReport
	if pinned != nil {
		selected = *pinned
	}
	names, err := d.reportNames()
	if err != nil {
		return selected, err
	}
	// Read the newest filenames first to retain their precedence for ties
	// between distinct observations with the same check time.
	for _, name := range slices.Backward(names) {
		report, err := d.readReport(name)
		var savedDigest string
		if err == nil {
			savedDigest, err = report.bundleDigest()
		}
		if err != nil {
			// A validated pinned report can still be resumed if another
			// artifact cannot supply a retry time.
			if pinned != nil {
				continue
			}
			return selected, fmt.Errorf("read %q: %w", name, err)
		}
		if savedDigest != digest {
			continue
		}
		if pinned == nil && (selected.RecoveryVerification == nil || report.CheckedAt.After(selected.CheckedAt)) {
			selected = report
			continue
		}
		if report.RetryAt == nil || (selected.RetryAt != nil && !report.RetryAt.After(*selected.RetryAt)) {
			continue
		}
		sameObservation := report.CheckedAt.Equal(selected.CheckedAt) && report.Reason == selected.Reason
		newerPinnedCheck := pinned != nil && report.CheckedAt.After(selected.CheckedAt)
		if (!sameObservation && !newerPinnedCheck) || !selected.matchesVerificationRetry(report, newerPinnedCheck) {
			continue
		}
		if pinned == nil {
			selected = report
		} else {
			observation := *selected.RecoveryVerification
			observation.RetryAt = report.RetryAt
			selected.RecoveryVerification = &observation
		}
	}
	if selected.RecoveryVerification == nil {
		return selected, errNoIncidentVerificationReports
	}
	return selected, nil
}

func (d *debugIncidentDirectory) appendReport(report debugVerificationReport) (string, error) {
	return d.appendReportIf(report, nil)
}

func (d *debugIncidentDirectory) appendReportIf(report debugVerificationReport, guard func() error) (string, error) {
	name := debugIncidentArtifactName(debugIncidentVerificationPrefix)
	return filepath.Join(d.path, name), d.publishArtifact(guard, func() error {
		return writeDebugVerificationReportAt(d.root, name, report)
	})
}

func debugIncidentArtifactName(prefix string) string {
	return prefix + time.Now().UTC().Format("20060102T150405.000000000Z") + "-" + uuid.NewString() + ".json"
}

func (review debugBundleReview) canResumeCapture() bool {
	scope := review.captureScope
	return review.selection != nil && review.selection.RequestedSignal == "auto" && !review.Verification.Ready &&
		(review.WaitTimedOut || debugAutoCaptureWaitReason(review.selection) != "") &&
		scope.AppID != "" && (scope.Scope == api.DefaultEnvScope || scope.ProjectID != "" && scope.EnvironmentID != "")
}

func (d *debugIncidentDirectory) resumedBaseline(original debugBundleReview) (debugBundleReview, error) {
	return readDebugIncidentResumedBaseline(original, d.readBundleReview)
}

func readDebugIncidentResumedBaseline(original debugBundleReview, readBundle func(string) (debugBundleReview, error)) (debugBundleReview, error) {
	if !original.canResumeCapture() {
		return debugBundleReview{}, nil
	}
	baseline, err := readBundle(debugIncidentResumedBaseline)
	if errors.Is(err, os.ErrNotExist) {
		return debugBundleReview{}, nil
	}
	if err != nil {
		return debugBundleReview{}, err
	}
	if !baseline.Verification.Ready || baseline.captureScope != original.captureScope {
		return debugBundleReview{}, errors.New("the resumed baseline does not match the original incident scope or has unusable evidence")
	}
	return baseline, nil
}

func (d *debugIncidentDirectory) verificationBundleName() (string, error) {
	if _, err := d.root.Lstat(debugIncidentResumedBaseline); errors.Is(err, os.ErrNotExist) {
		return debugIncidentBundleName, nil
	} else if err != nil {
		return "", err
	}
	original, err := d.readBundleReview(debugIncidentBundleName)
	if err != nil {
		return "", err
	}
	baseline, err := d.resumedBaseline(original)
	if err != nil {
		return "", err
	}
	if baseline.Verification.Ready {
		return debugIncidentResumedBaseline, nil
	}
	return debugIncidentBundleName, nil
}

func (d *debugIncidentDirectory) captureHistory() ([]debugIncidentCapture, debugBundleReview, error) {
	return readDebugIncidentCaptureHistory(d.readBundleReview, func() ([]string, error) {
		return d.artifactNames(debugIncidentCapturePrefix)
	})
}

func readDebugIncidentCaptureHistory(readBundle func(string) (debugBundleReview, error), captureNames func() ([]string, error)) ([]debugIncidentCapture, debugBundleReview, error) {
	original, err := readBundle(debugIncidentBundleName)
	if err != nil {
		return nil, debugBundleReview{}, err
	}
	captures := []debugIncidentCapture{{name: debugIncidentBundleName, review: original}}
	if !original.canResumeCapture() {
		return captures, original, nil
	}
	names, err := captureNames()
	if err != nil {
		return nil, debugBundleReview{}, err
	}
	for _, name := range names {
		review, err := readBundle(name)
		if err != nil {
			return nil, debugBundleReview{}, fmt.Errorf("read %q: %w", name, err)
		}
		if review.captureScope != original.captureScope {
			return nil, debugBundleReview{}, fmt.Errorf("capture %q does not match the original incident scope", name)
		}
		captures = append(captures, debugIncidentCapture{name: name, review: review})
	}
	baseline, err := readDebugIncidentResumedBaseline(original, readBundle)
	if err != nil {
		return nil, debugBundleReview{}, err
	}
	if baseline.Verification.Ready {
		captures = append(captures, debugIncidentCapture{name: debugIncidentResumedBaseline, review: baseline})
	}
	slices.SortStableFunc(captures, func(a, b debugIncidentCapture) int {
		return a.review.CapturedAt.Compare(b.review.CapturedAt)
	})
	if baseline.Verification.Ready {
		return captures, baseline, nil
	}
	active := captures[len(captures)-1].review
	if debugAutoCaptureWaitReason(active.selection) == "" {
		return captures, active, nil
	}
	// Overlapping resumes can save different retry times for the same observation.
	for i := len(captures) - 2; i >= 0 && captures[i].review.CapturedAt.Equal(active.CapturedAt); i-- {
		candidate := captures[i].review
		if debugAutoCaptureWaitReason(candidate.selection) != "" && candidate.selection.RetryAt != nil &&
			(active.selection.RetryAt == nil || candidate.selection.RetryAt.After(*active.selection.RetryAt)) {
			active = candidate
		}
	}
	return captures, active, nil
}

// Merge previews and incident artifact writers lock the same directory so a
// reviewed snapshot cannot change between validation and publication.
func (d *debugIncidentDirectory) lockArtifacts(mode int) (*os.File, error) {
	lock, err := d.root.OpenFile(".", os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(lock.Fd()), mode)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	return lock, nil
}

func (d *debugIncidentDirectory) writeArtifact(name string, data []byte) error {
	return d.writeArtifactIf(name, data, nil)
}

func (d *debugIncidentDirectory) writeArtifactIf(name string, data []byte, guard func() error) error {
	return d.publishArtifact(guard, func() error {
		return writeNewDebugArtifact(d.root, name, data)
	})
}

func (d *debugIncidentDirectory) publishArtifact(guard func() error, publish func() error) error {
	lock, err := d.lockArtifacts(syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if guard != nil {
		if err := guard(); err != nil {
			return err
		}
	}
	return publish()
}

func writeNewDebugArtifact(root *os.Root, name string, data []byte) error {
	temp, err := stageDebugArtifact(root, data)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(temp) }()
	// Both names are resolved within the same directory. Link publishes the
	// completed file and leaves an existing bundle or report intact.
	return root.Link(temp, name)
}

func stageDebugArtifact(root *os.Root, data []byte) (string, error) {
	temp := ".gregale-debug-" + uuid.NewString() + ".tmp"
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	ready := false
	defer func() {
		_ = file.Close()
		if !ready {
			_ = root.Remove(temp)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return "", err
	}
	if err := file.Sync(); err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	ready = true
	return temp, nil
}
