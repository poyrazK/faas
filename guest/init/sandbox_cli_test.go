package main

import (
	"bytes"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestGuestSandboxCLI(t *testing.T) {
	guest, host := net.Pipe()
	defer host.Close()
	done := make(chan error, 1)
	go func() {
		defer host.Close()
		req, err := sandboxproto.ReadCLIRequest(host)
		if err != nil {
			done <- err
			return
		}
		if req.Command != sandboxproto.CLILogs || req.Limit != 2 {
			t.Errorf("request = %+v", req)
		}
		done <- json.NewEncoder(host).Encode(sandboxproto.CLIReply{
			SandboxID: "session", Logs: []sandboxproto.CLILog{{Line: "ready"}},
			LogDeployment: &sandboxproto.CLIDeployment{ID: "deploy", Environment: "staging"},
		})
	}()
	var stdout, stderr bytes.Buffer
	dial := func() (sandboxCLIConn, error) { return guest, nil }
	if code := runSandboxCLI([]string{"--json", "logs", "--limit", "2"}, &stdout, &stderr, dial); code != 0 {
		t.Fatalf("logs exited %d: %s", code, stderr.String())
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var reply sandboxproto.CLIReply
	if err := json.Unmarshal(stdout.Bytes(), &reply); err != nil || reply.SandboxID != "session" || len(reply.Logs) != 1 || reply.Logs[0].Line != "ready" {
		t.Fatalf("output = %q (%v)", stdout.String(), err)
	}
	if reply.LogDeployment == nil || reply.LogDeployment.ID != "deploy" || reply.LogDeployment.Environment != "staging" {
		t.Fatalf("log deployment = %+v", reply.LogDeployment)
	}
	stdout.Reset()
	printSandboxCLI(&stdout, sandboxproto.CLILogs, sandboxproto.CLIReply{LogDeployment: reply.LogDeployment})
	if got, want := stdout.String(), "Deployment deploy  staging\nNo deployment logs\n"; got != want {
		t.Fatalf("empty log output = %q, want %q", got, want)
	}
	stdout.Reset()
	printSandboxCLI(&stdout, sandboxproto.CLIIdentityToken, sandboxproto.CLIReply{IdentityToken: &sandboxproto.CLIIdentity{AccessToken: "a.b.c", ExpiresIn: 300}})
	if got := stdout.String(); got != "a.b.c\n" {
		t.Fatalf("identity token output = %q", got)
	}
	stdout.Reset()
	printSandboxCLI(&stdout, sandboxproto.CLISignRequest, sandboxproto.CLIReply{SignedRequest: &sandboxproto.CLISignature{Agent: `"a"`, Input: "i", Signature: "s"}})
	if got := stdout.String(); got != "Signature-Agent: \"a\"\nSignature-Input: i\nSignature: s\n" {
		t.Fatalf("signature output = %q", got)
	}
	for _, args := range [][]string{{"sign-request"}, {"whoami", "--authority", "a.com"}, {"identity-token"}, {"identity-token", "--audience", "a b"}, {"identity-token", "--audience", `a"b`}, {"whoami", "--audience", "a"}, {"deploy"}, {"status", "other-app"}, {"logs", "--limit", "101"}} {
		stderr.Reset()
		if code := runSandboxCLI(args, &stdout, &stderr, func() (sandboxCLIConn, error) {
			t.Fatal("invalid command made a host request")
			return nil, nil
		}); code != 2 || strings.TrimSpace(stderr.String()) == "" {
			t.Fatalf("%v exited %d: %s", args, code, stderr.String())
		}
	}
}

func TestSandboxCLILogTextEscapesControlCharacters(t *testing.T) {
	var out bytes.Buffer
	printSandboxCLI(&out, sandboxproto.CLILogs, sandboxproto.CLIReply{
		Logs: []sandboxproto.CLILog{{Stream: "stdout", Line: "one\x07\r\ntwo\u202e"}},
	})
	got := out.String()
	if strings.ContainsAny(got, "\x07\u202e") || !strings.Contains(got, `stdout  one\x07`+"\n") ||
		!strings.Contains(got, `stdout  two\u202e`) {
		t.Fatalf("text log = %q", got)
	}
}
