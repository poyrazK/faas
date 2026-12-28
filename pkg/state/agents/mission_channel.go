package agents

// ADR-20261218143724 slice 4: the mission channel. Any thread of the
// mission's own organization can post to, read and subscribe to its
// topics. An outside member (slice 3b) is limited to the "members" topics
// its own handoff shares with it, while that handoff is open.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

const (
	TopicOrganization = "organization"
	TopicMembers      = "members"
)

var (
	topicName = regexp.MustCompile(`^[a-z0-9-]{1,48}$`)
	// ErrTopicAudience is a post or subscription naming another audience
	// than the topic was created with.
	ErrTopicAudience = errors.New("the topic exists with a different audience")
	// ErrMissionPostConflict is a post retried with the same call ID and
	// different content.
	ErrMissionPostConflict = errors.New("mission post call ID reused with different content")
)

// ValidTopic reports whether a name is a valid topic name.
func ValidTopic(name string) bool { return topicName.MatchString(name) }

// MissionPost is one immutable channel post.
type MissionPost struct {
	Seq       int64           `json:"seq"`
	Topic     string          `json:"topic"`
	App       string          `json:"app,omitempty"`
	Thread    string          `json:"thread_id,omitempty"`
	Body      json.RawMessage `json:"body"`
	Artifacts []string        `json:"artifacts,omitempty"`
	At        time.Time       `json:"at"`
}

// MissionPostIn is a post from a member thread.
type MissionPostIn struct {
	Owner           EventOwner
	CallID          string
	Topic, Audience string
	Body            json.RawMessage
	Artifacts       []string
}

// MissionWakeup is a due subscription: the thread to wake and the latest
// post on its topic.
type MissionWakeup struct {
	MissionID, Topic string
	Owner            EventOwner
	IssuedAt         time.Time
	ToolCallID       string
	Seq              int64
}

func postRow(r sqlc.AgentMissionPost) MissionPost {
	return MissionPost{Seq: r.Seq, Topic: r.Topic, App: r.App, Thread: r.ThreadID, Body: r.Body,
		Artifacts: r.Artifacts, At: r.CreatedAt.Time.UTC()}
}

// outsideScope reports whether the calling thread is an outside member
// and, if so, the topics it may use now. Access is rechecked on every
// call: it ends when the sharing handoff finishes or its listing or
// allowance is revoked.
func (s *Store) outsideScope(ctx context.Context, o EventOwner, now time.Time) (bool, []string, error) {
	t, err := s.q.AgentMissionThread(ctx, s.pool, sqlc.AgentMissionThreadParams{EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, ErrNotFound
	}
	if err != nil || !t.Outside {
		return false, nil, err
	}
	if !t.HandoffID.Valid {
		return true, []string{}, nil
	}
	h, err := s.Handoff(ctx, o, t.HandoffID.String(), now)
	switch {
	case errors.Is(err, ErrNotFound):
		return true, []string{}, nil
	case err != nil:
		return true, nil, err
	case !h.OtherAccount || !h.FinishedAt.IsZero():
		return true, []string{}, nil
	}
	return true, nonNil(h.ShareTopics), nil
}

func checkTopicAccess(outside bool, topics []string, topic, audience string) error {
	if outside && (!slices.Contains(topics, topic) || audience != "" && audience != TopicMembers) {
		return ErrTopicAccess
	}
	return nil
}

// MissionWakeupAllowed reports whether a subscribed thread may still be
// woken on its topic.
func (s *Store) MissionWakeupAllowed(ctx context.Context, w MissionWakeup, now time.Time) (bool, error) {
	outside, topics, err := s.outsideScope(ctx, w.Owner, now)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil && checkTopicAccess(outside, topics, w.Topic, "") == nil, err
}

// openMemberMission locks the calling thread's open mission.
func (s *Store) openMemberMission(ctx context.Context, tx pgx.Tx, o EventOwner, now time.Time) (sqlc.AgentMissionThread, sqlc.AgentMission, error) {
	t, err := s.q.AgentMissionThread(ctx, tx, sqlc.AgentMissionThreadParams{EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID})
	if errors.Is(err, pgx.ErrNoRows) {
		return t, sqlc.AgentMission{}, ErrNotFound
	}
	if err != nil {
		return t, sqlc.AgentMission{}, err
	}
	m, err := s.q.LockAgentMission(ctx, tx, t.MissionID)
	if err != nil {
		return t, m, err
	}
	if m.State != MissionOpen || !now.Before(m.DeadlineAt.Time) {
		return t, m, ErrMissionClosed
	}
	return t, m, nil
}

func (s *Store) ensureTopic(ctx context.Context, tx pgx.Tx, mission pgtype.UUID, name, audience string, now time.Time) (sqlc.EnsureAgentMissionTopicRow, error) {
	want := audience
	if want == "" {
		want = TopicOrganization
	}
	t, err := s.q.EnsureAgentMissionTopic(ctx, tx, sqlc.EnsureAgentMissionTopicParams{MissionID: mission, Name: name, Audience: want,
		At: eventTime(now), MaxTopics: api.AgentMissionTopicsMax})
	if errors.Is(err, pgx.ErrNoRows) {
		return t, &LimitError{Limit: "AgentMissionTopicsMax", Max: api.AgentMissionTopicsMax, Observed: api.AgentMissionTopicsMax + 1}
	}
	if err == nil && audience != "" && t.Audience != audience {
		return t, ErrTopicAudience
	}
	return t, err
}

// PostToMission appends a post. A retry with the same call ID returns the
// original post.
func (s *Store) PostToMission(ctx context.Context, in MissionPostIn, now time.Time) (MissionPost, error) {
	o := in.Owner
	var out MissionPost
	outside, topics, err := s.outsideScope(ctx, o, now)
	if err != nil {
		return out, err
	}
	if err := checkTopicAccess(outside, topics, in.Topic, in.Audience); err != nil {
		return out, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, m, err := s.openMemberMission(ctx, tx, o, now)
		if err != nil {
			return err
		}
		prev, err := s.q.AgentMissionPostByCall(ctx, tx, sqlc.AgentMissionPostByCallParams{
			EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID, CallID: in.CallID})
		if err == nil {
			out = postRow(prev)
			if prev.MissionID != m.ID || prev.Topic != in.Topic || !jsonEqual(prev.Body, in.Body) || !slices.Equal(prev.Artifacts, nonNil(in.Artifacts)) {
				return ErrMissionPostConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if posts := m.Posts + m.TaskPosts; posts >= api.AgentMissionPostsMax {
			return &LimitError{Limit: "AgentMissionPostsMax", Max: api.AgentMissionPostsMax, Observed: int(posts) + 1}
		}
		if _, err := s.ensureTopic(ctx, tx, m.ID, in.Topic, in.Audience, now); err != nil {
			return err
		}
		r, err := s.q.InsertAgentMissionPost(ctx, tx, sqlc.InsertAgentMissionPostParams{MissionID: m.ID, Topic: in.Topic, AppID: t.AppID,
			EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID, CallID: in.CallID, Body: in.Body,
			Artifacts: nonNil(in.Artifacts), At: eventTime(now)})
		out = postRow(r)
		return err
	})
	if outside {
		out.App, out.Thread = "", ""
	}
	return out, err
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return bytes.Equal(ja, jb)
}

// MissionPosts pages a mission's posts after a sequence number, on one
// topic or all. Reads are allowed after the mission closes.
// An outside member reads only its shared topics, without the posting
// app and thread: it never learns who else is in the mission.
func (s *Store) MissionPosts(ctx context.Context, o EventOwner, topic string, after int64, limit int, now time.Time) ([]MissionPost, error) {
	t, err := s.q.AgentMissionThread(ctx, s.pool, sqlc.AgentMissionThreadParams{EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	outside, topics, err := s.outsideScope(ctx, o, now)
	if err != nil {
		return nil, err
	}
	if topic != "" {
		if err := checkTopicAccess(outside, topics, topic, ""); err != nil {
			return nil, err
		}
	}
	if !outside {
		topics = nil
	}
	out, err := s.missionPosts(ctx, t.MissionID, topic, topics, after, limit)
	if outside {
		for i := range out {
			out[i].App, out[i].Thread = "", ""
		}
	}
	return out, err
}

func (s *Store) missionPosts(ctx context.Context, mission pgtype.UUID, topic string, topics []string, after int64, limit int) ([]MissionPost, error) {
	rows, err := s.q.AgentMissionPosts(ctx, s.pool, sqlc.AgentMissionPostsParams{MissionID: mission, Topic: topic, AfterSeq: after,
		Topics: topics, MaxRows: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]MissionPost, 0, len(rows))
	for _, r := range rows {
		out = append(out, postRow(r))
	}
	return out, nil
}

// SubscribeMission wakes the calling thread on new posts to a topic from
// other threads, starting after the topic's latest post.
func (s *Store) SubscribeMission(ctx context.Context, o EventOwner, issuedAt time.Time, callID, topic, audience string, now time.Time) (int64, error) {
	var last int64
	outside, topics, err := s.outsideScope(ctx, o, now)
	if err != nil {
		return 0, err
	}
	if err := checkTopicAccess(outside, topics, topic, audience); err != nil {
		return 0, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, m, err := s.openMemberMission(ctx, tx, o, now)
		if err != nil {
			return err
		}
		t, err := s.ensureTopic(ctx, tx, m.ID, topic, audience, now)
		if err != nil {
			return err
		}
		r, err := s.q.UpsertAgentMissionSubscription(ctx, tx, sqlc.UpsertAgentMissionSubscriptionParams{MissionID: m.ID, Topic: topic,
			EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID, AccountID: eventID(o.AccountID), IssuerOrg: o.IssuerOrg,
			IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision, IssuedAt: eventTime(issuedAt), ToolCallID: callID,
			LastSeq: t.LastSeq, At: eventTime(now)})
		last = r.NotifiedSeq
		return err
	})
	return last, err
}

// ClaimMissionWakeups leases due wake-ups for delivery.
func (s *Store) ClaimMissionWakeups(ctx context.Context, now time.Time, limit int32) ([]MissionWakeup, error) {
	rows, err := s.q.ClaimAgentMissionWakeups(ctx, s.pool, sqlc.ClaimAgentMissionWakeupsParams{AsOf: eventTime(now), MaxRows: limit})
	if err != nil {
		return nil, err
	}
	out := make([]MissionWakeup, 0, len(rows))
	for _, r := range rows {
		out = append(out, MissionWakeup{MissionID: r.MissionID.String(), Topic: r.Topic, IssuedAt: r.IssuedAt.Time.UTC(),
			ToolCallID: r.ToolCallID, Seq: r.DueSeq, Owner: EventOwner{AccountID: r.AccountID.String(), EndpointID: r.EndpointID.String(),
				ThreadID: r.ThreadID, IssuerOrg: r.IssuerOrg, IssuerAccount: r.IssuerAccount, IssuerRevision: r.IssuerRevision}})
	}
	return out, nil
}

// MarkMissionWakeup records a delivered wake-up. drop removes a
// subscription whose thread can no longer receive.
func (s *Store) MarkMissionWakeup(ctx context.Context, w MissionWakeup, drop bool, now time.Time) error {
	if drop {
		return s.q.DeleteAgentMissionSubscription(ctx, s.pool, sqlc.DeleteAgentMissionSubscriptionParams{MissionID: eventID(w.MissionID),
			Topic: w.Topic, EndpointID: eventID(w.Owner.EndpointID), ThreadID: w.Owner.ThreadID})
	}
	return s.q.MarkAgentMissionWakeup(ctx, s.pool, sqlc.MarkAgentMissionWakeupParams{Seq: w.Seq, AsOf: eventTime(now),
		MissionID: eventID(w.MissionID), Topic: w.Topic, EndpointID: eventID(w.Owner.EndpointID), ThreadID: w.Owner.ThreadID})
}

// AccountMissionPosts pages one of the account's missions' posts for its
// owner, on one topic or all.
func (s *Store) AccountMissionPosts(ctx context.Context, accountID, id, topic string, after int64, limit int) ([]MissionPost, error) {
	m, err := s.accountMission(ctx, s.pool, accountID, id)
	if err != nil {
		return nil, err
	}
	return s.missionPosts(ctx, m.ID, topic, nil, after, limit)
}
