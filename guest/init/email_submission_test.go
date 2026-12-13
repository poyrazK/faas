package main

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"net/textproto"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

type capturedEmail struct {
	req api.SendEmailRequest
	key string
}

func startTestEmailSubmission(t *testing.T, reply string) (string, func() []capturedEmail) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var mu sync.Mutex
	var got []capturedEmail
	submit := func(req api.SendEmailRequest, key string) string {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, capturedEmail{req: req, key: key})
		return reply
	}
	go serveEmailSubmission(ln, submit, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return ln.Addr().String(), func() []capturedEmail {
		mu.Lock()
		defer mu.Unlock()
		return append([]capturedEmail(nil), got...)
	}
}

const multipartEmail = "From: =?utf-8?q?J=C3=BCrgen?= <jurgen@example.com>\r\n" +
	"To: a@example.net\r\n" +
	"Subject: =?utf-8?b?SGVsbG8g8J+Riw==?=\r\n" +
	"Message-ID: <abc@example.com>\r\n" +
	"Reply-To: help@example.com\r\n" +
	"X-Mailer: ignored\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: multipart/alternative; boundary=b1\r\n" +
	"\r\n" +
	"--b1\r\n" +
	"Content-Type: text/plain; charset=utf-8\r\n" +
	"Content-Transfer-Encoding: quoted-printable\r\n" +
	"\r\n" +
	"Hi J=C3=BCrgen\r\n" +
	".leading dot\r\n" +
	"--b1\r\n" +
	"Content-Type: text/html; charset=utf-8\r\n" +
	"Content-Transfer-Encoding: base64\r\n" +
	"\r\n" +
	"PHA+SGk8L3A+\r\n" +
	"--b1--\r\n"

func TestEmailSubmissionSendsMultipartThroughSubmitter(t *testing.T) {
	addr, got := startTestEmailSubmission(t, "250 2.0.0 queued as m1")
	auth := smtp.PlainAuth("", "anything", "anything", "127.0.0.1")
	err := smtp.SendMail(addr, auth, "bounce@example.com", []string{"a@example.net", "hidden@example.org"}, []byte(multipartEmail))
	if err != nil {
		t.Fatalf("SendMail: %v", err)
	}
	sent := got()
	if len(sent) != 1 {
		t.Fatalf("submitted %d messages, want 1", len(sent))
	}
	want := api.SendEmailRequest{
		From:    `=?utf-8?q?J=C3=BCrgen?= <jurgen@example.com>`,
		To:      []string{"a@example.net", "hidden@example.org"},
		Subject: "Hello 👋",
		Text:    "Hi Jürgen\n.leading dot",
		HTML:    "<p>Hi</p>",
		Headers: map[string]string{"Reply-To": "help@example.com"},
	}
	if !reflect.DeepEqual(sent[0].req, want) {
		t.Fatalf("request = %#v\nwant %#v", sent[0].req, want)
	}
	if !strings.HasPrefix(sent[0].key, "smtp:") || len(sent[0].key) != len("smtp:")+32 {
		t.Fatalf("idempotency key = %q", sent[0].key)
	}
}

func TestEmailSubmissionRefusals(t *testing.T) {
	plain := "From: a@example.com\r\nSubject: s\r\n\r\nhello\r\n"
	tests := []struct {
		name  string
		data  string
		rcpts int
		want  string
	}{
		{name: "plain text", data: plain, rcpts: 1, want: "250"},
		{name: "html only", data: "From: a@example.com\r\nSubject: s\r\nContent-Type: text/html\r\n\r\n<p>x</p>\r\n", rcpts: 1, want: "554 5.6.0 a text/plain part is required"},
		{name: "attachment", rcpts: 1, want: "554 5.6.0 only text/plain and text/html parts are supported",
			data: "From: a@example.com\r\nSubject: s\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhi\r\n--b\r\nContent-Type: application/pdf\r\n\r\n%PDF\r\n--b--\r\n"},
		{name: "attachment disposition", rcpts: 1, want: "554 5.6.0 only text/plain",
			data: "From: a@example.com\r\nSubject: s\r\nContent-Type: multipart/alternative; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=a.txt\r\n\r\nhi\r\n--b--\r\n"},
		{name: "charset", rcpts: 1, want: "554 5.6.0 charset \"shift_jis\" is not supported",
			data: "From: a@example.com\r\nSubject: s\r\nContent-Type: text/plain; charset=shift_jis\r\n\r\nhi\r\n"},
		{name: "bad from", rcpts: 1, want: "554 5.6.0 the From header is not one valid address", data: "From: nope\r\nSubject: s\r\n\r\nhi\r\n"},
		{name: "too many recipients", data: plain, rcpts: api.InternalMailMaxRecipients + 1, want: "452 4.5.3 too many recipients"},
		{name: "too big", rcpts: 1, want: "552 5.3.4 message too big",
			data: "From: a@example.com\r\nSubject: s\r\n\r\n" + strings.Repeat("x", emailSubmissionMaxBytes) + "\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr, _ := startTestEmailSubmission(t, "250 2.0.0 queued")
			got := smtpConversation(t, addr, tt.rcpts, tt.data)
			if !strings.HasPrefix(got, tt.want) {
				t.Fatalf("reply = %q, want prefix %q", got, tt.want)
			}
		})
	}
}

// smtpConversation sends one message by hand and returns the first reply
// that is not 2xx/354, or the final reply after DATA.
func smtpConversation(t *testing.T, addr string, rcpts int, data string) string {
	t.Helper()
	conn, err := textproto.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	step := func(expect int, format string, args ...any) (string, bool) {
		id, err := conn.Cmd(format, args...)
		if err != nil {
			t.Fatal(err)
		}
		conn.StartResponse(id)
		defer conn.EndResponse(id)
		code, msg, err := conn.ReadResponse(expect)
		var protoErr *textproto.Error
		if err != nil && !errors.As(err, &protoErr) {
			t.Fatal(err)
		}
		return strings.TrimSpace(strings.Join([]string{strconv.Itoa(code), msg}, " ")), err == nil
	}
	if _, _, err := conn.ReadResponse(220); err != nil {
		t.Fatal(err)
	}
	if reply, ok := step(250, "EHLO test"); !ok {
		return reply
	}
	if reply, ok := step(250, "MAIL FROM:<a@example.com>"); !ok {
		return reply
	}
	for i := 0; i < rcpts; i++ {
		if reply, ok := step(250, "RCPT TO:<r%d@example.net>", i); !ok {
			return reply
		}
	}
	if reply, ok := step(354, "DATA"); !ok {
		return reply
	}
	w := conn.DotWriter()
	if _, err := io.WriteString(w, data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	code, msg, _ := conn.ReadResponse(0)
	return strconv.Itoa(code) + " " + msg
}

func TestEmailSubmissionAuthLogin(t *testing.T) {
	addr, _ := startTestEmailSubmission(t, "250 2.0.0 queued")
	conn, err := textproto.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, _, err := conn.ReadResponse(220); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		line string
		code int
	}{{"AUTH LOGIN", 334}, {"dXNlcg==", 334}, {"cGFzcw==", 235}, {"AUTH CRAM-MD5", 504}, {"STARTTLS", 502}, {"QUIT", 221}} {
		if err := conn.PrintfLine("%s", step.line); err != nil {
			t.Fatal(err)
		}
		if _, _, err := conn.ReadResponse(step.code); err != nil {
			t.Fatalf("%s: %v", step.line, err)
		}
	}
}

func TestEmailSubmissionReply(t *testing.T) {
	tests := []struct {
		status int
		body   string
		want   string
	}{
		{202, `{"id":"m1"}`, "250 2.0.0 queued as m1"},
		{403, `{"code":"email_binding_missing","detail":"bind the app"}`, "550 5.7.1 email_binding_missing: bind the app"},
		{402, `{"code":"email_plan_required"}`, "550 5.7.1 email_plan_required"},
		{429, `{"code":"email_daily_limit","detail":"try later"}`, "451 4.7.1 email_daily_limit: try later"},
		{401, `{"code":"unauthorized"}`, "451 4.3.0 unauthorized"},
		{503, `not json`, "451 4.3.0 Gregale email refused the message"},
		{400, "{\"code\":\"invalid\",\"detail\":\"bad\\r\\nline\"}", "554 5.6.0 invalid: bad  line"},
	}
	for _, tt := range tests {
		if got := emailSubmissionReply(tt.status, []byte(tt.body)); got != tt.want {
			t.Errorf("reply(%d, %s) = %q, want %q", tt.status, tt.body, got, tt.want)
		}
	}
}

func TestEmailAPISubmitterPostsWithWorkloadToken(t *testing.T) {
	var gotAuth, gotKey, gotPath string
	var gotReq api.SendEmailRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotKey, gotPath = r.Header.Get("Authorization"), r.Header.Get("Idempotency-Key"), r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotReq)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"m9"}`))
	}))
	defer srv.Close()
	var audiences []string
	s := &emailAPISubmitter{
		url: srv.URL + "/v1/email",
		token: func(audience string) (string, error) {
			audiences = append(audiences, audience)
			return "tok", nil
		},
		client:     srv.Client(),
		generation: func() uint64 { return 0 },
	}
	req := api.SendEmailRequest{From: "a@example.com", To: []string{"b@example.net"}, Subject: "s", Text: "t"}
	if got := s.submit(req, "smtp:k"); got != "250 2.0.0 queued as m9" {
		t.Fatalf("reply = %q", got)
	}
	if gotAuth != "Bearer tok" || gotKey != "smtp:k" || gotPath != "/v1/email/messages" || !reflect.DeepEqual(gotReq, req) {
		t.Fatalf("auth=%q key=%q path=%q req=%#v", gotAuth, gotKey, gotPath, gotReq)
	}
	if !reflect.DeepEqual(audiences, []string{emailSubmissionAudience}) {
		t.Fatalf("audiences = %v", audiences)
	}
	s.token = func(string) (string, error) { return "", errors.New("no vsock") }
	if got := s.submit(req, ""); !strings.HasPrefix(got, "451 ") {
		t.Fatalf("identity failure reply = %q, want 451", got)
	}
}

func TestEmailSubmissionKeyCoversEnvelope(t *testing.T) {
	first := emailSubmissionKey("<m1@example.com>", "a@example.com", []string{"x@example.net", "y@example.net"})
	tests := []struct {
		name  string
		key   string
		equal bool
	}{
		{"same envelope in another order", emailSubmissionKey("<m1@example.com>", "A@example.com", []string{"Y@example.net", "x@example.net"}), true},
		{"second transaction of the same message", emailSubmissionKey("<m1@example.com>", "a@example.com", []string{"z@example.net"}), false},
		{"another sender", emailSubmissionKey("<m1@example.com>", "b@example.com", []string{"x@example.net", "y@example.net"}), false},
		{"another message", emailSubmissionKey("<m2@example.com>", "a@example.com", []string{"x@example.net", "y@example.net"}), false},
	}
	for _, tt := range tests {
		if (tt.key == first) != tt.equal {
			t.Errorf("%s: key %q vs %q, equal want %v", tt.name, tt.key, first, tt.equal)
		}
	}
	if emailSubmissionKey("  ", "a@example.com", nil) != "" {
		t.Error("a message without Message-ID must have no key")
	}
}
