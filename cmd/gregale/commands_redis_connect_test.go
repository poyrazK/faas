package main_test

import (
	"bufio"
	"bytes"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/rediscli"
)

func TestSplitRedisArgsLikeRedisCLI(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"GET k", []string{"GET", "k"}},
		{"  SET   k   v  ", []string{"SET", "k", "v"}},
		{`SET k "a b"`, []string{"SET", "k", "a b"}},
		{`SET k "line\nnext\t\x41"`, []string{"SET", "k", "line\nnext\tA"}},
		{`SET k 'it\'s'`, []string{"SET", "k", "it's"}},
		{`SET k ""`, []string{"SET", "k", ""}},
		{"", nil},
	} {
		got, err := main.SplitRedisArgs(tc.line)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("SplitRedisArgs(%q) = %q, %v; want %q", tc.line, got, err, tc.want)
		}
	}
	for _, bad := range []string{`GET "k`, `GET 'k`, `GET "k"x`} {
		if _, err := main.SplitRedisArgs(bad); err == nil {
			t.Errorf("SplitRedisArgs(%q) accepted", bad)
		}
	}
}

// The prompt sends each line as one RESP command and prints the replies as
// redis-cli does, carrying on after a Redis error and stopping at quit.
func TestRedisPromptSendsCommandsAndPrintsReplies(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	seen := make(chan []string, 8)
	go func() {
		defer func() { _ = server.Close() }()
		r := bufio.NewReader(server)
		for range 3 {
			args, err := readTestRESPArray(r)
			if err != nil {
				return
			}
			seen <- args
			reply := map[string]string{"SET": "+OK\r\n", "GET": "$5\r\nhello\r\n", "DEL": "-NOPERM this session is read-only; DEL is not a read command\r\n"}[args[0]]
			if _, err := server.Write([]byte(reply)); err != nil {
				return
			}
		}
	}()
	var out bytes.Buffer
	code := main.RunRedisPromptLines(client, []string{`SET k "hello"`, "", "GET k", "DEL k", "quit", "GET never"}, &out)
	if code != 0 {
		t.Fatalf("exit code = %d, output %q", code, out.String())
	}
	want := "OK\n\"hello\"\n(error) NOPERM this session is read-only; DEL is not a read command\n"
	if out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
	close(seen)
	var got [][]string
	for args := range seen {
		got = append(got, args)
	}
	if !reflect.DeepEqual(got, [][]string{{"SET", "k", "hello"}, {"GET", "k"}, {"DEL", "k"}}) {
		t.Fatalf("commands = %q", got)
	}
}

// After HELLO 3 a SUBSCRIBE is confirmed by a RESP3 push; the prompt takes
// it as the answer and enters subscriber mode instead of waiting for a
// non-push reply that never comes.
func TestRedisPromptSubscribeUnderRESP3(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	go func() {
		defer func() { _ = server.Close() }()
		r := bufio.NewReader(server)
		if _, err := readTestRESPArray(r); err != nil {
			return
		}
		_, _ = server.Write([]byte(">3\r\n$9\r\nsubscribe\r\n$2\r\nch\r\n:1\r\n"))
	}()
	done := make(chan string, 1)
	go func() {
		var out bytes.Buffer
		main.RunRedisPromptLines(client, []string{"SUBSCRIBE ch"}, &out)
		done <- out.String()
	}()
	select {
	case out := <-done:
		if !strings.Contains(out, "subscribe") {
			t.Fatalf("output = %q, want the subscribe confirmation", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("prompt hung waiting for a non-push answer to SUBSCRIBE")
	}
}

func readTestRESPArray(r *bufio.Reader) ([]string, error) {
	reply, err := rediscli.NewReader(r, 1<<20).Read()
	if err != nil {
		return nil, err
	}
	// A request is an array of bulk strings; Format prints it numbered.
	var args []string
	for _, line := range strings.Split(strings.TrimSpace(rediscli.Format(reply)), "\n") {
		_, value, _ := strings.Cut(line, ") ")
		unquoted := strings.Trim(value, `"`)
		args = append(args, strings.NewReplacer(`\n`, "\n", `\t`, "\t").Replace(unquoted))
	}
	return args, nil
}

func TestParseRedisConnectArgs(t *testing.T) {
	cache, app, env, readOnly, proxy, clientArgs, err := main.ParseRedisConnectArgs(
		[]string{"sessions", "--app", "web", "--environment", "staging", "--read-only", "--", "--no-raw"})
	if err != nil || cache != "sessions" || app != "web" || env != "staging" || !readOnly || proxy ||
		!reflect.DeepEqual(clientArgs, []string{"--no-raw"}) {
		t.Fatalf("parsed %q %q %q %v %v %q %v", cache, app, env, readOnly, proxy, clientArgs, err)
	}
	if _, _, _, _, _, _, err := main.ParseRedisConnectArgs([]string{"a", "b"}); err == nil {
		t.Fatal("two cache names accepted")
	}
}
