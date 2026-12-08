package datamove

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
)

// Endpoint is one REST API a read replays against, with the key an
// anonymous client sends (Supabase's anon key, the Data API's publishable
// key).
type Endpoint struct {
	URL, Key string
}

// ReadCheck compares one anonymous read on both APIs.
type ReadCheck struct {
	Table  string `json:"table"`
	Source int    `json:"source_status"`
	Target int    `json:"target_status"`
	Rows   int    `json:"rows"`
	Match  bool   `json:"match"`
}

// CompareReads sends the same anonymous request for the first rows of each
// table moved from public, ordered by its key, to both APIs, and compares
// the answers: same status, same rows. It checks that clients see the same
// data and that anonymous access is translated alike; a table neither side
// shows anonymously matches with no rows.
func CompareReads(ctx context.Context, httpc *http.Client, source, target Endpoint, tables []Table, limit int) ([]ReadCheck, error) {
	var out []ReadCheck
	for _, t := range tables {
		if t.Schema != "public" || len(t.Key) == 0 {
			continue
		}
		query := url.Values{"select": {"*"}, "order": {strings.Join(t.Key, ",")}, "limit": {fmt.Sprint(limit)}}
		path := "/rest/v1/" + url.PathEscape(t.Name) + "?" + query.Encode()
		c := ReadCheck{Table: t.String()}
		var a, b any
		var err error
		if c.Source, a, err = getJSON(ctx, httpc, source, path); err != nil {
			return nil, fmt.Errorf("read %s from the source API: %w", t, err)
		}
		if c.Target, b, err = getJSON(ctx, httpc, target, path); err != nil {
			return nil, fmt.Errorf("read %s from the Data API: %w", t, err)
		}
		rows, _ := a.([]any)
		c.Rows = len(rows)
		// Refusals compare by status only: the two APIs word errors apart.
		c.Match = c.Source == c.Target && (c.Source != http.StatusOK || reflect.DeepEqual(a, b))
		out = append(out, c)
	}
	return out, nil
}

func getJSON(ctx context.Context, httpc *http.Client, e Endpoint, path string) (int, any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(e.URL, "/")+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("apikey", e.Key)
	req.Header.Set("Accept", "application/json")
	resp, err := httpc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return resp.StatusCode, nil, nil
	}
	var body any
	dec := json.NewDecoder(io.LimitReader(resp.Body, 16<<20))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		return resp.StatusCode, nil, fmt.Errorf("the answer is not JSON: %w", err)
	}
	return resp.StatusCode, body, nil
}
