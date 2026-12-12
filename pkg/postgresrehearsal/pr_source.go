package postgresrehearsal

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	PRConfigPath       = ".gregale/postgres-rehearsal.json"
	PRLockProbePath    = ".gregale/postgres-lock-probe.json"
	PRTrafficPath      = ".gregale/postgres-migration-traffic.json"
	PRFixturePath      = "rehearsal/seed.sql"
	PRSmokePath        = "rehearsal/smoke.sql"
	PRMaxArchiveBytes  = 16 << 20
	prMaxExpandedBytes = 64 << 20
)

var (
	ErrPRSourceInvalid  = errors.New("invalid PostgreSQL rehearsal source")
	ErrPRHistoryChanged = errors.New("the candidate changed an applied SQL migration")
	ErrPRNoMigration    = errors.New("the candidate contains no new SQL migrations")
	ErrPRNotOptedIn     = errors.New("the base revision has no PostgreSQL rehearsal configuration")
	ErrPRPlanInvalid    = errors.New("invalid PostgreSQL rehearsal plan")
)

// PRFinding identifies the source input a developer can change.
type PRFinding struct {
	Code       string `json:"code"`
	Path       string `json:"path,omitempty"`
	Revision   string `json:"revision,omitempty"`
	NextAction string `json:"next_action"`
}

// PRInputError carries a finding locally and a stable error class to hosted
// rehearsals, which do not publish repository paths.
type PRInputError struct {
	PRFinding
	cause error
}

func (e *PRInputError) Error() string { return e.cause.Error() }
func (e *PRInputError) Unwrap() error { return e.cause }

func prInputError(cause error, code, revision, file, nextAction string) error {
	return &PRInputError{PRFinding: PRFinding{Code: code, Revision: revision, Path: file, NextAction: nextAction}, cause: cause}
}

type PRConfig struct {
	SourceDatabaseID string `json:"source_database_id"`
}

// ParsePRConfig accepts the same opt-in document in a checkout or an archive.
func ParsePRConfig(data []byte) (PRConfig, error) {
	var config PRConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&config) != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) || config.SourceDatabaseID == "" {
		return PRConfig{}, ErrPRSourceInvalid
	}
	return config, nil
}

type PRSource struct {
	Config                  *PRConfig
	LockProbe               bool
	Traffic                 *TrafficWorkload
	CandidateTraffic        PRTrafficPreview
	WriterFixtures          map[string]string
	WriterFixturesTruncated bool
	Migrations              map[string]string
	Fixture                 string
	Smoke                   string
	AppDirectoryFound       bool
}

// PRTrafficPreview carries candidate-side metadata without retaining SQL.
type PRTrafficPreview struct {
	Present bool
	Finding *PRFinding
}

// ReadPRSource reads just the SQL inputs and, on the base revision, the
// opt-in configuration from a source archive. It never extracts files.
func ReadPRSource(input io.Reader, appDirectory string, base bool) (PRSource, error) {
	return readPRSource(input, appDirectory, base, false)
}

// ReadPRSourceWithTrafficPreview also checks a candidate workload for diagnostics.
// Only the base revision can supply the rehearsal's Traffic workload.
func ReadPRSourceWithTrafficPreview(input io.Reader, appDirectory string, base bool) (PRSource, error) {
	return readPRSource(input, appDirectory, base, !base)
}

func readPRSource(input io.Reader, appDirectory string, base, previewCandidateTraffic bool) (PRSource, error) {
	revision := "head"
	if base {
		revision = "base"
	}
	appDirectory = strings.TrimSuffix(appDirectory, "/")
	if appDirectory == "." {
		appDirectory = ""
	}
	if appDirectory != "" && !validArchivePath(appDirectory) {
		return PRSource{}, prInputError(ErrPRSourceInvalid, "invalid_app_root", revision, "",
			"Use the app's repository-relative source directory, or '.' for the repository root.")
	}
	compressed, err := gzip.NewReader(input)
	if err != nil {
		return PRSource{}, ErrPRSourceInvalid
	}
	defer func() { _ = compressed.Close() }()
	expanded := &io.LimitedReader{R: compressed, N: prMaxExpandedBytes + 1}
	archive := tar.NewReader(expanded)
	source := PRSource{Migrations: make(map[string]string), AppDirectoryFound: appDirectory == ""}
	seen := make(map[string]bool)
	root := ""
	var remaining int64 = MaxPlanSQLBytes
	for {
		entry, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if expanded.N == 0 {
				return PRSource{}, prExpandedLimitError(revision)
			}
			return PRSource{}, ErrPRSourceInvalid
		}
		if entry.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if !validArchivePath(strings.TrimSuffix(entry.Name, "/")) {
			return PRSource{}, ErrPRSourceInvalid
		}
		archiveRoot, name, _ := strings.Cut(entry.Name, "/")
		if root == "" {
			root = archiveRoot
		}
		if archiveRoot != root {
			return PRSource{}, ErrPRSourceInvalid
		}
		if appDirectory != "" {
			if entry.Typeflag == tar.TypeDir && strings.TrimSuffix(name, "/") == appDirectory {
				source.AppDirectoryFound = true
			}
			var found bool
			name, found = strings.CutPrefix(name, appDirectory+"/")
			if !found {
				continue
			}
			source.AppDirectoryFound = true
		}
		if previewCandidateTraffic && (name == PRTrafficPath || name == PRTrafficPath+"/") {
			if err := source.CandidateTraffic.inspect(archive, entry); err != nil {
				return PRSource{}, err
			}
			continue
		}
		if previewCandidateTraffic && strings.HasPrefix(name, stagedWriterFixtureDir) {
			if err := source.readWriterFixture(archive, entry, name); err != nil {
				return PRSource{}, err
			}
			continue
		}
		migration, inMigrations := strings.CutPrefix(name, "migrations/")
		isMigration := inMigrations && !strings.Contains(migration, "/") && strings.HasSuffix(migration, ".sql")
		isBaseInput := base && (name == PRConfigPath || name == PRFixturePath || name == PRLockProbePath || name == PRTrafficPath)
		if !isMigration && name != PRSmokePath && !isBaseInput {
			continue
		}
		if seen[name] || entry.Typeflag != tar.TypeReg || entry.Size < 1 {
			return PRSource{}, prInputError(ErrPRSourceInvalid, "invalid_rehearsal_file", revision, name,
				"Commit one nonempty regular file at this path.")
		}
		if entry.Size > remaining {
			return PRSource{}, prInputError(ErrPRSourceInvalid, "rehearsal_source_too_large", revision, name,
				"Keep the rehearsal inputs for this revision within 256 KiB.")
		}
		seen[name] = true
		remaining -= entry.Size
		data, err := io.ReadAll(archive)
		if err != nil || int64(len(data)) != entry.Size {
			return PRSource{}, ErrPRSourceInvalid
		}
		switch name {
		case PRConfigPath:
			config, err := ParsePRConfig(data)
			if err != nil {
				return PRSource{}, prInputError(ErrPRSourceInvalid, "invalid_rehearsal_config", revision, name,
					"Use a JSON object containing only source_database_id with the managed database UUID.")
			}
			source.Config = &config
		case PRLockProbePath:
			var probe struct {
				Enabled *bool `json:"enabled"`
			}
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&probe) != nil || probe.Enabled == nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
				return PRSource{}, prInputError(ErrPRSourceInvalid, "invalid_lock_probe_config", revision, name,
					"Set enabled to true or false in the lock probe configuration.")
			}
			source.LockProbe = *probe.Enabled
		case PRTrafficPath:
			workload, err := ParseTrafficWorkload(data)
			if err != nil {
				return PRSource{}, &PRInputError{PRFinding: invalidTrafficWorkloadFinding(revision), cause: ErrPRSourceInvalid}
			}
			source.Traffic = &workload
		case PRFixturePath:
			source.Fixture = string(data)
		case PRSmokePath:
			source.Smoke = string(data)
		default:
			source.Migrations[migration] = string(data)
		}
	}
	if _, err := io.Copy(io.Discard, expanded); err != nil || root == "" {
		return PRSource{}, ErrPRSourceInvalid
	}
	if expanded.N == 0 {
		return PRSource{}, prExpandedLimitError(revision)
	}
	return source, nil
}

// Keep malformed optional fixtures separate from the ordinary SQL plan.
func (source *PRSource) readWriterFixture(archive *tar.Reader, entry *tar.Header, name string) error {
	name = strings.TrimSuffix(name, "/")
	filename := strings.TrimPrefix(name, stagedWriterFixtureDir)
	if filename == "" || strings.Contains(filename, "/") || !strings.HasSuffix(filename, ".json") ||
		!api.ValidPostgresMigrationLockRiskPath(strings.TrimSuffix(filename, ".json")+".sql") {
		return nil
	}
	if source.WriterFixtures == nil {
		source.WriterFixtures = make(map[string]string)
	}
	if _, duplicate := source.WriterFixtures[name]; duplicate {
		source.WriterFixtures[name] = ""
		return nil
	}
	if len(source.WriterFixtures) >= maxPlanMigrations {
		source.WriterFixturesTruncated = true
		return nil
	}
	source.WriterFixtures[name] = ""
	if entry.Typeflag != tar.TypeReg || entry.Size < 1 || entry.Size > MaxStagedWriterConfigBytes {
		return nil
	}
	raw, err := io.ReadAll(archive)
	if err != nil || int64(len(raw)) != entry.Size {
		return ErrPRSourceInvalid
	}
	source.WriterFixtures[name] = string(raw)
	return nil
}

func (p *PRTrafficPreview) inspect(archive *tar.Reader, entry *tar.Header) error {
	if p.Present || entry.Typeflag != tar.TypeReg || entry.Size < 1 {
		p.Present = true
		p.Finding = &PRFinding{Code: "invalid_rehearsal_file", Revision: "head", Path: PRTrafficPath,
			NextAction: "Commit one nonempty regular file at this path."}
		return nil
	}
	p.Present = true
	if entry.Size > MaxTrafficConfigBytes {
		finding := invalidTrafficWorkloadFinding("head")
		p.Finding = &finding
		return nil
	}
	data, err := io.ReadAll(archive)
	if err != nil || int64(len(data)) != entry.Size {
		return ErrPRSourceInvalid
	}
	if _, err := ParseTrafficWorkload(data); err != nil {
		finding := invalidTrafficWorkloadFinding("head")
		p.Finding = &finding
	}
	return nil
}

func invalidTrafficWorkloadFinding(revision string) PRFinding {
	return PRFinding{Code: InvalidTrafficWorkloadCode, Revision: revision, Path: PRTrafficPath,
		NextAction: api.PostgresMigrationTrafficSetupAction(api.PostgresMigrationTrafficSetupInvalid, InvalidTrafficWorkloadCode)}
}

func prExpandedLimitError(revision string) error {
	return prInputError(ErrPRSourceInvalid, "expanded_archive_too_large", revision, "",
		"Keep the expanded repository archive within 64 MiB.")
}

func validArchivePath(name string) bool {
	return name != "" && name != "." && !strings.HasPrefix(name, "/") && !strings.ContainsAny(name, "\\\x00") &&
		path.Clean(name) == name && name != ".." && !strings.HasPrefix(name, "../")
}

// PRMigrations preserves the deployed migration history and returns the two
// ordered SQL batches. A PR cannot silently replace an already applied file.
func PRMigrations(base, head PRSource) ([]string, []string, error) {
	baseNames, headNames, err := prMigrationNames(base, head)
	if err != nil {
		return nil, nil, err
	}
	return migrationSQL(base, baseNames), migrationSQL(head, headNames), nil
}

func prMigrationNames(base, head PRSource) ([]string, []string, error) {
	baseNames := slices.Sorted(maps.Keys(base.Migrations))
	for _, name := range baseNames {
		if sql, exists := head.Migrations[name]; !exists || sql != base.Migrations[name] {
			return nil, nil, prInputError(ErrPRHistoryChanged, "migration_history_changed", "head", path.Join("migrations", name),
				"Restore the base version of this migration and put the change in a new SQL file.")
		}
	}
	headNames := CandidateMigrationNames(base, head)
	if len(headNames) == 0 {
		return nil, nil, prInputError(ErrPRNoMigration, "no_new_migrations", "head", "migrations",
			"Only require a hosted rehearsal for changes that add a migration.")
	}
	switch {
	case len(baseNames) == 0:
		return nil, nil, prInputError(ErrPRSourceInvalid, "missing_base_migrations", "base", "migrations",
			"Commit at least one SQL migration for the deployed schema on the base branch.")
	case base.Fixture == "":
		return nil, nil, prInputError(ErrPRSourceInvalid, "missing_rehearsal_seed", "base", PRFixturePath,
			"Commit synthetic fixture SQL on the base branch.")
	case base.Smoke == "":
		return nil, nil, prInputError(ErrPRSourceInvalid, "missing_rehearsal_smoke", "base", PRSmokePath,
			"Commit a query on the base branch that returns one true boolean when the previous release is compatible.")
	case head.Smoke == "":
		return nil, nil, prInputError(ErrPRSourceInvalid, "missing_rehearsal_smoke", "head", PRSmokePath,
			"Commit a query on the candidate branch that returns one true boolean when the new release is compatible.")
	}
	return baseNames, headNames, nil
}

// CandidateMigrationNames returns new migration filenames in rehearsal order.
func CandidateMigrationNames(base, head PRSource) []string {
	names := make([]string, 0, len(head.Migrations))
	for name := range head.Migrations {
		if _, existed := base.Migrations[name]; !existed {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func migrationSQL(source PRSource, names []string) []string {
	sql := make([]string, 0, len(names))
	for _, name := range names {
		sql = append(sql, source.Migrations[name])
	}
	return sql
}
