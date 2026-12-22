package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/textproto"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// Private SMTP submission (ADR-20261209094951 §6, slice 7). An app whose
// environment has a keyless email binding (GREGALE_EMAIL_URL) can hand mail to
// guest-init on loopback, plain SMTP, any credentials. guest-init parses each
// message into the HTTP send request and posts it to apid with the
// instance's gregale:email workload token, so SMTP gets exactly the checks,
// limits and log of the HTTP API. Only text and HTML bodies are accepted.

const (
	emailSubmissionListenAddr = "127.0.0.1:587"
	// EmailSubmissionURL is stamped as GREGALE_SMTP_URL.
	EmailSubmissionURL = "smtp://" + emailSubmissionListenAddr
	// emailSubmissionMaxBytes bounds one DATA section. Bodies are capped at
	// api.InternalMailMaxBodyBytes after decoding; base64 and headers need room.
	emailSubmissionMaxBytes = 4 * api.InternalMailMaxBodyBytes
	emailSubmissionMaxConns = 16
	emailSubmissionIdle     = 5 * time.Minute
	emailSubmissionTimeout  = 30 * time.Second
	emailSubmissionAudience = "gregale:email"
	emailSubmissionHostname = "gregale"
)

// emailSubmissionHeaders are the message headers passed through to the send
// request; maild renders every other header itself.
var emailSubmissionHeaders = []string{"Reply-To", "In-Reply-To", "References", "List-Unsubscribe", "List-Unsubscribe-Post"}

// emailSubmitter posts one parsed message and returns the SMTP reply line.
type emailSubmitter func(req api.SendEmailRequest, idempotencyKey string) string

// emailAPISubmitter sends to apid's /v1/email/messages.
type emailAPISubmitter struct {
	url        string // GREGALE_EMAIL_URL, ending in /v1/email
	token      func(audience string) (string, error)
	client     *http.Client
	generation func() uint64

	mu  sync.Mutex
	gen uint64
}

// submit is bounded by the client's Timeout; the server is detached from
// any caller, so there is no context to inherit.
func (s *emailAPISubmitter) submit(req api.SendEmailRequest, idempotencyKey string) string {
	s.mu.Lock()
	if g := s.generation(); g != s.gen {
		// A restored copy: pooled connections did not survive the restore.
		s.client.CloseIdleConnections()
		s.gen = g
	}
	s.mu.Unlock()
	token, err := s.token(emailSubmissionAudience)
	if err != nil || token == "" {
		return "451 4.3.0 Gregale email is unavailable, try again"
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "554 5.6.0 message could not be encoded"
	}
	httpReq, err := http.NewRequest(http.MethodPost, s.url+"/messages", bytes.NewReader(body))
	if err != nil {
		return "451 4.3.0 Gregale email is unavailable, try again"
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Content-Type", "application/json")
	if idempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", idempotencyKey)
	}
	resp, err := s.client.Do(httpReq)
	if err != nil {
		return "451 4.3.0 Gregale email is unavailable, try again"
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return emailSubmissionReply(resp.StatusCode, raw)
}

// emailSubmissionReply maps apid's answer to an SMTP reply: retryable
// failures are 4xx so the app's mailer tries again, refusals are 5xx with
// apid's code and detail.
func emailSubmissionReply(status int, body []byte) string {
	var problem struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
		ID     string `json:"id"`
	}
	_ = json.Unmarshal(body, &problem)
	text := smtpText(problem.Code, problem.Detail)
	switch {
	case status >= 200 && status < 300:
		if problem.ID != "" {
			return "250 2.0.0 queued as " + smtpText(problem.ID, "")
		}
		return "250 2.0.0 queued"
	case status == http.StatusTooManyRequests:
		return "451 4.7.1 " + text
	case status == http.StatusUnauthorized, status == http.StatusRequestTimeout, status >= 500:
		return "451 4.3.0 " + text
	case status == http.StatusForbidden, status == http.StatusPaymentRequired:
		return "550 5.7.1 " + text
	default:
		return "554 5.6.0 " + text
	}
}

// smtpText keeps a reply on one printable ASCII line.
func smtpText(code, detail string) string {
	text := code
	if detail != "" {
		if text != "" {
			text += ": "
		}
		text += detail
	}
	if text == "" {
		text = "Gregale email refused the message"
	}
	var b strings.Builder
	for _, r := range text {
		if b.Len() >= 300 {
			break
		}
		if r < 0x20 || r > 0x7e {
			r = ' '
		}
		b.WriteRune(r)
	}
	return b.String()
}

// serveEmailSubmission accepts SMTP connections until ln closes.
func serveEmailSubmission(ln net.Listener, submit emailSubmitter, log *slog.Logger) {
	sem := make(chan struct{}, emailSubmissionMaxConns)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			log.Warn("email submission accept failed", "err", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		select {
		case sem <- struct{}{}:
			go func() {
				defer func() { <-sem }()
				serveEmailSubmissionConn(conn, submit)
			}()
		default:
			_, _ = conn.Write([]byte("421 4.3.2 too many connections, try again\r\n"))
			_ = conn.Close()
		}
	}
}

type smtpSession struct {
	conn   net.Conn
	text   *textproto.Conn
	submit emailSubmitter
	from   string
	mail   bool
	rcpts  []string
}

func serveEmailSubmissionConn(conn net.Conn, submit emailSubmitter) {
	defer func() { _ = conn.Close() }()
	s := &smtpSession{conn: conn, text: textproto.NewConn(conn), submit: submit}
	s.reply("220 " + emailSubmissionHostname + " ESMTP Gregale email submission")
	for {
		_ = conn.SetDeadline(time.Now().Add(emailSubmissionIdle))
		line, err := s.text.ReadLine()
		if err != nil {
			return
		}
		verb, arg, _ := strings.Cut(line, " ")
		if !s.command(strings.ToUpper(verb), strings.TrimSpace(arg)) {
			return
		}
	}
}

func (s *smtpSession) reply(line string) {
	_ = s.text.PrintfLine("%s", line)
}

func (s *smtpSession) reset() {
	s.from, s.mail, s.rcpts = "", false, nil
}

// command handles one SMTP command and reports whether to keep reading.
func (s *smtpSession) command(verb, arg string) bool {
	switch verb {
	case "EHLO":
		s.reset()
		s.reply("250-" + emailSubmissionHostname)
		s.reply("250-8BITMIME")
		s.reply("250-ENHANCEDSTATUSCODES")
		s.reply("250-SIZE " + strconv.Itoa(emailSubmissionMaxBytes))
		s.reply("250 AUTH PLAIN LOGIN")
	case "HELO":
		s.reset()
		s.reply("250 " + emailSubmissionHostname)
	case "AUTH":
		return s.auth(arg)
	case "MAIL":
		s.mailFrom(arg)
	case "RCPT":
		s.rcptTo(arg)
	case "DATA":
		return s.data()
	case "RSET":
		s.reset()
		s.reply("250 2.0.0 ok")
	case "NOOP":
		s.reply("250 2.0.0 ok")
	case "VRFY":
		s.reply("252 2.5.0 cannot verify")
	case "QUIT":
		s.reply("221 2.0.0 bye")
		return false
	default:
		s.reply("502 5.5.1 command not implemented")
	}
	return true
}

// auth accepts any credentials: the instance's identity authenticates the
// message, so a mailer that insists on logging in still works.
func (s *smtpSession) auth(arg string) bool {
	mech, initial, _ := strings.Cut(arg, " ")
	steps := 0
	switch strings.ToUpper(mech) {
	case "PLAIN":
		if initial == "" {
			steps = 1
		}
	case "LOGIN":
		steps = 2
		if initial != "" {
			steps = 1
		}
	default:
		s.reply("504 5.5.4 unrecognized authentication type")
		return true
	}
	prompts := []string{"VXNlcm5hbWU6", "UGFzc3dvcmQ6"}
	for i := 0; i < steps; i++ {
		prompt := ""
		if strings.ToUpper(mech) == "LOGIN" {
			prompt = prompts[len(prompts)-steps+i]
		}
		s.reply("334 " + prompt)
		line, err := s.text.ReadLine()
		if err != nil {
			return false
		}
		if line == "*" {
			s.reply("501 5.0.0 authentication cancelled")
			return true
		}
	}
	s.reply("235 2.7.0 authentication succeeded")
	return true
}

func (s *smtpSession) mailFrom(arg string) {
	if s.mail {
		s.reply("503 5.5.1 sender already given")
		return
	}
	addr, ok := smtpPath(arg, "FROM:")
	if !ok {
		s.reply("501 5.5.4 syntax: MAIL FROM:<address>")
		return
	}
	s.from, s.mail = addr, true
	s.reply("250 2.1.0 ok")
}

func (s *smtpSession) rcptTo(arg string) {
	if !s.mail {
		s.reply("503 5.5.1 need MAIL first")
		return
	}
	addr, ok := smtpPath(arg, "TO:")
	if !ok || !strings.Contains(addr, "@") {
		s.reply("501 5.1.3 syntax: RCPT TO:<address>")
		return
	}
	if len(s.rcpts) >= api.InternalMailMaxRecipients {
		s.reply("452 4.5.3 too many recipients, at most " + strconv.Itoa(api.InternalMailMaxRecipients) + " per message")
		return
	}
	s.rcpts = append(s.rcpts, addr)
	s.reply("250 2.1.5 ok")
}

// smtpPath reads the address out of "FROM:<a@b> SIZE=1" and the like.
func smtpPath(arg, prefix string) (string, bool) {
	if len(arg) < len(prefix) || !strings.EqualFold(arg[:len(prefix)], prefix) {
		return "", false
	}
	rest := strings.TrimSpace(arg[len(prefix):])
	if !strings.HasPrefix(rest, "<") {
		return "", false
	}
	end := strings.IndexByte(rest, '>')
	if end < 0 {
		return "", false
	}
	addr := rest[1:end]
	if strings.ContainsAny(addr, " \t\r\n\x00") {
		return "", false
	}
	return addr, true
}

func (s *smtpSession) data() bool {
	if !s.mail || len(s.rcpts) == 0 {
		s.reply("503 5.5.1 need MAIL and RCPT first")
		return true
	}
	s.reply("354 end data with <CR><LF>.<CR><LF>")
	dot := s.text.DotReader()
	raw, err := io.ReadAll(io.LimitReader(dot, emailSubmissionMaxBytes+1))
	if err != nil {
		return false
	}
	if len(raw) > emailSubmissionMaxBytes {
		if _, err := io.Copy(io.Discard, dot); err != nil {
			return false
		}
		s.reset()
		s.reply("552 5.3.4 message too big, at most " + strconv.Itoa(emailSubmissionMaxBytes) + " bytes")
		return true
	}
	req, key, err := parseSubmittedEmail(raw, s.from, s.rcpts)
	s.reset()
	if err != nil {
		s.reply("554 5.6.0 " + smtpText("", err.Error()))
		return true
	}
	s.reply(s.submit(req, key))
	return true
}

// parseSubmittedEmail turns one DATA section into the HTTP send request.
// Recipients come from the envelope (so Bcc works); From and Subject from
// the headers.
func parseSubmittedEmail(raw []byte, envelopeFrom string, rcpts []string) (api.SendEmailRequest, string, error) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return api.SendEmailRequest{}, "", fmt.Errorf("message headers could not be parsed")
	}
	req := api.SendEmailRequest{To: rcpts}
	from := msg.Header.Get("From")
	if from == "" {
		from = envelopeFrom
	}
	addr, err := mail.ParseAddress(from)
	if err != nil {
		return req, "", fmt.Errorf("the From header is not one valid address")
	}
	req.From = addr.Address
	if addr.Name != "" {
		req.From = addr.String()
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		return req, "", fmt.Errorf("the Subject header could not be decoded")
	}
	req.Subject = subject
	for _, key := range emailSubmissionHeaders {
		if value := msg.Header.Get(key); value != "" {
			if req.Headers == nil {
				req.Headers = map[string]string{}
			}
			req.Headers[key] = value
		}
	}
	req.Text, req.HTML, err = emailSubmissionBody(textproto.MIMEHeader(msg.Header), msg.Body, 0)
	if err != nil {
		return req, "", err
	}
	if req.Text == "" {
		return req, "", fmt.Errorf("a text/plain part is required")
	}
	if len(req.Text)+len(req.HTML) > api.InternalMailMaxBodyBytes {
		return req, "", fmt.Errorf("text and HTML together exceed %d bytes", api.InternalMailMaxBodyBytes)
	}
	return req, emailSubmissionKey(msg.Header.Get("Message-Id"), envelopeFrom, rcpts), nil
}

var errEmailSubmissionParts = errors.New("only text/plain and text/html parts are supported; attachments are not")

// emailSubmissionBody reads a text/plain or text/html body, or a
// multipart/alternative of the two.
func emailSubmissionBody(header textproto.MIMEHeader, body io.Reader, depth int) (string, string, error) {
	contentType := header.Get("Content-Type")
	if contentType == "" {
		contentType = "text/plain"
	}
	media, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", "", errEmailSubmissionParts
	}
	if disposition := header.Get("Content-Disposition"); disposition != "" {
		if kind, _, _ := mime.ParseMediaType(disposition); kind == "attachment" {
			return "", "", errEmailSubmissionParts
		}
	}
	switch media {
	case "text/plain", "text/html":
		text, err := emailSubmissionText(header, params, body)
		if err != nil {
			return "", "", err
		}
		if media == "text/html" {
			return "", text, nil
		}
		return text, "", nil
	case "multipart/alternative":
		if depth > 0 || params["boundary"] == "" {
			return "", "", errEmailSubmissionParts
		}
		var plain, html string
		parts := multipart.NewReader(body, params["boundary"])
		for {
			part, err := parts.NextRawPart()
			if errors.Is(err, io.EOF) {
				return plain, html, nil
			}
			if err != nil {
				return "", "", fmt.Errorf("the multipart body could not be parsed")
			}
			p, h, err := emailSubmissionBody(part.Header, part, depth+1)
			if err != nil {
				return "", "", err
			}
			if (p != "" && plain != "") || (h != "" && html != "") {
				return "", "", errEmailSubmissionParts
			}
			plain, html = plain+p, html+h
		}
	default:
		return "", "", errEmailSubmissionParts
	}
}

func emailSubmissionText(header textproto.MIMEHeader, params map[string]string, body io.Reader) (string, error) {
	switch strings.ToLower(strings.TrimSpace(header.Get("Content-Transfer-Encoding"))) {
	case "", "7bit", "8bit", "binary":
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, base64LineReader{bufio.NewReader(body)})
	default:
		return "", fmt.Errorf("unsupported Content-Transfer-Encoding")
	}
	raw, err := io.ReadAll(io.LimitReader(body, api.InternalMailMaxBodyBytes+1))
	if err != nil {
		return "", fmt.Errorf("the body could not be decoded")
	}
	switch strings.ToLower(params["charset"]) {
	case "", "utf-8", "us-ascii":
		if !utf8.Valid(raw) {
			return "", fmt.Errorf("the body is not valid UTF-8")
		}
		return string(raw), nil
	case "iso-8859-1", "latin1":
		runes := make([]rune, len(raw))
		for i, c := range raw {
			runes[i] = rune(c)
		}
		return string(runes), nil
	default:
		return "", fmt.Errorf("charset %q is not supported; use UTF-8", params["charset"])
	}
}

// base64LineReader drops spaces and tabs some mailers leave at line ends;
// base64.NewDecoder skips only \r and \n.
type base64LineReader struct{ r *bufio.Reader }

func (b base64LineReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	out := p[:0]
	for _, c := range p[:n] {
		if c != ' ' && c != '\t' {
			out = append(out, c)
		}
	}
	return len(out), err
}

// emailSubmissionKey derives the Idempotency-Key from Message-ID and the
// envelope, so a mailer that retries after a lost reply does not send twice,
// while one message split over several transactions (recipient limit, Bcc
// per transaction) sends each part. apid scopes the key to the sending app.
func emailSubmissionKey(messageID, envelopeFrom string, rcpts []string) string {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return ""
	}
	sorted := make([]string, len(rcpts))
	for i, r := range rcpts {
		sorted[i] = strings.ToLower(r)
	}
	sort.Strings(sorted)
	h := sha256.New()
	for _, part := range append([]string{messageID, strings.ToLower(envelopeFrom)}, sorted...) {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return "smtp:" + hex.EncodeToString(h.Sum(nil)[:16])
}
