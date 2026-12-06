package main

// The `gregale redis connect` prompt, used when neither valkey-cli nor
// redis-cli is installed (ADR-20261116192126 amendment 6). It reads commands
// with redis-cli's quoting, keeps line editing and history on a terminal,
// and prints replies as `redis exec` does (pkg/rediscli).

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/rediscli"
)

// redisPromptMaxReply bounds one reply the prompt reads.
const redisPromptMaxReply = 64 << 20

// redisPromptDialTimeout bounds the dial to the local tunnel.
const redisPromptDialTimeout = 30 * time.Second

// redisSubscribeCommands put a connection into subscriber mode: it then
// only receives messages, as redis-cli shows until Ctrl-C.
var redisSubscribeCommands = map[string]bool{"SUBSCRIBE": true, "PSUBSCRIBE": true, "SSUBSCRIBE": true}

// runRedisPrompt serves the prompt against addr until the user leaves. With
// command set it sends that one command and exits, like redis-cli does.
func runRedisPrompt(addr string, session api.RedisSessionResponse, command []string) int {
	conn, err := net.DialTimeout("tcp", addr, redisPromptDialTimeout)
	if err != nil {
		return printErr("Could not reach the tunnel", err)
	}
	defer func() { _ = conn.Close() }()
	p := &redisPrompt{conn: conn, replies: rediscli.NewReader(conn, redisPromptMaxReply), out: osStdout}
	if len(command) > 0 {
		// One command exits 1 on an error reply, as `redis exec` does.
		return min(p.run(command), 1)
	}
	prompt := session.Cache
	if session.ReadOnly {
		prompt += " (read-only)"
	}
	prompt += "> "
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return p.loop(bufioLines(os.Stdin))
	}
	state, err := term.MakeRaw(fd)
	if err != nil {
		return p.loop(bufioLines(os.Stdin))
	}
	defer func() { _ = term.Restore(fd, state) }()
	t := term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{os.Stdin, osStdout}, prompt)
	p.out, p.raw = t, func() { _ = term.Restore(fd, state) }
	return p.loop(t.ReadLine)
}

type redisPrompt struct {
	conn    net.Conn
	replies *rediscli.Reader
	out     io.Writer
	// raw restores the terminal before subscriber mode, so Ctrl-C reaches
	// the process as a signal; nil off a terminal.
	raw func()
}

func bufioLines(r io.Reader) func() (string, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	return func() (string, error) {
		if scanner.Scan() {
			return scanner.Text(), nil
		}
		if err := scanner.Err(); err != nil {
			return "", err
		}
		return "", io.EOF
	}
}

// loop reads lines until EOF, quit or a lost connection.
func (p *redisPrompt) loop(readLine func() (string, error)) int {
	for {
		line, err := readLine()
		if err != nil {
			return 0
		}
		args, err := splitRedisArgs(line)
		if err != nil {
			_, _ = fmt.Fprintf(p.out, "Invalid argument(s): %v\n", err)
			continue
		}
		if len(args) == 0 {
			continue
		}
		if name := strings.ToUpper(args[0]); name == "QUIT" || name == "EXIT" {
			return 0
		}
		if code := p.run(args); code != 0 && code != 2 {
			return code
		}
	}
}

// run sends one command and prints its replies. It answers 2 for a Redis
// error reply, 1 for a lost connection and 0 otherwise.
func (p *redisPrompt) run(args []string) int {
	if _, err := p.conn.Write(rediscli.Request(args)); err != nil {
		return p.lost(err)
	}
	name := strings.ToUpper(args[0])
	answers := 1
	if redisSubscribeCommands[name] {
		answers = max(len(args)-1, 1)
	}
	code := 0
	for range answers {
		// Under RESP3 (after HELLO 3) a subscribe is confirmed by pushes,
		// so for those commands a push is the answer, not an aside.
		read := p.read
		if redisSubscribeCommands[name] {
			read = p.replies.Read
		}
		reply, err := read()
		if err != nil {
			return p.lost(err)
		}
		_, _ = io.WriteString(p.out, rediscli.Format(reply))
		if reply.IsError() {
			code = 2
		}
	}
	if redisSubscribeCommands[name] && code == 0 {
		return p.subscribed()
	}
	return code
}

// read returns the next reply that answers a command, printing RESP3
// pushes (tracking invalidations) that arrive before it.
func (p *redisPrompt) read() (rediscli.Reply, error) {
	for {
		reply, err := p.replies.Read()
		if err != nil || !reply.IsPush() {
			return reply, err
		}
		_, _ = io.WriteString(p.out, rediscli.Format(reply))
	}
}

// subscribed prints messages until Ctrl-C or the connection ends, then
// ends the prompt: a subscribed connection takes no other commands.
func (p *redisPrompt) subscribed() int {
	if p.raw != nil {
		p.raw()
	}
	_, _ = fmt.Fprintln(osStderr, "Reading messages... (press Ctrl-C to quit)")
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	go func() {
		<-interrupts
		_ = p.conn.Close()
	}()
	for {
		reply, err := p.replies.Read()
		if err != nil {
			return 0
		}
		_, _ = io.WriteString(osStdout, rediscli.Format(reply))
	}
}

func (p *redisPrompt) lost(err error) int {
	if errors.Is(err, rediscli.ErrReplyTooLarge) {
		_, _ = fmt.Fprintf(p.out, "(error) the reply is larger than %d MB; use a narrower command or SCAN\n", redisPromptMaxReply>>20)
		return 1
	}
	_, _ = fmt.Fprintf(p.out, "Lost the connection to the cache: %v\n", err)
	return 1
}

// splitRedisArgs splits a prompt line as redis-cli does: words separated by
// spaces; double quotes take \n, \r, \t, \b, \a, \\, \" and \xHH escapes;
// single quotes take only \'. A closing quote must end the word.
func splitRedisArgs(line string) ([]string, error) {
	var args []string
	i := 0
	for {
		for i < len(line) && (line[i] == ' ' || line[i] == '\t' || line[i] == '\n' || line[i] == '\r') {
			i++
		}
		if i == len(line) {
			return args, nil
		}
		word, next, err := redisWord(line, i)
		if err != nil {
			return nil, err
		}
		args, i = append(args, word), next
	}
}

func redisWord(line string, i int) (string, int, error) {
	var b strings.Builder
	inDouble, inSingle := false, false
	for ; i < len(line); i++ {
		c := line[i]
		switch {
		case inDouble && c == '\\' && i+3 < len(line) && line[i+1] == 'x' && isHex(line[i+2]) && isHex(line[i+3]):
			v, _ := strconv.ParseUint(line[i+2:i+4], 16, 8)
			b.WriteByte(byte(v))
			i += 3
		case inDouble && c == '\\' && i+1 < len(line):
			i++
			b.WriteByte(redisEscape(line[i]))
		case inDouble && c == '"', inSingle && c == '\'':
			if i+1 < len(line) && line[i+1] != ' ' && line[i+1] != '\t' {
				return "", 0, errors.New("closing quote must be followed by a space")
			}
			return b.String(), i + 1, nil
		case inSingle && c == '\\' && i+1 < len(line) && line[i+1] == '\'':
			i++
			b.WriteByte('\'')
		case inDouble || inSingle:
			b.WriteByte(c)
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			return b.String(), i, nil
		case c == '"' && b.Len() == 0:
			inDouble = true
		case c == '\'' && b.Len() == 0:
			inSingle = true
		default:
			b.WriteByte(c)
		}
	}
	if inDouble || inSingle {
		return "", 0, errors.New("unbalanced quotes")
	}
	return b.String(), i, nil
}

func redisEscape(c byte) byte {
	switch c {
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	case 'b':
		return '\b'
	case 'a':
		return '\a'
	}
	return c
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}
