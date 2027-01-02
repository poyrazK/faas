// Package agentcontexts stores agent context packages (ADR-20261218233807
// §1): packages, immutable versions and their files, the account's
// content-addressed file bytes, and resolutions. apid is the only writer
// of packages; context runs (runs.go) are written by outboundd and apid.
// Every write of one account serializes on one advisory lock, so package
// counts, version numbers, stored bytes and pruning cannot race.
package agentcontexts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

var (
	// ErrNotFound means the account has no such package, version,
	// resolution or file.
	ErrNotFound = errors.New("agentcontexts: not found")
	// ErrPackagesLimit means the plan's package count is used up (or the
	// plan has none).
	ErrPackagesLimit = errors.New("agentcontexts: package limit reached")
	// ErrStorageLimit means the push would store more distinct bytes than
	// the plan allows.
	ErrStorageLimit = errors.New("agentcontexts: stored bytes limit reached")
	// ErrNoPreviousLive means a rollback has no previous live version.
	ErrNoPreviousLive = errors.New("agentcontexts: no previous live version")
	// ErrFileGone means a resolution names a file whose bytes were removed
	// with a pruned version.
	ErrFileGone = errors.New("agentcontexts: file bytes no longer stored")
)

// Store is the Postgres store.
type Store struct {
	pool *pgxpool.Pool
	q    *sqlc.Queries
	// keys caches each account's segment digest key (runs.go).
	keys sync.Map
	// suiteAgents finds the hosted agent a suite runs (saved_tests.go).
	suiteAgents func(ctx context.Context, accountID, agent string) (SuiteAgent, error)
}

// New returns a store over pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, q: sqlc.New()} }

func id(s string) (pgtype.UUID, error) {
	u, err := uuid.Parse(s)
	if err != nil {
		return pgtype.UUID{}, ErrNotFound
	}
	return pgtype.UUID{Bytes: u, Valid: true}, nil
}

func idString(u pgtype.UUID) string { return uuid.UUID(u.Bytes).String() }

func intPtr(v pgtype.Int4) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int32)
	return &n
}

func int4(p *int) pgtype.Int4 {
	if p == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(*p), Valid: true}
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (s *Store) write(ctx context.Context, accountID string, fn func(tx pgx.Tx, acct pgtype.UUID) error) error {
	acct, err := id(accountID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockAccount(ctx, tx, accountID); err != nil {
			return err
		}
		return fn(tx, acct)
	})
}

// Push stores a checked bundle as the next version of its package, creating
// the package on its first push (ADR-20261218233807 §1). A bundle identical
// to the latest version returns that version with Created false, and makes
// it live when live is set. The first
// version, and any version pushed with live, becomes live. Pushing past
// AgentContextVersionsMax deletes the oldest versions that are neither live
// nor previous live, and any file bytes no other version uses.
func (s *Store) Push(ctx context.Context, accountID string, plan api.Plan, b agentcontext.Bundle, note string, live bool) (api.AgentContextPushResult, error) {
	var out api.AgentContextPushResult
	err := s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) (err error) {
		out, err = s.push(ctx, tx, acct, plan, b, note, live)
		return err
	})
	return out, err
}

// push is Push inside a write of the account.
func (s *Store) push(ctx context.Context, tx pgx.Tx, acct pgtype.UUID, plan api.Plan, b agentcontext.Bundle, note string, live bool) (api.AgentContextPushResult, error) {
	limits, _ := api.LimitsFor(plan)
	var out api.AgentContextPushResult
	pkg, err := s.q.PackageByName(ctx, tx, sqlc.PackageByNameParams{AccountID: acct, Name: b.Manifest.Name})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		n, err := s.q.CountPackages(ctx, tx, acct)
		if err != nil {
			return out, err
		}
		if int(n) >= limits.AgentContextPackagesMax {
			return out, ErrPackagesLimit
		}
		if pkg, err = s.q.InsertPackage(ctx, tx, sqlc.InsertPackageParams{AccountID: acct, Name: b.Manifest.Name, Description: b.Manifest.Description}); err != nil {
			return out, err
		}
	case err != nil:
		return out, err
	default:
		latest, err := s.q.LatestVersion(ctx, tx, pkg.ID)
		if err == nil && latest.Digest == b.Digest {
			if live && (!pkg.LiveVersion.Valid || pkg.LiveVersion.Int32 != latest.Version) {
				// The same bundle pushed again with live promotes it.
				liveVersion := pgtype.Int4{Int32: latest.Version, Valid: true}
				if err := s.endCanaryIfMoved(ctx, tx, pkg, liveVersion); err != nil {
					return out, err
				}
				if pkg, err = s.q.UpdatePackage(ctx, tx, sqlc.UpdatePackageParams{ID: pkg.ID, Description: pkg.Description,
					NextVersion: pkg.NextVersion, LiveVersion: liveVersion, PreviousLiveVersion: pkg.LiveVersion}); err != nil {
					return out, err
				}
			}
			v, err := s.version(ctx, tx, pkg, latest, true)
			out = api.AgentContextPushResult{Version: v}
			return out, err
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return out, err
		}
	}

	shas := make([]string, 0, len(b.Files))
	for _, f := range b.Files {
		shas = append(shas, f.SHA256)
	}
	have, err := s.q.ExistingBlobs(ctx, tx, sqlc.ExistingBlobsParams{AccountID: acct, Shas: shas})
	if err != nil {
		return out, err
	}
	stored := map[string]bool{}
	for _, h := range have {
		stored[h] = true
	}
	var added int64
	for _, f := range b.Files {
		if !stored[f.SHA256] {
			stored[f.SHA256] = true
			added += int64(len(f.Data))
			if err := s.q.InsertBlob(ctx, tx, sqlc.InsertBlobParams{AccountID: acct, Sha256: f.SHA256, Body: f.Data}); err != nil {
				return out, err
			}
		}
	}
	if added > 0 {
		total, err := s.q.StoredBytes(ctx, tx, acct)
		if err != nil {
			return out, err
		}
		if total > limits.AgentContextStoredBytesMax {
			return out, ErrStorageLimit
		}
	}

	version := pkg.NextVersion
	manifest, _ := json.Marshal(b.Manifest)
	warnings, _ := json.Marshal(append([]string{}, b.Warnings...))
	var totalBytes int64
	var totalTokens int32
	p := sqlc.InsertVersionFilesParams{PackageID: pkg.ID, Version: version, AccountID: acct}
	for _, f := range b.Files {
		totalBytes += int64(len(f.Data))
		totalTokens += int32(f.Tokens)
		p.Paths = append(p.Paths, f.Path)
		p.Shas = append(p.Shas, f.SHA256)
		p.Sizes = append(p.Sizes, int32(len(f.Data)))
		p.Tokens = append(p.Tokens, int32(f.Tokens))
		p.Titles = append(p.Titles, f.Title)
		p.Descriptions = append(p.Descriptions, f.Description)
	}
	if err := s.q.InsertVersion(ctx, tx, sqlc.InsertVersionParams{PackageID: pkg.ID, Version: version, AccountID: acct, Digest: b.Digest,
		Manifest: manifest, Warnings: warnings, FileCount: int32(len(b.Files)), TotalBytes: totalBytes, TotalTokens: totalTokens, Note: note}); err != nil {
		return out, err
	}
	if err := s.q.InsertVersionFiles(ctx, tx, p); err != nil {
		return out, err
	}
	upd := sqlc.UpdatePackageParams{ID: pkg.ID, Description: b.Manifest.Description, NextVersion: version + 1,
		LiveVersion: pkg.LiveVersion, PreviousLiveVersion: pkg.PreviousLiveVersion}
	if live || !pkg.LiveVersion.Valid {
		upd.PreviousLiveVersion, upd.LiveVersion = pkg.LiveVersion, pgtype.Int4{Int32: version, Valid: true}
	}
	if err := s.endCanaryIfMoved(ctx, tx, pkg, upd.LiveVersion); err != nil {
		return out, err
	}
	if pkg, err = s.q.UpdatePackage(ctx, tx, upd); err != nil {
		return out, err
	}
	if err := s.prune(ctx, tx, acct, pkg.ID); err != nil {
		return out, err
	}
	row, err := s.q.GetVersion(ctx, tx, sqlc.GetVersionParams{PackageID: pkg.ID, Version: version})
	if err != nil {
		return out, err
	}
	v, err := s.version(ctx, tx, pkg, row, true)
	out = api.AgentContextPushResult{Created: true, Version: v}
	return out, err
}

func (s *Store) prune(ctx context.Context, tx pgx.Tx, acct, pkgID pgtype.UUID) error {
	old, err := s.q.PrunableVersions(ctx, tx, sqlc.PrunableVersionsParams{PackageID: pkgID, Keep: api.AgentContextVersionsMax})
	if err != nil {
		return err
	}
	var shas []string
	for _, v := range old {
		got, err := s.q.VersionShas(ctx, tx, sqlc.VersionShasParams{PackageID: pkgID, Version: v})
		if err != nil {
			return err
		}
		shas = append(shas, got...)
		if err := s.q.DeleteVersion(ctx, tx, sqlc.DeleteVersionParams{PackageID: pkgID, Version: v}); err != nil {
			return err
		}
	}
	if len(shas) == 0 {
		return nil
	}
	return s.q.DeleteUnreferencedBlobs(ctx, tx, sqlc.DeleteUnreferencedBlobsParams{AccountID: acct, Shas: shas})
}

func (s *Store) version(ctx context.Context, db sqlc.DBTX, pkg sqlc.AgentContextPackage, row sqlc.AgentContextPackageVersion, files bool) (api.AgentContextVersion, error) {
	v := api.AgentContextVersion{
		Package: pkg.Name, Version: int(row.Version), Digest: row.Digest,
		Live:         pkg.LiveVersion.Valid && pkg.LiveVersion.Int32 == row.Version,
		PreviousLive: pkg.PreviousLiveVersion.Valid && pkg.PreviousLiveVersion.Int32 == row.Version,
		FileCount:    int(row.FileCount), TotalBytes: row.TotalBytes, TotalTokens: int(row.TotalTokens),
		Note: row.Note, CreatedAt: row.CreatedAt.Time,
	}
	if err := json.Unmarshal(row.Manifest, &v.Manifest); err != nil {
		return v, fmt.Errorf("agentcontexts: manifest of %s@%d: %w", pkg.Name, row.Version, err)
	}
	_ = json.Unmarshal(row.Warnings, &v.Warnings)
	if !files {
		return v, nil
	}
	rows, err := s.q.VersionFiles(ctx, db, sqlc.VersionFilesParams{PackageID: pkg.ID, Version: row.Version})
	if err != nil {
		return v, err
	}
	v.Files = make([]api.AgentContextFile, len(rows))
	for i, f := range rows {
		v.Files[i] = api.AgentContextFile{Path: f.Path, SHA256: f.Sha256, Size: int(f.Size), Tokens: int(f.Tokens), Title: f.Title, Description: f.Description}
	}
	return v, nil
}

func packageView(p sqlc.AgentContextPackage, versions, latest int) api.AgentContextPackage {
	return api.AgentContextPackage{Name: p.Name, Description: p.Description, LiveVersion: intPtr(p.LiveVersion),
		PreviousLiveVersion: intPtr(p.PreviousLiveVersion), LatestVersion: latest, Versions: versions,
		CreatedAt: p.CreatedAt.Time, UpdatedAt: p.UpdatedAt.Time}
}

// List returns the account's packages by name.
func (s *Store) List(ctx context.Context, accountID string) ([]api.AgentContextPackage, error) {
	acct, err := id(accountID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListPackages(ctx, s.pool, acct)
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentContextPackage, 0, len(rows))
	for _, r := range rows {
		p := sqlc.AgentContextPackage{ID: r.ID, AccountID: r.AccountID, Name: r.Name, Description: r.Description, LiveVersion: r.LiveVersion,
			PreviousLiveVersion: r.PreviousLiveVersion, NextVersion: r.NextVersion, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
		out = append(out, packageView(p, int(r.VersionCount), int(r.LatestVersion)))
	}
	return out, nil
}

func (s *Store) pkg(ctx context.Context, db sqlc.DBTX, accountID, name string) (sqlc.AgentContextPackage, pgtype.UUID, error) {
	acct, err := id(accountID)
	if err != nil {
		return sqlc.AgentContextPackage{}, acct, err
	}
	p, err := s.q.PackageByName(ctx, db, sqlc.PackageByNameParams{AccountID: acct, Name: name})
	return p, acct, notFound(err)
}

// Get returns one package.
func (s *Store) Get(ctx context.Context, accountID, name string) (api.AgentContextPackage, error) {
	p, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextPackage{}, err
	}
	rows, err := s.q.ListVersions(ctx, s.pool, p.ID)
	if err != nil {
		return api.AgentContextPackage{}, err
	}
	latest := 0
	if len(rows) > 0 {
		latest = int(rows[0].Version)
	}
	return packageView(p, len(rows), latest), nil
}

// Versions lists a package's versions, newest first, without files.
func (s *Store) Versions(ctx context.Context, accountID, name string) ([]api.AgentContextVersion, error) {
	p, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListVersions(ctx, s.pool, p.ID)
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentContextVersion, 0, len(rows))
	for _, r := range rows {
		v, err := s.version(ctx, s.pool, p, r, false)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Store) versionRow(ctx context.Context, db sqlc.DBTX, p sqlc.AgentContextPackage, version int) (sqlc.AgentContextPackageVersion, error) {
	if version == 0 {
		if !p.LiveVersion.Valid {
			return sqlc.AgentContextPackageVersion{}, ErrNotFound
		}
		version = int(p.LiveVersion.Int32)
	}
	row, err := s.q.GetVersion(ctx, db, sqlc.GetVersionParams{PackageID: p.ID, Version: int32(version)})
	return row, notFound(err)
}

// Version returns one version with its files. Version 0 is the live one.
func (s *Store) Version(ctx context.Context, accountID, name string, version int) (api.AgentContextVersion, error) {
	p, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextVersion{}, err
	}
	row, err := s.versionRow(ctx, s.pool, p, version)
	if err != nil {
		return api.AgentContextVersion{}, err
	}
	return s.version(ctx, s.pool, p, row, true)
}

// SetLive makes an existing version live; the old live version becomes the
// previous one. Making the live version live again changes nothing.
func (s *Store) SetLive(ctx context.Context, accountID, name string, version int) (api.AgentContextPackage, error) {
	return s.move(ctx, accountID, name, func(p sqlc.AgentContextPackage) (live, prev *int, err error) {
		if _, err := s.q.GetVersion(ctx, s.pool, sqlc.GetVersionParams{PackageID: p.ID, Version: int32(version)}); err != nil {
			return nil, nil, notFound(err)
		}
		if cur := intPtr(p.LiveVersion); cur != nil && *cur == version {
			return cur, intPtr(p.PreviousLiveVersion), nil
		}
		return &version, intPtr(p.LiveVersion), nil
	})
}

// Rollback puts the previous live version back; the current live version
// becomes the previous one, so a second rollback undoes the first.
func (s *Store) Rollback(ctx context.Context, accountID, name string) (api.AgentContextPackage, error) {
	return s.move(ctx, accountID, name, func(p sqlc.AgentContextPackage) (live, prev *int, err error) {
		if !p.PreviousLiveVersion.Valid {
			return nil, nil, ErrNoPreviousLive
		}
		return intPtr(p.PreviousLiveVersion), intPtr(p.LiveVersion), nil
	})
}

func (s *Store) move(ctx context.Context, accountID, name string, next func(sqlc.AgentContextPackage) (live, prev *int, err error),
	then ...func(pgx.Tx) error) (api.AgentContextPackage, error) {
	var out api.AgentContextPackage
	err := s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		p, err := s.q.PackageByName(ctx, tx, sqlc.PackageByNameParams{AccountID: acct, Name: name})
		if err != nil {
			return notFound(err)
		}
		live, prev, err := next(p)
		if err != nil {
			return err
		}
		if err := s.endCanaryIfMoved(ctx, tx, p, int4(live)); err != nil {
			return err
		}
		if p, err = s.q.UpdatePackage(ctx, tx, sqlc.UpdatePackageParams{ID: p.ID, Description: p.Description, NextVersion: p.NextVersion,
			LiveVersion: int4(live), PreviousLiveVersion: int4(prev)}); err != nil {
			return err
		}
		rows, err := s.q.ListVersions(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		latest := 0
		if len(rows) > 0 {
			latest = int(rows[0].Version)
		}
		out = packageView(p, len(rows), latest)
		for _, f := range then {
			if err := f(tx); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// Delete removes a package, its versions and resolutions, the AI bindings
// that inject it (their calls go on without it), and file bytes no other
// package uses.
func (s *Store) Delete(ctx context.Context, accountID, name string) error {
	return s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		p, err := s.q.PackageByName(ctx, tx, sqlc.PackageByNameParams{AccountID: acct, Name: name})
		if err != nil {
			return notFound(err)
		}
		shas, err := s.q.PackageShas(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		if err := s.q.DeletePackage(ctx, tx, p.ID); err != nil {
			return err
		}
		// A package that still followed its branch would come back on the
		// next push.
		if _, err := s.q.DeleteGitSource(ctx, tx, sqlc.DeleteGitSourceParams{AccountID: acct, Name: name}); err != nil {
			return err
		}
		if err := s.cancelChecks(ctx, tx, acct, name, 0, "The package was deleted."); err != nil {
			return err
		}
		if err := s.q.DeleteAgentBindingsForPackage(ctx, tx, sqlc.DeleteAgentBindingsForPackageParams{AccountID: acct, Package: name}); err != nil {
			return err
		}
		if err := s.q.DeleteBindingsForPackage(ctx, tx, sqlc.DeleteBindingsForPackageParams{AccountID: acct, Package: name}); err != nil {
			return err
		}
		if len(shas) == 0 {
			return nil
		}
		return s.q.DeleteUnreferencedBlobs(ctx, tx, sqlc.DeleteUnreferencedBlobsParams{AccountID: acct, Shas: shas})
	})
}

// Diff compares two versions of a package by path and file hash.
func (s *Store) Diff(ctx context.Context, accountID, name string, from, to int) (api.AgentContextDiff, error) {
	a, err := s.Version(ctx, accountID, name, from)
	if err != nil {
		return api.AgentContextDiff{}, err
	}
	b, err := s.Version(ctx, accountID, name, to)
	if err != nil {
		return api.AgentContextDiff{}, err
	}
	d := api.AgentContextDiff{Package: name, From: a.Version, To: b.Version, Added: []string{}, Removed: []string{}, Changed: []string{}}
	old := map[string]string{}
	for _, f := range a.Files {
		old[f.Path] = f.SHA256
	}
	for _, f := range b.Files {
		h, ok := old[f.Path]
		switch {
		case !ok:
			d.Added = append(d.Added, f.Path)
		case h != f.SHA256:
			d.Changed = append(d.Changed, f.Path)
		}
		delete(old, f.Path)
	}
	for p := range old {
		d.Removed = append(d.Removed, p)
	}
	sort.Strings(d.Removed)
	am, _ := json.Marshal(a.Manifest)
	bm, _ := json.Marshal(b.Manifest)
	d.ManifestChanged = string(am) != string(bm)
	return d, nil
}

// Resolve resolves a package version (0 for live) and records the
// resolution, whose ID is stable for the same inputs.
func (s *Store) Resolve(ctx context.Context, accountID, name string, version int) (api.AgentContextResolution, error) {
	res, root, rootRow, acct, err := s.resolve(ctx, accountID, name, version)
	if err != nil {
		return api.AgentContextResolution{}, err
	}
	out := resolutionView(res, root.Manifest.BudgetTokens)
	body, err := json.Marshal(out)
	if err != nil {
		return out, err
	}
	row, err := s.q.UpsertResolution(ctx, s.pool, sqlc.UpsertResolutionParams{AccountID: acct, Digest: res.Digest,
		RootPackageID: rootRow.PackageID, RootVersion: rootRow.Version, Body: body})
	if err != nil {
		return out, err
	}
	out.ID, out.CreatedAt = idString(row.ID), row.CreatedAt.Time
	return out, nil
}

// resolve walks a package version (0 for live) and what it requires to
// exact versions, without recording anything.
func (s *Store) resolve(ctx context.Context, accountID, name string, version int) (agentcontext.Resolution, agentcontext.VersionInfo, sqlc.AgentContextPackageVersion, pgtype.UUID, error) {
	root, rootRow, acct, err := s.versionInfo(ctx, accountID, name, version)
	if err != nil {
		return agentcontext.Resolution{}, root, rootRow, acct, err
	}
	res, err := agentcontext.Resolve(root, func(r agentcontext.Ref) (agentcontext.VersionInfo, error) {
		v, _, _, err := s.versionInfo(ctx, accountID, r.Name, r.Version)
		if errors.Is(err, ErrNotFound) {
			return v, agentcontext.ErrNotFound
		}
		return v, err
	})
	return res, root, rootRow, acct, err
}

// PackageFiles resolves a package version and returns the resolution with
// every file's bytes by SHA-256, for the /context image
// (ADR-20261218233807 §2). It records nothing: builderd calls it, and the
// resolution rows are apid's. A file whose bytes are gone is ErrFileGone.
func (s *Store) PackageFiles(ctx context.Context, accountID, name string, version int) (agentcontext.Resolution, map[string][]byte, error) {
	res, _, _, acct, err := s.resolve(ctx, accountID, name, version)
	if err != nil {
		return res, nil, err
	}
	shas := make([]string, 0, len(res.Files))
	for _, f := range res.Files {
		shas = append(shas, f.SHA256)
	}
	rows, err := s.q.GetBlobs(ctx, s.pool, sqlc.GetBlobsParams{AccountID: acct, Shas: shas})
	if err != nil {
		return res, nil, err
	}
	bodies := make(map[string][]byte, len(rows))
	for _, r := range rows {
		bodies[r.Sha256] = r.Body
	}
	for _, f := range res.Files {
		if _, ok := bodies[f.SHA256]; !ok {
			return res, nil, ErrFileGone
		}
	}
	return res, bodies, nil
}

func resolutionView(res agentcontext.Resolution, budget int) api.AgentContextResolution {
	out := api.AgentContextResolution{Digest: res.Digest, Root: res.Root, Packages: res.Packages, Files: res.Files, BudgetTokens: budget}
	for _, f := range res.Files {
		out.TotalTokens += f.Tokens
		if f.Pinned {
			out.PinnedTokens += f.Tokens
		}
	}
	return out
}

func (s *Store) versionInfo(ctx context.Context, accountID, name string, version int) (agentcontext.VersionInfo, sqlc.AgentContextPackageVersion, pgtype.UUID, error) {
	p, acct, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return agentcontext.VersionInfo{}, sqlc.AgentContextPackageVersion{}, acct, err
	}
	row, err := s.versionRow(ctx, s.pool, p, version)
	if err != nil {
		return agentcontext.VersionInfo{}, row, acct, err
	}
	v, err := s.version(ctx, s.pool, p, row, true)
	if err != nil {
		return agentcontext.VersionInfo{}, row, acct, err
	}
	return agentcontext.VersionInfo{Name: p.Name, Version: v.Version, Manifest: v.Manifest, Files: v.Files}, row, acct, nil
}

// Resolution returns a recorded resolution.
func (s *Store) Resolution(ctx context.Context, accountID, resolutionID string) (api.AgentContextResolution, error) {
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextResolution{}, err
	}
	rid, err := id(resolutionID)
	if err != nil {
		return api.AgentContextResolution{}, err
	}
	row, err := s.q.GetResolution(ctx, s.pool, sqlc.GetResolutionParams{AccountID: acct, ID: rid})
	if err != nil {
		return api.AgentContextResolution{}, notFound(err)
	}
	var out api.AgentContextResolution
	if err := json.Unmarshal(row.Body, &out); err != nil {
		return out, err
	}
	out.ID, out.CreatedAt = idString(row.ID), row.CreatedAt.Time
	return out, nil
}

// ReadFile returns one file of a resolution and its bytes.
func (s *Store) ReadFile(ctx context.Context, accountID string, res api.AgentContextResolution, path string) (api.AgentContextResolvedFile, []byte, error) {
	for _, f := range res.Files {
		if f.Path != path {
			continue
		}
		acct, err := id(accountID)
		if err != nil {
			return f, nil, err
		}
		body, err := s.q.GetBlob(ctx, s.pool, sqlc.GetBlobParams{AccountID: acct, Sha256: f.SHA256})
		if errors.Is(err, pgx.ErrNoRows) {
			return f, nil, ErrFileGone
		}
		return f, body, err
	}
	return api.AgentContextResolvedFile{}, nil, ErrNotFound
}

// Docs returns a resolution's files for search, in path order, up to
// AgentContextSearchBytesMax bytes in all; truncated reports files left out.
func (s *Store) Docs(ctx context.Context, accountID string, res api.AgentContextResolution) (docs []agentcontext.Doc, truncated bool, err error) {
	acct, err := id(accountID)
	if err != nil {
		return nil, false, err
	}
	var shas []string
	var total int
	for _, f := range res.Files {
		if total+f.Size > api.AgentContextSearchBytesMax {
			truncated = true
			continue
		}
		total += f.Size
		shas = append(shas, f.SHA256)
	}
	rows, err := s.q.GetBlobs(ctx, s.pool, sqlc.GetBlobsParams{AccountID: acct, Shas: shas})
	if err != nil {
		return nil, false, err
	}
	bodies := make(map[string][]byte, len(rows))
	for _, r := range rows {
		bodies[r.Sha256] = r.Body
	}
	for _, f := range res.Files {
		if body, ok := bodies[f.SHA256]; ok {
			docs = append(docs, agentcontext.Doc{Path: f.Path, Text: body})
		}
	}
	return docs, truncated, nil
}

// ErrPinnedTooLarge is a resolution whose pinned text exceeds
// api.AgentContextInjectMaxBytes (ADR-20261218233807 §3).
var ErrPinnedTooLarge = errors.New("agentcontexts: pinned text too large to inject")

// Pinned resolves a package version (0 for live) and returns the
// resolution with its pinned files' text, in resolution order, for
// injection. Pinned text over api.AgentContextInjectMaxBytes is refused
// before any bytes are read.
func (s *Store) Pinned(ctx context.Context, accountID, name string, version int) (api.AgentContextResolution, []agentcontext.PinnedFile, error) {
	res, err := s.Resolve(ctx, accountID, name, version)
	if err != nil {
		return res, nil, err
	}
	var pinned []api.AgentContextResolvedFile
	size := 0
	for _, f := range res.Files {
		if f.Pinned {
			size += f.Size
			pinned = append(pinned, f)
		}
	}
	if size > api.AgentContextInjectMaxBytes {
		return res, nil, ErrPinnedTooLarge
	}
	files, err := s.fileTexts(ctx, accountID, pinned)
	if err != nil {
		return res, nil, err
	}
	if agentcontext.PinnedBytes(files) > api.AgentContextInjectMaxBytes {
		return res, nil, ErrPinnedTooLarge
	}
	return res, files, nil
}

// RuleFiles returns the rules of a resolution for some tasks
// (ADR-20261218233807 amendment 16), and how many more it has than fit.
func (s *Store) RuleFiles(ctx context.Context, accountID string, res api.AgentContextResolution) ([]agentcontext.Rule, int, error) {
	var candidates []api.AgentContextResolvedFile
	for _, f := range res.Files {
		if !f.Pinned && agentcontext.RuleCandidate(f.Path, f.Size) && len(candidates) < api.AgentContextRuleFilesReadMax {
			candidates = append(candidates, f)
		}
	}
	var budget agentcontext.RuleBudget
	var rules []agentcontext.Rule
	leftOut := 0
	for files := range slices.Chunk(candidates, api.AgentContextRulesMax) {
		texts, err := s.fileTexts(ctx, accountID, files)
		if err != nil {
			return nil, 0, err
		}
		for _, r := range agentcontext.ParseRules(texts) {
			if budget.Take(len(r.Text)) {
				rules = append(rules, r)
			} else {
				leftOut++
			}
		}
	}
	return rules, leftOut, nil
}

// fileTexts reads the text of a resolution's files, in their order.
func (s *Store) fileTexts(ctx context.Context, accountID string, files []api.AgentContextResolvedFile) ([]agentcontext.PinnedFile, error) {
	if len(files) == 0 {
		return nil, nil
	}
	acct, err := id(accountID)
	if err != nil {
		return nil, err
	}
	shas := make([]string, len(files))
	for i, f := range files {
		shas[i] = f.SHA256
	}
	rows, err := s.q.GetBlobs(ctx, s.pool, sqlc.GetBlobsParams{AccountID: acct, Shas: shas})
	if err != nil {
		return nil, err
	}
	bodies := make(map[string][]byte, len(rows))
	for _, r := range rows {
		bodies[r.Sha256] = r.Body
	}
	out := make([]agentcontext.PinnedFile, 0, len(files))
	for _, f := range files {
		body, ok := bodies[f.SHA256]
		if !ok {
			return nil, ErrFileGone
		}
		out = append(out, agentcontext.PinnedFile{Package: f.Package, Version: f.Version, Path: f.Path, Text: body})
	}
	return out, nil
}
