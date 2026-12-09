package internalmail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CloudflareKeys publishes customer DKIM keys as TXT records through
// Cloudflare's v4 API (ADR-20261209094951 §3). The token needs Zone > DNS:
// Edit on the key zone only. Cloudflare cannot scope a token below a zone,
// so the key zone should be a zone of its own; PublishTXT also refuses any
// name outside Suffixes, so a bug cannot write elsewhere in the zone.
type CloudflareKeys struct {
	BaseURL string
	ZoneID  string
	Token   string
	// Suffixes are the only DNS names PublishTXT writes under.
	Suffixes []string
	Client   *http.Client
}

// CloudflareAPI is Cloudflare's v4 API root.
const CloudflareAPI = "https://api.cloudflare.com/client/v4"

const dkimRecordComment = "gregale customer email DKIM key (maild)"

type cfKeyRecord struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

type cfKeyEnvelope struct {
	Success bool                 `json:"success"`
	Errors  []struct{ Code int } `json:"errors"`
	Result  json.RawMessage      `json:"result"`
}

// PublishTXT creates name's TXT record, or replaces it when its content
// differs. Repeating it with the same value changes nothing.
func (c *CloudflareKeys) PublishTXT(ctx context.Context, name, value string) error {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	if c == nil || c.ZoneID == "" || c.Token == "" || !c.allows(name) {
		return ErrInvalid
	}
	var existing []cfKeyRecord
	q := url.Values{"type": {"TXT"}, "name": {name}}
	if err := c.do(ctx, http.MethodGet, "/dns_records?"+q.Encode(), nil, &existing); err != nil {
		return err
	}
	body := map[string]any{"type": "TXT", "name": name, "content": value, "ttl": 300, "comment": dkimRecordComment}
	switch len(existing) {
	case 0:
		return c.do(ctx, http.MethodPost, "/dns_records", body, nil)
	case 1:
		if strings.Trim(existing[0].Content, `"`) == value {
			return nil
		}
		return c.do(ctx, http.MethodPut, "/dns_records/"+url.PathEscape(existing[0].ID), body, nil)
	default:
		return errors.New("internal mail: more than one DKIM TXT record at the key name")
	}
}

func (c *CloudflareKeys) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	base := c.BaseURL
	if base == "" {
		base = CloudflareAPI
	}
	req, err := http.NewRequestWithContext(ctx, method, base+"/zones/"+url.PathEscape(c.ZoneID)+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("internal mail: Cloudflare DNS request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	var env cfKeyEnvelope
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env); err != nil || !env.Success {
		codes := make([]string, 0, len(env.Errors))
		for _, e := range env.Errors {
			codes = append(codes, fmt.Sprint(e.Code))
		}
		return fmt.Errorf("internal mail: Cloudflare DNS %s refused: status %d codes [%s]", method, resp.StatusCode, strings.Join(codes, ","))
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// allows reports whether name lies strictly under one of the suffixes.
func (c *CloudflareKeys) allows(name string) bool {
	for _, suffix := range c.Suffixes {
		if suffix != "" && strings.HasSuffix(name, "."+strings.ToLower(suffix)) {
			return true
		}
	}
	return false
}
