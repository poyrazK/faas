package agentcontent_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261222121500 amendment 1 — recorded content is redacted before it is
// bounded, whatever shape it has, and stays readable.

var awsKey = "AKIA" + strings.Repeat("Q", 16)

func TestText(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"plain":                 {"list the open issues", "list the open issues"},
		"key":                   {"use " + awsKey + " now", "use [REDACTED:aws_access_key] now"},
		"email":                 {"mail jo@example.com", "mail [REDACTED:email]"},
		"card":                  {"pay 4111 1111 1111 1111", "pay [REDACTED:payment_card]"},
		"connection string":     {"postgres://app:hunter2@db/x", "postgres://app:[REDACTED:url_credentials]@db/x"},
		"addresses and ids":     {"10.0.0.2 at 1766400000000000000", "10.0.0.2 at 1766400000000000000"},
		"escaped newline":       {`{"cmd":"x\n4111111111111111"}`, `{"cmd":"x\n[REDACTED:payment_card]"}`},
		"secret-named key":      {`{"db_password":"plain words","n":1}`, `{"db_password":"[REDACTED:secret_value]","n":1}`},
		"header keeps the rest": {`{"a":"Authorization: Basic abc\nnext","z":"kept"}`, `{"a":"Authorization: [REDACTED:authorization]\nnext","z":"kept"}`},
		"token count is kept":   {`{"max_tokens":5,"html":"<b>"}`, `{"html":"<b>","max_tokens":5}`},
		"card as a number":      {`{"pan":4111111111111111}`, `{"pan":"[REDACTED:payment_card]"}`},
		"unstorable bytes":      {"a\x00b\xff", "ab"},
	} {
		if got := agentcontent.Text(tc.in); got.Text != tc.want || got.Truncated {
			t.Errorf("%s: %q, want %q", name, got.Text, tc.want)
		}
	}
	blob := strings.Repeat("QUJD", 2000)
	raw, _ := json.Marshal(map[string]string{"data": blob, "url": "data:image/png;base64,QUJD"})
	if got := agentcontent.Text(string(raw)).Text; got != `{"data":"[8000 bytes of data]","url":"[26 bytes of data]"}` {
		t.Errorf("file data %q", got)
	}
}

func TestBounds(t *testing.T) {
	// The key straddles the bound: it is replaced, never cut in half.
	pad := strings.Repeat("word ", api.AgentRunContentPartMaxBytes/5-2)
	got := agentcontent.Text(pad + awsKey + strings.Repeat(" tail", 100))
	if !got.Truncated || len(got.Text) > api.AgentRunContentPartMaxBytes || strings.Contains(got.Text, "AKIA") {
		t.Errorf("start: %d bytes, truncated=%v, ends %q", len(got.Text), got.Truncated, got.Text[len(got.Text)-30:])
	}
	got = agentcontent.Tail(strings.Repeat("old ", 20_000)+"the end", false)
	if !got.Truncated || len(got.Text) > api.AgentRunContentPartMaxBytes || !strings.HasSuffix(got.Text, "the end") {
		t.Errorf("tail: %d bytes, truncated=%v", len(got.Text), got.Truncated)
	}
	if got := agentcontent.Tail("short", true); !got.Truncated || got.Text != "short" {
		t.Errorf("a tail after a cut: %+v", got)
	}
}

func TestDayLimitsCoverEveryPlan(t *testing.T) {
	plans, limits := agentcontent.DayLimits()
	if len(plans) != len(api.Plans) || len(limits) != len(plans) || limits[0] != 0 {
		t.Fatalf("%v %v", plans, limits)
	}
}
