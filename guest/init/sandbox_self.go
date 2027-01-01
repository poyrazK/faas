package main

// `gregale sandbox ...` inside a session (ADR-20270101160500 §2, §5): what
// the session is, its named services, and what its creator lets it do to
// itself.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxServicesSocket is guest-init's: the session's own processes manage
// its named services there.
const sandboxServicesSocket = "/run/faas/services.sock"

const sandboxSelfUsage = `usage: gregale sandbox info [--json]
       gregale sandbox service start NAME [--port N] [--path /health] [--workdir DIR] -- COMMAND...
       gregale sandbox service <list|status NAME|logs NAME|stop NAME|restart NAME|rm NAME>
       gregale sandbox checkpoint NAME
       gregale sandbox extend DURATION
       gregale sandbox expose PORT`

const (
	sandboxSelfTimeout       = 35 * time.Second
	sandboxServiceReadyWait  = 30 * time.Second
	sandboxServiceLogBytes   = 32 << 10
	sandboxSelfReplyMaxBytes = 64 << 10
)

// sandboxLocal is what only the guest can see.
type sandboxLocal struct {
	MemoryTotalMB     int   `json:"memory_total_mb,omitempty"`
	MemoryAvailableMB int   `json:"memory_available_mb,omitempty"`
	OOMKills          int   `json:"oom_kills"`
	DiskUsedBytes     int64 `json:"disk_used_bytes,omitempty"`
	DiskTotalBytes    int64 `json:"disk_total_bytes,omitempty"`
	// Services are the session's named services.
	Services []api.SandboxService `json:"services,omitempty"`
}

// sandboxSelf is the command's world; tests replace it.
type sandboxSelf struct {
	stdout, stderr io.Writer
	dialHost       func() (sandboxCLIConn, error)
	dialServices   func() (net.Conn, error)
	local          func() sandboxLocal
	relayURL       string
	now            func() time.Time
	json           bool
}

// run takes the arguments after `sandbox` and returns the exit code: 2 for a
// command it does not know how to read.
func (s *sandboxSelf) run(args []string) int {
	for len(args) > 0 && args[0] == "--json" {
		s.json, args = true, args[1:]
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, _ = fmt.Fprintln(s.stdout, sandboxSelfUsage)
		return 0
	}
	verb, rest := args[0], args[1:]
	if verb == "service" {
		return s.service(rest)
	}
	// Flags may follow the value, as in the account's own CLI.
	var values []string
	for _, arg := range rest {
		switch arg {
		case "--json":
			s.json = true
		case "--help", "-h":
			_, _ = fmt.Fprintln(s.stdout, sandboxSelfUsage)
			return 0
		default:
			values = append(values, arg)
		}
	}
	if verb == sandboxproto.CLIInfo && len(values) == 0 {
		return s.info()
	}
	if len(values) != 1 {
		return s.usage()
	}
	req, err := sandboxSelfRequest(verb, values[0])
	if err != nil {
		_, _ = fmt.Fprintf(s.stderr, "gregale: %v\n", err)
		return 2
	}
	return s.act(req)
}

func (s *sandboxSelf) usage() int {
	_, _ = fmt.Fprintln(s.stderr, sandboxSelfUsage)
	return 2
}

func (s *sandboxSelf) fail(format string, args ...any) int {
	_, _ = fmt.Fprintf(s.stderr, "gregale: "+format+"\n", args...)
	return 1
}

func sandboxSelfRequest(verb, value string) (api.SandboxSelfRequest, error) {
	switch verb {
	case "checkpoint":
		if !api.ValidSandboxCheckpointName(value) {
			return api.SandboxSelfRequest{}, errors.New("the checkpoint's name must be 1-63 lowercase letters, digits and inner hyphens")
		}
		return api.SandboxSelfRequest{Action: api.SandboxSelfCheckpoint, Name: value}, nil
	case "extend":
		d, err := time.ParseDuration(value)
		if err != nil || d < time.Second || d%time.Second != 0 {
			return api.SandboxSelfRequest{}, errors.New("give the time to add in whole seconds, such as 30m")
		}
		return api.SandboxSelfRequest{Action: api.SandboxSelfExtend, ExtendSeconds: int(d / time.Second)}, nil
	case "expose":
		port, err := strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			return api.SandboxSelfRequest{}, errors.New("the port must be 1-65535")
		}
		return api.SandboxSelfRequest{Action: api.SandboxSelfPorts, Port: port}, nil
	}
	return api.SandboxSelfRequest{}, fmt.Errorf("unknown command %q; see gregale sandbox help", verb)
}

// act sends an action to the relay, which knows the session from its
// connection: the request carries no credential and names no session.
func (s *sandboxSelf) act(req api.SandboxSelfRequest) int {
	body, err := json.Marshal(req)
	if err != nil {
		return s.fail("%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), sandboxSelfTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, s.relayURL+api.SandboxSelfPath, bytes.NewReader(body))
	if err != nil {
		return s.fail("%v", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	resp, err := client.Do(httpReq)
	if err != nil {
		return s.fail("this sandbox cannot do that itself; ask the person who runs it")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, sandboxSelfReplyMaxBytes))
	if err != nil {
		return s.fail("the platform's answer was cut off; check the sandbox before you try again")
	}
	if resp.StatusCode != http.StatusOK {
		var problem api.Problem
		if json.Unmarshal(raw, &problem) != nil || problem.Detail == "" || resp.StatusCode == http.StatusNotFound {
			return s.fail("this sandbox cannot do that itself; ask the person who runs it")
		}
		return s.fail("%s", safetext.Terminal(problem.Detail))
	}
	var out api.SandboxSelfResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return s.fail("the platform's answer could not be read")
	}
	if s.json {
		return s.encode(out)
	}
	switch out.Action {
	case api.SandboxSelfCheckpoint:
		_, _ = fmt.Fprintf(s.stdout, "Checkpoint %s is being saved. Work can go on.\n", safetext.Terminal(out.Checkpoint))
	case api.SandboxSelfExtend:
		_, _ = fmt.Fprintf(s.stdout, "The sandbox now ends at %s.\n", safetext.Terminal(out.ExpiresAt))
	case api.SandboxSelfPorts:
		_, _ = fmt.Fprintf(s.stdout, "%s\nThe address is private. The person opens it with: gregale sandbox session expose SANDBOX_ID %d\n", safetext.Terminal(out.URL), out.Port)
	}
	return 0
}

func (s *sandboxSelf) encode(v any) int {
	if err := json.NewEncoder(s.stdout).Encode(v); err != nil {
		return s.fail("%v", err)
	}
	return 0
}

// sandboxInfoReply is `gregale sandbox info --json`.
type sandboxInfoReply struct {
	SandboxID string                   `json:"sandbox_id,omitempty"`
	Session   *sandboxproto.CLISession `json:"session,omitempty"`
	Local     sandboxLocal             `json:"local"`
	// Note says why session is missing.
	Note string `json:"note,omitempty"`
}

func (s *sandboxSelf) info() int {
	out := sandboxInfoReply{Local: s.local()}
	// The services are a convenience here: without them the rest stands.
	_ = s.serviceCall(sandboxproto.Request{Op: sandboxproto.OpServiceList}, func(raw json.RawMessage) error {
		var list api.SandboxServiceList
		err := json.Unmarshal(raw, &list)
		out.Local.Services = list.Items
		return err
	})
	reply, err := requestSandboxCLI(sandboxproto.CLIRequest{Command: sandboxproto.CLIInfo}, s.dialHost)
	if err != nil || reply.Error != "" || reply.Session == nil {
		out.Note = "the platform did not describe the session; only what the sandbox sees itself is shown"
	} else {
		out.SandboxID, out.Session = reply.SandboxID, reply.Session
	}
	if s.json {
		return s.encode(out)
	}
	printSandboxInfo(s.stdout, out, s.now())
	return 0
}

func printSandboxInfo(w io.Writer, out sandboxInfoReply, now time.Time) {
	row := func(name, format string, args ...any) {
		_, _ = fmt.Fprintf(w, "%-10s %s\n", name, fmt.Sprintf(format, args...))
	}
	l := out.Local
	if s := out.Session; s != nil {
		row("Sandbox", "%s (%s, preset %s)", out.SandboxID, s.Kind, safetext.Terminal(s.Preset))
	}
	if l.MemoryTotalMB > 0 {
		row("Memory", "%d MB, %d MB available", l.MemoryTotalMB, l.MemoryAvailableMB)
	}
	if l.OOMKills > 0 {
		row("", "%d processes were killed for lack of memory; run fewer jobs in parallel", l.OOMKills)
	}
	if l.DiskTotalBytes > 0 {
		row("Disk", "%.1f GB free of %.1f GB at /workspace", float64(l.DiskTotalBytes-l.DiskUsedBytes)/1e9, float64(l.DiskTotalBytes)/1e9)
	}
	if out.Session != nil {
		printSandboxSession(row, out.Session, now)
	}
	for _, v := range l.Services {
		row("Service", "%s: %s", safetext.Terminal(v.Name), safetext.Terminal(v.State))
	}
	if out.Note != "" {
		row("Note", "%s", out.Note)
	}
}

func printSandboxSession(row func(name, format string, args ...any), s *sandboxproto.CLISession, now time.Time) {
	list := func(items []string) string { return safetext.Terminal(strings.Join(items, ", ")) }
	row("Network", "%s: %s", safetext.Terminal(s.Network), sandboxNetworkMeaning(s.Network))
	if len(s.EgressAllow) > 0 {
		row("", "allowed: %s", list(s.EgressAllow))
	}
	if len(s.EgressDeny) > 0 {
		row("", "denied: %s", list(s.EgressDeny))
	}
	if len(s.RefusedHosts) > 0 {
		row("", "blocked lately: %s", list(s.RefusedHosts))
	}
	if s.Kind == api.SandboxKindPersistent {
		row("Files", "/workspace is kept while the sandbox is paused")
		row("Pauses", "at %s, or after %s without activity", s.ExpiresAt.UTC().Format(time.RFC3339), time.Duration(s.IdleTimeoutS)*time.Second)
	} else {
		row("Files", "nothing is kept after the sandbox ends")
		row("Ends", "at %s (in %s), or after %s without activity", s.ExpiresAt.UTC().Format(time.RFC3339),
			max(0, s.ExpiresAt.Sub(now)).Round(time.Minute), time.Duration(s.IdleTimeoutS)*time.Second)
	}
	for _, p := range s.PrivatePorts {
		row("Port", "%d has a private address", p)
	}
	for _, p := range s.PublicPorts {
		row("Port", "%d is open to everyone", p)
	}
	if len(s.MCPServers) > 0 {
		row("Tools", "%s (MCP servers: %s)", api.SandboxMCPURL, list(s.MCPServers))
	}
	if len(s.SelfService) > 0 {
		row("May", "%s (see gregale sandbox help)", list(s.SelfService))
	} else {
		row("May", "manage its services; checkpoints, more time and addresses were not allowed")
	}
}

// serviceCall makes one call to guest-init.
func (s *sandboxSelf) serviceCall(req sandboxproto.Request, read func(json.RawMessage) error) error {
	conn, err := s.dialServices()
	if err != nil {
		return errors.New("this sandbox does not manage services from inside")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute+sandboxServiceReadyWait)
	defer cancel()
	var raw json.RawMessage
	if err := sandboxproto.Do(ctx, conn, req, nil, &raw); err != nil {
		var refused *sandboxproto.GuestError
		if errors.As(err, &refused) && refused.Message != "" {
			return errors.New(refused.Message)
		}
		return err
	}
	return read(raw)
}

func (s *sandboxSelf) service(args []string) int {
	if len(args) == 0 {
		return s.usage()
	}
	verb, rest := args[0], args[1:]
	if verb == "start" {
		req, err := parseSelfServiceStart(rest)
		if err != nil {
			_, _ = fmt.Fprintf(s.stderr, "gregale: %v\n%s\n", err, sandboxSelfUsage)
			return 2
		}
		return s.serviceShow(req)
	}
	var names []string
	for _, arg := range rest {
		if arg == "--json" {
			s.json = true
		} else {
			names = append(names, arg)
		}
	}
	if verb == "list" && len(names) == 0 {
		return s.serviceShow(sandboxproto.Request{Op: sandboxproto.OpServiceList})
	}
	if len(names) != 1 || !api.ValidSandboxServiceName(names[0]) {
		return s.usage()
	}
	ops := map[string]string{"status": sandboxproto.OpServiceGet, "logs": sandboxproto.OpServiceGet, "stop": sandboxproto.OpServiceStop,
		"restart": sandboxproto.OpServiceRestart, "rm": sandboxproto.OpServiceDelete}
	op, ok := ops[verb]
	if !ok {
		return s.usage()
	}
	if verb == "logs" {
		return s.serviceLogs(names[0])
	}
	req := sandboxproto.Request{Op: op, ServiceName: names[0]}
	if verb == "restart" {
		req.TimeoutMillis, req.MaxOutputBytes = sandboxproto.MaxTimeoutMillis, sandboxproto.MaxOutputBytes
	}
	return s.serviceShow(req)
}

func (s *sandboxSelf) serviceShow(req sandboxproto.Request) int {
	failed := false
	err := s.serviceCall(req, func(raw json.RawMessage) error {
		if s.json {
			_, err := fmt.Fprintln(s.stdout, string(raw))
			return err
		}
		if req.Op == sandboxproto.OpServiceDelete {
			_, err := fmt.Fprintf(s.stdout, "Removed %s\n", req.ServiceName)
			return err
		}
		list := api.SandboxServiceList{Items: make([]api.SandboxService, 1)}
		var target any = &list.Items[0]
		if req.Op == sandboxproto.OpServiceList {
			target = &list
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return err
		}
		for _, v := range list.Items {
			_, _ = fmt.Fprintf(s.stdout, "%s  %s\n", safetext.Terminal(v.Name), safetext.Terminal(v.State))
			failed = failed || req.Op == sandboxproto.OpServiceStart && (v.State == "failed" || v.State == "unready" || v.State == "exited")
		}
		return nil
	})
	if err != nil {
		return s.fail("%s", safetext.Terminal(err.Error()))
	}
	if failed {
		return s.fail("%s did not start; read gregale sandbox service logs %s", req.ServiceName, req.ServiceName)
	}
	return 0
}

// serviceLogs prints the end of a service's output. It is the command's own,
// so it goes out as it came.
func (s *sandboxSelf) serviceLogs(name string) int {
	var v api.SandboxService
	err := s.serviceCall(sandboxproto.Request{Op: sandboxproto.OpServiceGet, ServiceName: name}, func(raw json.RawMessage) error {
		return json.Unmarshal(raw, &v)
	})
	var out sandboxproto.ExecOutput
	if err == nil {
		err = s.serviceCall(sandboxproto.Request{Op: sandboxproto.OpExecOutput, Handle: v.Handle}, func(raw json.RawMessage) error {
			return json.Unmarshal(raw, &out)
		})
	}
	if err != nil {
		return s.fail("%s", safetext.Terminal(err.Error()))
	}
	for stream, data := range map[io.Writer][]byte{s.stdout: out.Stdout, s.stderr: out.Stderr} {
		if len(data) > sandboxServiceLogBytes {
			data = data[len(data)-sandboxServiceLogBytes:]
		}
		_, _ = stream.Write(data)
	}
	return 0
}

func parseSelfServiceStart(args []string) (sandboxproto.Request, error) {
	var req sandboxproto.Request
	split := len(args)
	for i, arg := range args {
		if arg == "--" {
			split = i
			break
		}
	}
	if split >= len(args)-1 || split == 0 || !api.ValidSandboxServiceName(args[0]) {
		return req, errors.New("give a service name, and its command after --")
	}
	fs := flag.NewFlagSet("gregale sandbox service start", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	port := fs.Int("port", 0, "")
	path := fs.String("path", "", "")
	workdir := fs.String("workdir", "", "")
	if err := fs.Parse(args[1:split]); err != nil || fs.NArg() != 0 {
		return req, errors.New("unknown flag for service start")
	}
	if *path != "" && *port == 0 {
		return req, errors.New("--path needs --port")
	}
	req = sandboxproto.Request{Op: sandboxproto.OpServiceStart, ServiceName: args[0], Argv: args[split+1:], Workdir: *workdir, Background: true,
		TimeoutMillis: sandboxproto.MaxTimeoutMillis, MaxOutputBytes: sandboxproto.MaxOutputBytes}
	if *port != 0 {
		req.Ready = &api.SandboxCommandReadyRequest{Port: *port, Path: *path, TimeoutMillis: int64(sandboxServiceReadyWait / time.Millisecond)}
	}
	return req, req.Validate()
}

// servicesFromInside limits what a process in the session may ask
// guest-init for: its services, and the output of one. A process that is not
// root gets no more than its own rights from it: it starts services as
// itself and does not touch one that runs as root.
func (s *sandboxServer) servicesFromInside(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call, root bool) (any, error) {
	refused := sandboxError(sandboxproto.CodeInvalidRequest, "a sandbox manages its own services alone")
	switch req.Op {
	case sandboxproto.OpServiceList, sandboxproto.OpServiceGet:
		return s.service(ctx, req, call)
	case sandboxproto.OpServiceStart:
		if !root && req.RunAs == sandboxproto.RunAsRoot {
			return nil, sandboxError(sandboxproto.CodeInvalidRequest, "a service that runs as root is started from outside")
		}
		if !root {
			req.RunAs = sandboxproto.RunAsUser
		}
	case sandboxproto.OpServiceStop, sandboxproto.OpServiceRestart, sandboxproto.OpServiceDelete, sandboxproto.OpExecOutput:
	default:
		return nil, refused
	}
	s.commands.mu.Lock()
	var found, asRoot bool
	for name, v := range s.commands.services {
		if name == req.ServiceName || req.Op == sandboxproto.OpExecOutput && v.view.Handle == req.Handle {
			found, asRoot = true, v.spec.RunAs == sandboxproto.RunAsRoot
		}
	}
	s.commands.mu.Unlock()
	if found && asRoot && !root {
		return nil, sandboxError(sandboxproto.CodeInvalidRequest, "this service runs as root; it is managed from outside")
	}
	if req.Op != sandboxproto.OpExecOutput {
		return s.service(ctx, req, call)
	}
	if !found {
		return nil, refused
	}
	return s.commands.output(ctx, req, call)
}
