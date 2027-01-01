package agentcontexts

// Needs (ADR-20261218233807 §6): an agent says what its context lacks. The
// run's resolution is searched first; owners see the rest grouped by
// normalized topic and answer a topic into a draft version.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

var (
	// ErrNeedsLimit means the run or the account holds as many needs as
	// api.AgentContextNeedsPerRunMax or api.AgentContextOpenNeedsMax allow.
	ErrNeedsLimit = errors.New("agentcontexts: needs limit reached")
	// ErrNoOpenNeeds means no open need has the topic.
	ErrNoOpenNeeds = errors.New("agentcontexts: no open needs for the topic")
)

func invalid(path, format string, args ...any) error {
	return agentcontext.NewProblem("validation_error", path, format, args...)
}

func checkText(field, s string, minLen, maxLen int) error {
	if len(strings.TrimSpace(s)) < minLen || len(s) > maxLen || !utf8.ValidString(s) {
		return invalid("", "%s must be %d to %d bytes of UTF-8 text", field, minLen, maxLen)
	}
	return nil
}

// CheckNeed validates a need request.
func CheckNeed(req api.AgentContextNeedRequest) error {
	if err := checkText("topic", req.Topic, 1, api.AgentContextNeedTopicMaxLen); err != nil {
		return err
	}
	if agentcontext.TopicKey(req.Topic) == "" {
		return invalid("", "topic must hold a letter or digit")
	}
	if err := checkText("question", req.Question, 1, api.AgentContextNeedQuestionMaxLen); err != nil {
		return err
	}
	return checkText("reason", req.Reason, 0, api.AgentContextNeedReasonMaxLen)
}

// RecordNeed records a need under a run, creating the run as a read would.
// When the run has a resolution, its files are searched for the topic; a
// file that holds every topic word answers the need by search.
func (s *Store) RecordNeed(ctx context.Context, accountID, runKey, source string, req api.AgentContextNeedRequest) (api.AgentContextNeed, error) {
	if !agentcontext.ValidRunKey(runKey) {
		return api.AgentContextNeed{}, ErrInvalidRun
	}
	if err := CheckNeed(req); err != nil {
		return api.AgentContextNeed{}, err
	}
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextNeed{}, ErrInvalidRun
	}
	if !validSource(source) {
		source = api.AgentContextRunSourceHeader
	}
	run, err := s.q.TouchRun(ctx, s.pool, sqlc.TouchRunParams{AccountID: acct, RunKey: runKey, Source: source})
	if err != nil {
		return api.AgentContextNeed{}, err
	}
	need := api.AgentContextNeed{RunKey: runKey, Topic: strings.TrimSpace(req.Topic), TopicKey: agentcontext.TopicKey(req.Topic),
		Question: strings.TrimSpace(req.Question), Reason: strings.TrimSpace(req.Reason), Status: api.AgentContextNeedOpen}
	if run.ResolutionID.Valid {
		need.ResolutionID = idString(run.ResolutionID)
		if need.Hits, need.Status, err = s.searchNeed(ctx, accountID, need.ResolutionID, need.Topic); err != nil {
			return api.AgentContextNeed{}, err
		}
	}
	hits, _ := json.Marshal(append([]api.AgentContextSearchHit{}, need.Hits...))
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		n, err := s.q.CountRunNeeds(ctx, tx, sqlc.CountRunNeedsParams{AccountID: acct, RunKey: runKey})
		if err != nil {
			return err
		}
		open, err := s.q.CountOpenNeeds(ctx, tx, acct)
		if err != nil {
			return err
		}
		if n >= api.AgentContextNeedsPerRunMax || (need.Status == api.AgentContextNeedOpen && open >= api.AgentContextOpenNeedsMax) {
			return ErrNeedsLimit
		}
		row, err := s.q.InsertNeed(ctx, tx, sqlc.InsertNeedParams{AccountID: acct, RunID: run.ID, RunKey: runKey, ResolutionID: run.ResolutionID,
			Topic: need.Topic, TopicKey: need.TopicKey, Question: need.Question, Reason: need.Reason, Status: need.Status, Hits: hits})
		if err != nil {
			return err
		}
		need.ID, need.CreatedAt = idString(row.ID), row.CreatedAt.Time
		return s.event(ctx, tx, run.ID, api.AgentContextEventNeed, run.ResolutionID, "", 0, need.Topic)
	})
	return need, err
}

func (s *Store) searchNeed(ctx context.Context, accountID, resolutionID, topic string) ([]api.AgentContextSearchHit, string, error) {
	res, err := s.Resolution(ctx, accountID, resolutionID)
	if errors.Is(err, ErrNotFound) {
		return nil, api.AgentContextNeedOpen, nil
	}
	if err != nil {
		return nil, "", err
	}
	docs, _, err := s.Docs(ctx, accountID, res)
	if err != nil {
		return nil, "", err
	}
	found, err := agentcontext.Search(topic, docs, api.AgentContextNeedHitsMax)
	if err != nil {
		// A topic search cannot run (no searchable words): leave it open.
		return nil, api.AgentContextNeedOpen, nil //nolint:nilerr // an unsearchable topic is still a need.
	}
	status := api.AgentContextNeedOpen
	hits := make([]api.AgentContextSearchHit, 0, len(found))
	for _, h := range found {
		if h.AllTerms {
			status = api.AgentContextNeedAnsweredBySearch
		}
		hits = append(hits, api.AgentContextSearchHit{Path: h.Path, Line: h.Line, Text: h.Text, MatchedTerms: h.Matched})
	}
	return hits, status, nil
}

// ListNeeds groups the account's needs by topic: open ones by default,
// one status, or every status with "all".
func (s *Store) ListNeeds(ctx context.Context, accountID, status string) ([]api.AgentContextNeedGroup, error) {
	acct, err := id(accountID)
	if err != nil {
		return nil, err
	}
	if status == "" {
		status = api.AgentContextNeedOpen
	}
	rows, err := s.q.NeedGroups(ctx, s.pool, sqlc.NeedGroupsParams{AccountID: acct, AllStatuses: status == "all", Status: status,
		Lim: api.AgentContextNeedGroupsMax})
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentContextNeedGroup, 0, len(rows))
	for _, r := range rows {
		g := api.AgentContextNeedGroup{TopicKey: r.TopicKey, Topic: r.Topic, Status: r.Status, Count: int(r.Needs), Runs: int(r.Runs),
			Questions: append([]string{}, r.Questions...), FirstAt: r.FirstAt.Time, LastAt: r.LastAt.Time}
		if r.AnswerPackage != "" {
			g.Context, g.Path = api.AgentContextRefString(r.AnswerPackage, int(r.AnswerVersion)), r.AnswerPath
		}
		out = append(out, g)
	}
	return out, nil
}

// AnswerNeeds adds an answer to path in a draft version of a package
// (never live without a promote) and marks every open need of the topic
// answered.
func (s *Store) AnswerNeeds(ctx context.Context, accountID string, plan api.Plan, req api.AgentContextNeedAnswerRequest) (api.AgentContextNeedAnswerResult, error) {
	key := agentcontext.TopicKey(req.Topic)
	if key == "" {
		return api.AgentContextNeedAnswerResult{}, invalid("", "topic must hold a letter or digit")
	}
	if !agentcontext.ValidName(req.Context) {
		return api.AgentContextNeedAnswerResult{}, invalid("", "context must name a package")
	}
	if err := agentcontext.CheckEditPath(req.Path); err != nil {
		return api.AgentContextNeedAnswerResult{}, err
	}
	if err := checkText("answer", req.Answer, 1, api.AgentContextAnswerMaxBytes); err != nil {
		return api.AgentContextNeedAnswerResult{}, err
	}
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextNeedAnswerResult{}, err
	}
	groups, err := s.q.NeedGroups(ctx, s.pool, sqlc.NeedGroupsParams{AccountID: acct, Status: api.AgentContextNeedOpen, Lim: api.AgentContextNeedGroupsMax})
	if err != nil {
		return api.AgentContextNeedAnswerResult{}, err
	}
	topic := ""
	for _, g := range groups {
		if g.TopicKey == key {
			topic = g.Topic
		}
	}
	if topic == "" {
		return api.AgentContextNeedAnswerResult{}, ErrNoOpenNeeds
	}
	v, base, err := s.draft(ctx, accountID, plan, req.Context, "answers need: "+topic, func(files map[string][]byte) error {
		files[req.Path] = agentcontext.AppendSection(files[req.Path], topic, req.Answer)
		return nil
	})
	if err != nil {
		return api.AgentContextNeedAnswerResult{}, err
	}
	pkg, _, err := s.pkg(ctx, s.pool, accountID, req.Context)
	if err != nil {
		return api.AgentContextNeedAnswerResult{}, err
	}
	// The answer is a proposal too, so it can become a pull request.
	proposal, err := s.q.InsertProposal(ctx, s.pool, sqlc.InsertProposalParams{AccountID: acct, PackageID: pkg.ID, BaseVersion: int32(base),
		Version: pgtype.Int4{Int32: int32(v.Version), Valid: true}, Status: api.AgentContextProposalReady, Correction: req.Answer, Path: req.Path})
	if err != nil {
		return api.AgentContextNeedAnswerResult{}, err
	}
	n, err := s.q.AnswerNeeds(ctx, s.pool, sqlc.AnswerNeedsParams{AnswerPackage: req.Context, AnswerVersion: int32(v.Version),
		AnswerPath: req.Path, AccountID: acct, TopicKey: key})
	return api.AgentContextNeedAnswerResult{Version: v, Answered: int(n), Proposal: idString(proposal.ID)}, err
}

// DismissNeeds closes every open need of a topic without an answer.
func (s *Store) DismissNeeds(ctx context.Context, accountID, topic string) (int, error) {
	key := agentcontext.TopicKey(topic)
	if key == "" {
		return 0, invalid("", "topic must hold a letter or digit")
	}
	acct, err := id(accountID)
	if err != nil {
		return 0, err
	}
	n, err := s.q.DismissNeeds(ctx, s.pool, sqlc.DismissNeedsParams{AccountID: acct, TopicKey: key})
	if err == nil && n == 0 {
		err = ErrNoOpenNeeds
	}
	return int(n), err
}

// SweepNeeds deletes up to batch needs older than
// api.AgentContextNeedRetentionDays.
func (s *Store) SweepNeeds(ctx context.Context, now time.Time, batch int) (int64, error) {
	cutoff := now.Add(-time.Duration(api.AgentContextNeedRetentionDays) * 24 * time.Hour)
	return s.q.SweepNeeds(ctx, s.pool, sqlc.SweepNeedsParams{Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true}, Batch: int32(batch)})
}

// draft pushes the package's live version with edit applied as a new
// version that is not live, and returns it with the live version it was
// made from.
func (s *Store) draft(ctx context.Context, accountID string, plan api.Plan, name, note string, edit func(map[string][]byte) error) (api.AgentContextVersion, int, error) {
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextVersion{}, 0, err
	}
	pkg, err := s.q.PackageByName(ctx, s.pool, sqlc.PackageByNameParams{AccountID: acct, Name: name})
	if err != nil {
		return api.AgentContextVersion{}, 0, notFound(err)
	}
	if !pkg.LiveVersion.Valid {
		return api.AgentContextVersion{}, 0, ErrNotFound
	}
	base := int(pkg.LiveVersion.Int32)
	files, manifest, err := s.versionFiles(ctx, pkg.ID, base)
	if err != nil {
		return api.AgentContextVersion{}, 0, err
	}
	if err := edit(files); err != nil {
		return api.AgentContextVersion{}, 0, err
	}
	b, err := agentcontext.EditBundle(manifest, files)
	if err != nil {
		return api.AgentContextVersion{}, 0, err
	}
	if len(note) > api.AgentContextNoteMaxLen {
		note = note[:api.AgentContextNoteMaxLen]
		for !utf8.ValidString(note) {
			note = note[:len(note)-1]
		}
	}
	res, err := s.Push(ctx, accountID, plan, b, note, false)
	return res.Version, base, err
}

// versionFiles returns every file of a version with its text, and its
// manifest.
func (s *Store) versionFiles(ctx context.Context, pkgID pgtype.UUID, version int) (map[string][]byte, agentcontext.Manifest, error) {
	row, err := s.q.GetVersion(ctx, s.pool, sqlc.GetVersionParams{PackageID: pkgID, Version: int32(version)})
	if err != nil {
		return nil, agentcontext.Manifest{}, notFound(err)
	}
	var m agentcontext.Manifest
	if err := json.Unmarshal(row.Manifest, &m); err != nil {
		return nil, m, err
	}
	bodies, err := s.q.VersionBodies(ctx, s.pool, sqlc.VersionBodiesParams{PackageID: pkgID, Version: int32(version)})
	if err != nil {
		return nil, m, err
	}
	files := make(map[string][]byte, len(bodies))
	for _, b := range bodies {
		files[b.Path] = b.Body
	}
	return files, m, nil
}
