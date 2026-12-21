package api

import (
	"net/url"
	"strconv"

	"github.com/google/uuid"
)

const PreviewBuildLogPageSize = 16

// Cursor sequences are decimal strings so JavaScript clients retain every bit
// of the database sequence. Zero starts at the oldest retained build line.
type PreviewBuildLogCursor struct {
	BuildID  string `json:"build_id,omitempty"`
	AfterSeq string `json:"after_seq,omitempty"`
}

func (c PreviewBuildLogCursor) Valid() bool {
	_, ok := previewLogSequence(c.AfterSeq)
	return ValidDeploymentResponseCheckID(c.BuildID) && ok
}

func (c PreviewBuildLogCursor) Sequence() int64 {
	seq, _ := previewLogSequence(c.AfterSeq)
	return seq
}

func (c PreviewBuildLogCursor) addQuery(q url.Values) {
	if c != (PreviewBuildLogCursor{}) {
		q.Set("build_id", c.BuildID)
		q.Set("after_seq", c.AfterSeq)
	}
}

type PreviewBuildLogLine struct {
	Seq       string `json:"seq"`
	Line      string `json:"line"`
	Truncated bool   `json:"truncated,omitempty"`
}

type PreviewBuildLogPage struct {
	BuildID      string                `json:"build_id"`
	Status       string                `json:"status"`
	Lines        []PreviewBuildLogLine `json:"lines"`
	AfterSeq     string                `json:"after_seq"`
	NextAfterSeq string                `json:"next_after_seq"`
	More         bool                  `json:"more"`
}

const (
	PreviewBuildLogsAvailable   = "available"
	PreviewBuildLogsUnavailable = "unavailable"
)

// Matches checks identity, ordering, and a cursor that advances exactly to the
// final returned line. An unavailable build never advances the checkpoint.
func (p *PreviewBuildLogPage) Matches(c PreviewBuildLogCursor) bool {
	if p == nil || p.BuildID != c.BuildID || p.AfterSeq != c.AfterSeq || len(p.Lines) > PreviewBuildLogPageSize {
		return false
	}
	if p.Status == PreviewBuildLogsUnavailable {
		return len(p.Lines) == 0 && !p.More && p.NextAfterSeq == c.AfterSeq
	}
	if p.Status != PreviewBuildLogsAvailable || p.More && len(p.Lines) != PreviewBuildLogPageSize {
		return false
	}
	next, seq := c.AfterSeq, c.Sequence()
	for _, line := range p.Lines {
		n, ok := previewLogSequence(line.Seq)
		if !ok || n <= seq {
			return false
		}
		next, seq = line.Seq, n
	}
	return p.NextAfterSeq == next
}

func (p ReleasePreview) MatchesBuildLogCursor(c PreviewBuildLogCursor) bool {
	return c.Valid() && p.BuildLogPage.Matches(c) &&
		(p.BuildLogPage.Status != PreviewBuildLogsAvailable || p.BuildID == uuid.MustParse(c.BuildID).String())
}

func previewLogSequence(raw string) (int64, bool) {
	seq, err := strconv.ParseInt(raw, 10, 64)
	return seq, err == nil && seq >= 0 && strconv.FormatInt(seq, 10) == raw
}
