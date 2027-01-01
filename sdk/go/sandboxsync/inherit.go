package sandboxsync

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/gregale-dev/gregale-go/internal/wsync"
)

// inheritBase answers the record a session never synced with this directory
// starts from, and the session it belongs to (ADR-20261218140941 amendment
// 13): that of the session it was forked from, or whose checkpoint it
// started from. Without one synced here the record is empty.
func (s *session) inheritBase(ctx context.Context, stateDir, local, rel string, remote []wsync.Entry, dirs wsync.Dirs) (baseFile, string) {
	bases := map[string]baseFile{}
	from, exact, ok := wsync.InheritedFrom(s.id, func(id string) (wsync.Source, bool) {
		src, err := s.c.source(ctx, id)
		return src, err == nil
	}, func(id string) (time.Time, bool) {
		b := loadBase(BasePath(stateDir, id, local, rel), id, local, rel)
		bases[id] = b
		if b.SyncedAt == 0 {
			return time.Time{}, b.SandboxID != ""
		}
		return time.UnixMilli(b.SyncedAt), true
	})
	if !ok {
		return baseFile{}, ""
	}
	base := bases[from]
	if !exact {
		base.Entries = sortedIndex(wsync.InheritIndex(wsync.NewIndex(base.Entries), wsync.NewIndex(remote)))
		base.Dirs, base.GitHead = wsync.InheritDirs(base.Dirs, dirs), ""
	}
	return base, from
}

// source is the session id was started from, if any.
func (c *Client) source(ctx context.Context, id string) (wsync.Source, error) {
	var sb struct {
		ForkedFrom   string    `json:"forked_from"`
		CheckpointID string    `json:"checkpoint_id"`
		CreatedAt    time.Time `json:"created_at"`
	}
	offset, err := c.control(ctx, "/v1/sandboxes/"+url.PathEscape(id), &sb)
	if err != nil || (sb.ForkedFrom == "" && sb.CheckpointID == "") {
		return wsync.Source{}, err
	}
	if sb.ForkedFrom != "" {
		return wsync.Source{ID: sb.ForkedFrom, At: sb.CreatedAt.Add(-offset)}, nil
	}
	var cp struct {
		Source    string    `json:"source_sandbox_id"`
		CreatedAt time.Time `json:"created_at"`
	}
	offset, err = c.control(ctx, "/v1/sandbox-checkpoints/"+url.PathEscape(sb.CheckpointID), &cp)
	return wsync.Source{ID: cp.Source, At: cp.CreatedAt.Add(-offset)}, err
}

// control reads a control-plane resource, and how far the server's clock is
// ahead of this one.
func (c *Client) control(ctx context.Context, p string, out any) (time.Duration, error) {
	sent := time.Now()
	res, err := c.send(ctx, http.MethodGet, p, nil, c.APIKey, "", "application/json", nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = res.Body.Close() }()
	return wsync.ClockOffset(sent, time.Now(), res.Header.Get("Date")), json.NewDecoder(res.Body).Decode(out)
}
