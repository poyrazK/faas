package agentcontexts

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

// Context runs and the inspector (ADR-20261218233807 §4–5). outboundd
// records turns through RecordTurn when it settles a context-run call;
// apid records reads through RecordRead and outcomes through SetOutcome.
// Runs are telemetry keyed by (account, key): each write is one upsert, so
// the writers never need the account lock that packages take.

// ErrInvalidRun means a run key, source or outcome is malformed.
var ErrInvalidRun = errors.New("agentcontexts: invalid context run")

// digestKey returns the account's segment digest key, creating it on
// first use. Keys never change, so they are cached for the process.
func (s *Store) digestKey(ctx context.Context, acct pgtype.UUID) ([]byte, error) {
	if key, ok := s.keys.Load(acct.Bytes); ok {
		return key.([]byte), nil
	}
	fresh := make([]byte, 32)
	if _, err := rand.Read(fresh); err != nil {
		return nil, err
	}
	key, err := s.q.DigestKey(ctx, s.pool, sqlc.DigestKeyParams{AccountID: acct, Key: fresh})
	if err != nil {
		return nil, fmt.Errorf("agentcontexts: digest key: %w", err)
	}
	s.keys.Store(acct.Bytes, key)
	return key, nil
}

func validSource(source string) bool {
	switch source {
	case api.AgentContextRunSourceHeader, api.AgentContextRunSourceAgentRun, api.AgentContextRunSourceExecution:
		return true
	}
	return false
}

// RecordTurn writes one model call of a context run: it creates the run on
// first use, adds the call to its totals and stores the turn's segments,
// keyed with the account's digest key. Past api.AgentContextRunTurnsMax
// turns a run keeps counting but stores no more turns.
func (s *Store) RecordTurn(ctx context.Context, turn agentcontext.Turn) error {
	if !agentcontext.ValidRunKey(turn.RunKey) || !validSource(turn.Source) {
		return ErrInvalidRun
	}
	acct, err := id(turn.AccountID)
	if err != nil {
		return ErrInvalidRun
	}
	key, err := s.digestKey(ctx, acct)
	if err != nil {
		return err
	}
	usage := agentcontext.Usage{Known: turn.UsageKnown, InputTokens: turn.InputTokens, CachedInputTokens: turn.CachedInputTokens}
	segments, err := json.Marshal(agentcontext.FinishSegments(turn.Segments, usage, key))
	if err != nil {
		return err
	}
	var integration pgtype.UUID
	if u, err := uuid.Parse(turn.IntegrationID); err == nil {
		integration = pgtype.UUID{Bytes: u, Valid: true}
	}
	_, err = s.q.RecordTurn(ctx, s.pool, sqlc.RecordTurnParams{
		AccountID: acct, RunKey: turn.RunKey, Source: turn.Source,
		InputTokens: max(turn.InputTokens, 0), CachedInputTokens: max(turn.CachedInputTokens, 0),
		OutputTokens: max(turn.OutputTokens, 0), CostMillicents: max(turn.CostMillicents, 0),
		IntegrationID: integration, CallID: truncate(turn.CallID, 128), Model: truncate(turn.Model, 256),
		UsageKnown: turn.UsageKnown, ContentKept: turn.ContentKept, Segments: segments,
		TurnsMax: api.AgentContextRunTurnsMax,
	})
	if err != nil {
		return fmt.Errorf("agentcontexts: record turn: %w", err)
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// ReadEvent is one context read under a run.
type ReadEvent struct {
	Kind       string
	Resolution api.AgentContextResolution
	Package    string
	Version    int
	Path       string
	// Source names how a run created by this event is keyed; empty is a
	// caller's header.
	Source string
	// Rules are the rules an inject event added for the call's task. Each is
	// recorded once in a run.
	Rules []agentcontext.PinnedFile
}

// RecordRead records a context read, index or search under the run key.
// The first read pins the run's resolution; a read of another resolution
// is a context change on the timeline, not refused.
func (s *Store) RecordRead(ctx context.Context, accountID, runKey string, ev ReadEvent) error {
	if !agentcontext.ValidRunKey(runKey) {
		return ErrInvalidRun
	}
	acct, err := id(accountID)
	if err != nil {
		return ErrInvalidRun
	}
	resID, err := id(ev.Resolution.ID)
	if err != nil {
		return ErrInvalidRun
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		source := ev.Source
		if !validSource(source) {
			source = api.AgentContextRunSourceHeader
		}
		run, err := s.q.TouchRun(ctx, tx, sqlc.TouchRunParams{AccountID: acct, RunKey: runKey, Source: source})
		if err != nil {
			return err
		}
		switch {
		case !run.ResolutionID.Valid:
			if err := s.q.PinRun(ctx, tx, sqlc.PinRunParams{ResolutionID: resID, ID: run.ID}); err != nil {
				return err
			}
			if err := s.event(ctx, tx, run.ID, api.AgentContextEventPin, resID, ev.Resolution.Root.Name, ev.Resolution.Root.Version, ""); err != nil {
				return err
			}
		case run.ResolutionID.Bytes != resID.Bytes:
			if err := s.q.CountContextChange(ctx, tx, run.ID); err != nil {
				return err
			}
			if err := s.event(ctx, tx, run.ID, api.AgentContextEventChange, resID, ev.Resolution.Root.Name, ev.Resolution.Root.Version, ""); err != nil {
				return err
			}
		}
		if err := s.event(ctx, tx, run.ID, ev.Kind, resID, ev.Package, ev.Version, ev.Path); err != nil || len(ev.Rules) == 0 {
			return err
		}
		known, err := s.injectedRules(ctx, tx, run.ID)
		if err != nil {
			return err
		}
		for _, r := range ev.Rules {
			if known[pathRef(r.Package, r.Version, r.Path)] {
				continue
			}
			if err := s.event(ctx, tx, run.ID, ev.Kind, resID, r.Package, r.Version, r.Path); err != nil {
				return err
			}
		}
		return nil
	})
}

// injectedRules are the rules a run got for its task, by fileRef.
func (s *Store) injectedRules(ctx context.Context, db sqlc.DBTX, runID pgtype.UUID) (map[string]bool, error) {
	rows, err := s.q.InjectedRules(ctx, db, runID)
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		out[pathRef(r.Package, int(r.Version), r.Path)] = true
	}
	return out, err
}

// event appends one event, or nothing once the run holds
// api.AgentContextRunEventsMax.
func (s *Store) event(ctx context.Context, tx pgx.Tx, runID pgtype.UUID, kind string, res pgtype.UUID, pkg string, version int, path string) error {
	seq, err := s.q.NextEventSeq(ctx, tx, sqlc.NextEventSeqParams{ID: runID, EventsMax: api.AgentContextRunEventsMax})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.q.InsertEvent(ctx, tx, sqlc.InsertEventParams{RunID: runID, Seq: seq, Kind: kind, ResolutionID: res,
		Package: truncate(pkg, 64), Version: int32(version), Path: truncate(path, 512)})
}

// SetOutcome records a run's outcome; a later one replaces it. A run whose
// every call failed was never recorded, so its outcome makes it, except under
// a key the platform gives its own runs.
func (s *Store) SetOutcome(ctx context.Context, accountID, runKey string, req api.AgentContextOutcomeRequest) (api.AgentContextRun, error) {
	switch req.Result {
	case api.AgentContextOutcomeSuccess, api.AgentContextOutcomeFailure, api.AgentContextOutcomeAbandoned:
	default:
		return api.AgentContextRun{}, ErrInvalidRun
	}
	if (req.Score != nil && (*req.Score < 0 || *req.Score > 1)) || len(req.Note) > api.AgentContextNoteMaxLen {
		return api.AgentContextRun{}, ErrInvalidRun
	}
	acct, row, err := s.runRow(ctx, accountID, runKey)
	missing := errors.Is(err, ErrNotFound) && agentcontext.ValidRunKey(runKey) && !agentcontext.HostedKey(runKey)
	if err != nil && !missing {
		return api.AgentContextRun{}, err
	}
	var score pgtype.Float8
	if req.Score != nil {
		score = pgtype.Float8{Float64: *req.Score, Valid: true}
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if missing {
			run, err := s.q.TouchRun(ctx, tx, sqlc.TouchRunParams{AccountID: acct, RunKey: runKey, Source: api.AgentContextRunSourceHeader})
			if err != nil {
				return err
			}
			row.ID = run.ID
		}
		if _, err := s.q.UpsertOutcome(ctx, tx, sqlc.UpsertOutcomeParams{RunID: row.ID, Result: req.Result, Score: score, Note: req.Note}); err != nil {
			return err
		}
		return s.event(ctx, tx, row.ID, api.AgentContextEventOutcome, pgtype.UUID{}, "", 0, req.Result)
	})
	if err != nil {
		return api.AgentContextRun{}, err
	}
	_, row, err = s.runRowAcct(ctx, acct, runKey)
	if err != nil {
		return api.AgentContextRun{}, err
	}
	return runView(row), nil
}

func (s *Store) runRow(ctx context.Context, accountID, runKey string) (pgtype.UUID, sqlc.ListRunsRow, error) {
	if !agentcontext.ValidRunKey(runKey) {
		return pgtype.UUID{}, sqlc.ListRunsRow{}, ErrNotFound
	}
	acct, err := id(accountID)
	if err != nil {
		return acct, sqlc.ListRunsRow{}, err
	}
	return s.runRowAcct(ctx, acct, runKey)
}

func (s *Store) runRowAcct(ctx context.Context, acct pgtype.UUID, runKey string) (pgtype.UUID, sqlc.ListRunsRow, error) {
	row, err := s.q.GetRun(ctx, s.pool, sqlc.GetRunParams{AccountID: acct, RunKey: runKey})
	if err != nil {
		return acct, sqlc.ListRunsRow{}, notFound(err)
	}
	return acct, sqlc.ListRunsRow(row), nil
}

func runView(r sqlc.ListRunsRow) api.AgentContextRun {
	out := api.AgentContextRun{
		Key: r.RunKey, Source: r.Source, Turns: int(r.TurnCount),
		InputTokens: r.InputTokens, CachedInputTokens: r.CachedInputTokens, OutputTokens: r.OutputTokens,
		CostMillicents: r.CostMillicents, ContextChanges: int(r.ContextChanges),
		CreatedAt: r.CreatedAt.Time, LastAt: r.LastAt.Time,
	}
	if r.ResolutionID.Valid {
		out.Resolution = idString(r.ResolutionID)
	}
	if r.RootName != "" {
		out.Context = fmt.Sprintf("%s@%d", r.RootName, r.RootVersion)
	}
	if r.Result.Valid {
		out.Outcome = &api.AgentContextOutcome{Result: r.Result.String, Note: r.Note.String, RecordedAt: r.RecordedAt.Time}
		if r.Score.Valid {
			score := r.Score.Float64
			out.Outcome.Score = &score
		}
	}
	return out
}

// ListRuns lists runs by latest activity. before is the previous page's
// Next cursor.
func (s *Store) ListRuns(ctx context.Context, accountID, before string, limit int) (api.AgentContextRunList, error) {
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextRunList{}, err
	}
	if limit <= 0 || limit > api.AgentContextRunsListMax {
		limit = api.AgentContextRunsListMax
	}
	params := sqlc.ListRunsParams{AccountID: acct, Lim: int32(limit + 1)}
	if before != "" {
		at, rid, ok := decodeCursor(before)
		if !ok {
			return api.AgentContextRunList{}, ErrInvalidRun
		}
		params.Paged, params.BeforeAt, params.BeforeID = true, pgtype.Timestamptz{Time: at, Valid: true}, rid
	}
	rows, err := s.q.ListRuns(ctx, s.pool, params)
	if err != nil {
		return api.AgentContextRunList{}, err
	}
	out := api.AgentContextRunList{Runs: []api.AgentContextRun{}}
	for i, r := range rows {
		if i == limit {
			last := rows[i-1]
			out.Next = encodeCursor(last.LastAt.Time, last.ID)
			break
		}
		out.Runs = append(out.Runs, runView(r))
	}
	return out, nil
}

func encodeCursor(at time.Time, rid pgtype.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + idString(rid)))
}

func decodeCursor(cursor string) (time.Time, pgtype.UUID, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, pgtype.UUID{}, false
	}
	at, rest, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, pgtype.UUID{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return time.Time{}, pgtype.UUID{}, false
	}
	u, err := uuid.Parse(rest)
	if err != nil {
		return time.Time{}, pgtype.UUID{}, false
	}
	return t, pgtype.UUID{Bytes: u, Valid: true}, true
}

func turnSegments(t sqlc.AgentContextTurn) []api.AgentContextSegment {
	var segs []api.AgentContextSegment
	if json.Unmarshal(t.Segments, &segs) != nil {
		return nil
	}
	return segs
}

func turnSummary(t sqlc.AgentContextTurn, segs []api.AgentContextSegment) api.AgentContextTurnSummary {
	return api.AgentContextTurnSummary{
		N: int(t.N), At: t.CreatedAt.Time, Model: t.Model, CallID: t.CallID,
		InputTokens: t.InputTokens, CachedInputTokens: t.CachedInputTokens, OutputTokens: t.OutputTokens,
		CostMillicents: t.CostMillicents, UsageUnknown: !t.UsageKnown, Segments: len(segs),
	}
}

// compareTurn marks each segment added or unchanged against prev (by
// digest) and repeated within the turn, and returns prev's segments the
// turn dropped and the tokens its repeats cost.
func compareTurn(segs, prev []api.AgentContextSegment, havePrev bool) (removed []api.AgentContextSegment, duplicateTokens int64) {
	before := map[string]int{}
	for _, s := range prev {
		before[s.Digest]++
	}
	seen := map[string]bool{}
	for i := range segs {
		d := segs[i].Digest
		if seen[d] {
			segs[i].Duplicate = true
			duplicateTokens += segs[i].Tokens
		}
		seen[d] = true
		if havePrev {
			if before[d] > 0 {
				segs[i].Change = "unchanged"
				before[d]--
			} else {
				segs[i].Change = "added"
			}
		}
	}
	for _, s := range prev {
		if before[s.Digest] > 0 {
			removed = append(removed, s)
			before[s.Digest]--
		}
	}
	return removed, duplicateTokens
}

func countChanges(segs []api.AgentContextSegment) (added int) {
	for _, s := range segs {
		if s.Change == "added" {
			added++
		}
	}
	return added
}

// RunDetail is a run's timeline: its latest turns with diffs, duplicates
// and budget marks, its events, and the warnings derived from them.
func (s *Store) RunDetail(ctx context.Context, accountID, runKey string) (api.AgentContextRunDetail, error) {
	_, row, err := s.runRow(ctx, accountID, runKey)
	if err != nil {
		return api.AgentContextRunDetail{}, err
	}
	out := api.AgentContextRunDetail{AgentContextRun: runView(row), BudgetTokens: row.BudgetTokens,
		TurnList: []api.AgentContextTurnSummary{}, Events: []api.AgentContextRunEvent{}}
	// One more than shown, so the first shown turn still has a previous one.
	turns, err := s.q.RunTurns(ctx, s.pool, sqlc.RunTurnsParams{RunID: row.ID, Lim: api.AgentContextRunTurnsShownMax + 1})
	if err != nil {
		return out, err
	}
	var prev []api.AgentContextSegment
	havePrev := false
	if len(turns) > api.AgentContextRunTurnsShownMax {
		prev, havePrev, turns = turnSegments(turns[0]), true, turns[1:]
	}
	out.TurnsTruncated = int(row.TurnCount) > len(turns)
	var overBudget, unknown int
	var duplicateTokens int64
	for _, t := range turns {
		segs := turnSegments(t)
		removed, dup := compareTurn(segs, prev, havePrev)
		sum := turnSummary(t, segs)
		sum.Added, sum.Removed, sum.DuplicateTokens = countChanges(segs), len(removed), dup
		if !havePrev {
			sum.Added = len(segs)
		}
		if row.BudgetTokens > 0 && t.InputTokens > row.BudgetTokens {
			sum.OverBudget = true
			overBudget++
		}
		if !t.UsageKnown {
			unknown++
		}
		duplicateTokens += dup
		out.TurnList = append(out.TurnList, sum)
		prev, havePrev = segs, true
	}
	if row.InputTokens > 0 {
		out.CachedShare = float64(row.CachedInputTokens) / float64(row.InputTokens)
	}
	events, err := s.q.RunEvents(ctx, s.pool, sqlc.RunEventsParams{RunID: row.ID, Lim: api.AgentContextRunEventsShownMax})
	if err != nil {
		return out, err
	}
	for _, e := range events {
		ev := api.AgentContextRunEvent{At: e.CreatedAt.Time, Kind: e.Kind, Package: e.Package, Version: int(e.Version), Path: e.Path}
		if e.ResolutionID.Valid {
			ev.Resolution = idString(e.ResolutionID)
		}
		out.Events = append(out.Events, ev)
	}
	out.EventsTruncated = len(events) == api.AgentContextRunEventsShownMax
	unread, err := s.unread(ctx, accountID, row)
	if err != nil {
		return out, err
	}
	out.Unread = unread
	out.Warnings = runWarnings(overBudget, unknown, duplicateTokens, row)
	return out, nil
}

func runWarnings(overBudget, unknown int, duplicateTokens int64, row sqlc.ListRunsRow) []string {
	var w []string
	if overBudget > 0 {
		w = append(w, fmt.Sprintf("%d turn(s) over the context's budget of %d tokens", overBudget, row.BudgetTokens))
	}
	if duplicateTokens > 0 {
		w = append(w, fmt.Sprintf("repeated segments cost about %d tokens", duplicateTokens))
	}
	if row.ContextChanges > 0 {
		w = append(w, fmt.Sprintf("the run's context changed %d time(s)", row.ContextChanges))
	}
	if unknown > 0 {
		w = append(w, fmt.Sprintf("%d turn(s) have no provider usage; their tokens are estimates", unknown))
	}
	return w
}

// unread lists the files of the run's resolution that it neither read nor got
// injected, as package@version/path, sorted.
func (s *Store) unread(ctx context.Context, accountID string, row sqlc.ListRunsRow) ([]string, error) {
	if !row.ResolutionID.Valid {
		return nil, nil
	}
	res, err := s.Resolution(ctx, accountID, idString(row.ResolutionID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	reads, err := s.q.ReadPaths(ctx, s.pool, row.ID)
	if err != nil {
		return nil, err
	}
	read := map[string]bool{}
	for _, r := range reads {
		read[r.Package+"/"+r.Path] = true
	}
	injected, err := s.injectedFiles(ctx, accountID, row.ID, res)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range res.Files {
		ref := fileRef(f)
		if !read[f.Package+"/"+f.Path] && !injected[ref] {
			out = append(out, ref)
		}
	}
	sort.Strings(out)
	return out, nil
}

// injectedFiles are the files injection sent on the run, by fileRef. An inject
// event without a path names a resolution, not its files: every pinned one was
// sent. One with a path names a rule that was added. A run can also inject resolutions other than its own (pinned) that share files with it.
func (s *Store) injectedFiles(ctx context.Context, accountID string, runID pgtype.UUID, pinned api.AgentContextResolution) (map[string]bool, error) {
	ids, err := s.q.InjectedResolutions(ctx, s.pool, runID)
	if err != nil {
		return nil, err
	}
	sent, err := s.injectedRules(ctx, s.pool, runID)
	if err != nil {
		return nil, err
	}
	for _, resID := range ids {
		res := pinned
		if key := idString(resID); key != pinned.ID {
			if res, err = s.Resolution(ctx, accountID, key); errors.Is(err, ErrNotFound) {
				continue
			} else if err != nil {
				return nil, err
			}
		}
		for _, f := range res.Files {
			if f.Pinned {
				sent[fileRef(f)] = true
			}
		}
	}
	return sent, nil
}

func fileRef(f api.AgentContextResolvedFile) string { return pathRef(f.Package, f.Version, f.Path) }

func pathRef(pkg string, version int, path string) string {
	return fmt.Sprintf("%s@%d/%s", pkg, version, path)
}

// Turn returns one turn with its segments compared to the turn before.
func (s *Store) Turn(ctx context.Context, accountID, runKey string, n int) (api.AgentContextTurn, error) {
	_, row, err := s.runRow(ctx, accountID, runKey)
	if err != nil {
		return api.AgentContextTurn{}, err
	}
	if n < 1 {
		return api.AgentContextTurn{}, ErrNotFound
	}
	turns, err := s.q.RunTurn(ctx, s.pool, sqlc.RunTurnParams{RunID: row.ID, FromN: int32(n - 1), ToN: int32(n)})
	if err != nil {
		return api.AgentContextTurn{}, err
	}
	if len(turns) == 0 || turns[len(turns)-1].N != int32(n) {
		return api.AgentContextTurn{}, ErrNotFound
	}
	t := turns[len(turns)-1]
	segs := turnSegments(t)
	var prev []api.AgentContextSegment
	havePrev := len(turns) == 2
	if havePrev {
		prev = turnSegments(turns[0])
	}
	removed, dup := compareTurn(segs, prev, havePrev)
	sum := turnSummary(t, segs)
	sum.Added, sum.Removed, sum.DuplicateTokens = countChanges(segs), len(removed), dup
	if !havePrev {
		sum.Added = len(segs)
	}
	sum.OverBudget = row.BudgetTokens > 0 && t.InputTokens > row.BudgetTokens
	if segs == nil {
		segs = []api.AgentContextSegment{}
	}
	return api.AgentContextTurn{AgentContextTurnSummary: sum, Run: runKey, Segments: segs,
		RemovedSegments: removed, ContentKept: t.ContentKept}, nil
}

// DiffRuns compares two runs: their totals, and their last turns by
// segment digest.
func (s *Store) DiffRuns(ctx context.Context, accountID, runKey, against string) (api.AgentContextRunDiff, error) {
	_, a, err := s.runRow(ctx, accountID, runKey)
	if err != nil {
		return api.AgentContextRunDiff{}, err
	}
	_, b, err := s.runRow(ctx, accountID, against)
	if err != nil {
		return api.AgentContextRunDiff{}, err
	}
	last := func(row sqlc.ListRunsRow) ([]api.AgentContextSegment, error) {
		t, err := s.q.LastTurn(ctx, s.pool, row.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return turnSegments(t), nil
	}
	segsA, err := last(a)
	if err != nil {
		return api.AgentContextRunDiff{}, err
	}
	segsB, err := last(b)
	if err != nil {
		return api.AgentContextRunDiff{}, err
	}
	out := api.AgentContextRunDiff{Run: runView(a), Against: runView(b),
		OnlyRun: []api.AgentContextSegment{}, OnlyAgainst: []api.AgentContextSegment{},
		TokensByKind: tokensByKind(segsA), AgainstTokensByKind: tokensByKind(segsB)}
	inB := map[string]int{}
	for _, seg := range segsB {
		inB[seg.Digest]++
	}
	for _, seg := range segsA {
		if inB[seg.Digest] > 0 {
			inB[seg.Digest]--
			out.Shared++
			continue
		}
		out.OnlyRun = append(out.OnlyRun, seg)
	}
	for _, seg := range segsB {
		if inB[seg.Digest] > 0 {
			inB[seg.Digest]--
			out.OnlyAgainst = append(out.OnlyAgainst, seg)
		}
	}
	return out, nil
}

func tokensByKind(segs []api.AgentContextSegment) map[string]int64 {
	out := map[string]int64{}
	for _, s := range segs {
		out[s.Kind] += s.Tokens
	}
	return out
}

// SweepRuns deletes runs idle past their account plan's retention, at most
// batch per plan per call, and reports how many it removed. A plan with no
// retention keeps runs one day; an account on an unknown plan keeps them
// the longest retention any plan has.
func (s *Store) SweepRuns(ctx context.Context, now time.Time, batch int) (int64, error) {
	var total int64
	longest := 1
	names := make([]string, 0, len(api.Plans))
	for _, plan := range api.Plans {
		limits, ok := api.LimitsFor(plan)
		if !ok {
			continue
		}
		days := max(limits.AgentContextRunRetentionDays, 1)
		longest = max(longest, days)
		names = append(names, string(plan))
		n, err := s.q.SweepRuns(ctx, s.pool, sqlc.SweepRunsParams{Plans: []string{string(plan)}, InPlans: true,
			Cutoff: pgtype.Timestamptz{Time: now.Add(-time.Duration(days) * 24 * time.Hour), Valid: true}, Batch: int32(batch)})
		if err != nil {
			return total, fmt.Errorf("agentcontexts: sweep %s runs: %w", plan, err)
		}
		total += n
	}
	n, err := s.q.SweepRuns(ctx, s.pool, sqlc.SweepRunsParams{Plans: names, InPlans: false,
		Cutoff: pgtype.Timestamptz{Time: now.Add(-time.Duration(longest) * 24 * time.Hour), Valid: true}, Batch: int32(batch)})
	if err != nil {
		return total, fmt.Errorf("agentcontexts: sweep runs: %w", err)
	}
	return total + n, nil
}
