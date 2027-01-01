package agentcontexts

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

// fileKey names a file across the resolutions of a package version.
type fileKey struct {
	pkg     string
	version int
	path    string
}

// tally counts runs that posted an outcome.
type tally struct{ outcomes, successes int64 }

func (t tally) rate() *float64 {
	if t.outcomes <= 0 {
		return nil
	}
	r := float64(t.successes) / float64(t.outcomes)
	return &r
}

// fileUsage gathers one file's usage: all are the runs that had it in their
// context, used those that read it or got it injected.
type fileUsage struct {
	api.AgentContextFileUsage
	all, used tally
}

// Usage reports how the runs of one package version since a time used its
// files (ADR-20261218233807 amendment 14). Version 0 is the live one. A run
// belongs to the version it first saw.
func (s *Store) Usage(ctx context.Context, accountID, name string, version int, since time.Time) (api.AgentContextUsage, error) {
	pkg, acct, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextUsage{}, err
	}
	if version == 0 {
		if !pkg.LiveVersion.Valid {
			return api.AgentContextUsage{}, ErrNotFound
		}
		version = int(pkg.LiveVersion.Int32)
	}
	from := pgtype.Timestamptz{Time: since, Valid: true}
	var runs []sqlc.UsageRunsRow
	var used []sqlc.UsageFilesRow
	var needs []sqlc.UsageNeedsRow
	// One snapshot, so every query counts the same runs.
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		if runs, err = s.q.UsageRuns(ctx, tx, sqlc.UsageRunsParams{AccountID: acct, PackageID: pkg.ID, Version: int32(version),
			Since: from, Lim: api.AgentContextUsageRunsMax}); err != nil {
			return err
		}
		if used, err = s.q.UsageFiles(ctx, tx, sqlc.UsageFilesParams{AccountID: acct, PackageID: pkg.ID, Version: int32(version),
			Since: from, Lim: api.AgentContextUsageRunsMax}); err != nil {
			return err
		}
		needs, err = s.q.UsageNeeds(ctx, tx, sqlc.UsageNeedsParams{AccountID: acct, Since: from, PackageID: pkg.ID, Version: int32(version),
			RunsLim: api.AgentContextUsageRunsMax, Lim: api.AgentContextUsageNeedsMax})
		return err
	})
	if err != nil {
		return api.AgentContextUsage{}, err
	}

	out := api.AgentContextUsage{Package: pkg.Name, Version: version, Since: since,
		Files: []api.AgentContextFileUsage{}, Unanswered: []api.AgentContextUsageNeed{}}
	files := map[fileKey]*fileUsage{}
	// had names the files of each pinned resolution: a run can also read or
	// get injected files of another one, and those are not this version's.
	had := map[pgtype.UUID]map[fileKey]*fileUsage{}
	add := func(list []api.AgentContextResolvedFile, r sqlc.UsageRunsRow) {
		of := make(map[fileKey]*fileUsage, len(list))
		for _, f := range list {
			k := fileKey{f.Package, f.Version, f.Path}
			u := files[k]
			if u == nil {
				u = &fileUsage{AgentContextFileUsage: api.AgentContextFileUsage{Package: f.Package, Version: f.Version, Path: f.Path, Tokens: f.Tokens}}
				files[k] = u
			}
			u.Pinned = u.Pinned || f.Pinned
			u.Runs += r.Runs
			u.all.outcomes += r.RunsWithOutcome
			u.all.successes += r.Successes
			of[k] = u
		}
		had[r.ResolutionID] = of
	}
	for _, r := range runs {
		var res api.AgentContextResolution
		if err := json.Unmarshal(r.Body, &res); err != nil {
			return out, err
		}
		add(res.Files, r)
		out.Runs += r.Runs
		out.RunsWithOutcome += r.RunsWithOutcome
		out.Successes += r.Successes
		out.Tokens += r.Tokens
		out.CostMillicents += r.CostMillicents
	}
	if len(runs) == 0 {
		res, _, _, _, err := s.resolve(ctx, accountID, name, version)
		if err != nil {
			return out, err
		}
		add(res.Files, sqlc.UsageRunsRow{})
	}
	for _, r := range used {
		u := had[r.ResolutionID][fileKey{r.Package, int(r.Version), r.Path}]
		if u == nil {
			continue
		}
		u.RunsInjected += r.RunsInjected
		u.CallsInjected += r.CallsInjected
		u.RunsRead += r.RunsRead
		u.used.outcomes += r.RunsWithOutcome
		u.used.successes += r.Successes
		if at := r.LastAt.Time; u.LastUsedAt == nil || at.After(*u.LastUsedAt) {
			u.LastUsedAt = &at
		}
	}
	for _, u := range files {
		out.Files = append(out.Files, u.view())
	}
	slices.SortFunc(out.Files, func(a, b api.AgentContextFileUsage) int {
		return cmp.Or(cmp.Compare(b.TokensSent, a.TokensSent), cmp.Compare(b.RunsRead, a.RunsRead),
			cmp.Compare(a.Package, b.Package), cmp.Compare(b.Version, a.Version), cmp.Compare(a.Path, b.Path))
	})
	for _, n := range needs {
		out.Unanswered = append(out.Unanswered, api.AgentContextUsageNeed{Topic: n.Topic, Count: n.Needs, Runs: n.Runs})
	}
	out.RunsTruncated = out.Runs == api.AgentContextUsageRunsMax
	out.SuccessRate = tally{out.RunsWithOutcome, out.Successes}.rate()
	return out, nil
}

func (u *fileUsage) view() api.AgentContextFileUsage {
	f := u.AgentContextFileUsage
	f.TokensSent = int64(f.Tokens) * f.CallsInjected
	f.SuccessRateUsed = u.used.rate()
	f.SuccessRateUnused = tally{u.all.outcomes - u.used.outcomes, u.all.successes - u.used.successes}.rate()
	if f.Runs < api.AgentContextUsageFindingRunsMin {
		return f
	}
	switch {
	case f.RunsInjected == 0 && f.RunsRead == 0:
		f.Finding = api.AgentContextUsageUnused
	// Pinning a rule would send it with the calls it is not for.
	case !f.Pinned && !strings.HasPrefix(f.Path, agentcontext.RulesDir) && f.RunsRead*100 >= f.Runs*api.AgentContextUsagePinReadPercent:
		f.Finding = api.AgentContextUsagePin
	case f.RunsInjected > 0 && f.Tokens >= api.AgentContextUsageLargePinnedTokens:
		f.Finding = api.AgentContextUsageLarge
	}
	return f
}
