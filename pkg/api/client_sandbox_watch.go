package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// SandboxWatchEvent is one files:watch "change" event (ADR-20261212122259).
type SandboxWatchEvent struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	IsDir bool   `json:"is_dir,omitempty"`
}

// SandboxWatchEnd is how a files:watch stream ended: its "end" event.
type SandboxWatchEnd struct {
	Reason  string `json:"reason"`
	Events  int64  `json:"events"`
	Dropped int64  `json:"dropped,omitempty"`
}

// SandboxWatchHandlers receive a watch's events; any may be nil.
type SandboxWatchHandlers struct {
	Ready   func()
	Change  func(SandboxWatchEvent)
	Dropped func(n int)
}

// WatchSandboxFiles streams a workspace directory's changes until the
// watch ends (its "end" event), fails (its "error" event, as an APIError)
// or ctx ends. timeoutMillis 0 watches as long as the plan lets one command
// run. A passive watch (ADR-20261218140941 slice 4) is not session
// activity: it never resumes, thaws or keeps the session awake, and the
// session's freeze or pause ends or refuses it.
func (c *Client) WatchSandboxFiles(ctx context.Context, id, token, path string, recursive, passive bool, timeoutMillis int64,
	h SandboxWatchHandlers) (SandboxWatchEnd, error) {
	client := *c
	streaming := *c.uploadHTTP()
	streaming.Timeout = 0 // the stream lasts as long as the watch
	client.http, client.deployHTTP = &streaming, nil
	q := url.Values{"path": {path}, "timeout_ms": {strconv.FormatInt(timeoutMillis, 10)}}
	if recursive {
		q.Set("recursive", "true")
	}
	if passive {
		q.Set("passive", "true")
	}
	res, err := client.sandboxRaw(ctx, id, token, http.MethodGet, "/files:watch", q, nil, "")
	if err != nil {
		return SandboxWatchEnd{}, err
	}
	defer func() { _ = res.Body.Close() }()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var event string
	var data bytes.Buffer
	for sc.Scan() {
		line := sc.Bytes()
		switch {
		case len(line) == 0:
			end, done, err := dispatchSandboxWatch(event, data.Bytes(), h)
			if done || err != nil {
				return end, err
			}
			event = ""
			data.Reset()
		case line[0] == ':':
		case bytes.HasPrefix(line, []byte("event:")):
			event = string(bytes.TrimSpace(line[len("event:"):]))
		case bytes.HasPrefix(line, []byte("data:")):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.Write(bytes.TrimPrefix(line[len("data:"):], []byte(" ")))
		}
	}
	if err := sc.Err(); err != nil {
		return SandboxWatchEnd{}, fmt.Errorf("the watch stream broke: %w", err)
	}
	return SandboxWatchEnd{}, errors.New("the watch stream ended without its end event")
}

func dispatchSandboxWatch(event string, data []byte, h SandboxWatchHandlers) (SandboxWatchEnd, bool, error) {
	switch event {
	case "ready":
		if h.Ready != nil {
			h.Ready()
		}
	case "change":
		var ev SandboxWatchEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return SandboxWatchEnd{}, true, fmt.Errorf("unreadable watch event: %w", err)
		}
		if h.Change != nil {
			h.Change(ev)
		}
	case "dropped":
		var d struct {
			Dropped   int `json:"dropped"`
			Unwatched int `json:"unwatched"`
		}
		_ = json.Unmarshal(data, &d)
		if h.Dropped != nil {
			h.Dropped(d.Dropped + d.Unwatched)
		}
	case "end":
		var end SandboxWatchEnd
		_ = json.Unmarshal(data, &end)
		return end, true, nil
	case "error":
		var p Problem
		if err := json.Unmarshal(data, &p); err != nil {
			return SandboxWatchEnd{}, true, fmt.Errorf("unreadable watch error: %w", err)
		}
		return SandboxWatchEnd{}, true, &APIError{Problem: p}
	}
	return SandboxWatchEnd{}, false, nil
}
