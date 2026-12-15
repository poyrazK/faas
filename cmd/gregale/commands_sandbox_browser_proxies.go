package main

// `gregale sandbox browser proxies` (ADR-20261202083459 §1): register,
// list and delete the account's customer egress proxies, which web-mode
// sessions name with `sandbox session create --egress-proxy`. The proxy URL
// can carry credentials, so add reads it from stdin, never from an
// argument that shell history keeps.

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxBrowserProxiesUsage   = "usage: gregale sandbox browser proxies <list|add|rm> [args]"
	sandboxBrowserProxyAddUsage  = "usage: gregale sandbox browser proxies add <name> --accept-aup [--country CC] < proxy-url.txt"
	sandboxBrowserProxyRmUsage   = "usage: gregale sandbox browser proxies rm <name>"
	sandboxBrowserProxyListUsage = "usage: gregale sandbox browser proxies list"
)

func cmdSandboxBrowserProxies(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxBrowserProxiesUsage, "sandbox-browser")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdSandboxBrowserProxyList(args[1:])
	case "add":
		return cmdSandboxBrowserProxyAdd(args[1:])
	case subRm:
		return cmdSandboxBrowserProxyRm(args[1:])
	}
	PrintUsage(os.Stderr, sandboxBrowserProxiesUsage, "sandbox-browser")
	return 1
}

func cmdSandboxBrowserProxyList(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, sandboxBrowserProxyListUsage, "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSandboxEgressProxies(context.Background())
	if err != nil {
		return printErr("Could not list egress proxies", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.EgressProxies))
	}
	if len(out.EgressProxies) == 0 {
		printEmptyResult("egress proxies", "add one with gregale sandbox browser proxies add <name> --accept-aup < proxy-url.txt", "")
		return 0
	}
	for _, p := range out.EgressProxies {
		country := p.Country
		if country == "" {
			country = "-"
		}
		_, _ = fmt.Fprintf(osStdout, "%-32s %s://%s:%d  %-2s  added %s\n", p.Name, p.Scheme, p.Host, p.Port, country,
			p.CreatedAt.Local().Format(time.DateOnly))
	}
	return 0
}

func cmdSandboxBrowserProxyAdd(args []string) int {
	flags, positional := splitArgsForFlags(args, "accept-aup")
	fs := newFlagSet("sandbox browser proxies add", flag.ContinueOnError)
	acceptAUP := fs.Bool("accept-aup", false, "accept the egress proxy addendum of the Acceptable Use Policy")
	country := fs.String("country", "", "the ISO country the proxy exits in, such as DE: sessions default to its language and timezone")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxBrowserProxyAddUsage, "sandbox-browser")
		return 1
	}
	if !*acceptAUP {
		printCommandValidation(os.Stderr, "traffic through your proxy is yours under the AUP's egress proxy addendum; pass --accept-aup to accept it\n")
		return 1
	}
	proxyURL, err := readProxyURL(osStdin, positional[0])
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	p, err := client.CreateSandboxEgressProxy(context.Background(), api.CreateSandboxEgressProxyRequest{Name: positional[0], URL: proxyURL, AcceptAUP: true,
		Country: strings.ToUpper(*country)})
	if err != nil {
		return printErr("Could not add the egress proxy", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(p))
	}
	PrintOK(osStdout, "Added egress proxy %s (%s://%s:%d)", p.Name, p.Scheme, p.Host, p.Port)
	_, _ = fmt.Fprintf(osStdout, "Use it: gregale sandbox session create --network web --egress-proxy %s\n", p.Name)
	return 0
}

func cmdSandboxBrowserProxyRm(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, sandboxBrowserProxyRmUsage, "sandbox-browser")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxEgressProxy(context.Background(), args[0]); err != nil {
		return printErr("Could not delete the egress proxy", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Deleted egress proxy %s", args[0])
	}
	return 0
}

// readProxyURL reads the proxy URL from piped stdin, or from a hidden
// prompt on a terminal, since it may carry the proxy's password.
func readProxyURL(r io.Reader, name string) (string, error) {
	hint := fmt.Errorf("pipe the proxy URL on stdin, e.g. gregale sandbox browser proxies add %s --accept-aup < proxy-url.txt", name)
	if readerIsTerminal(r) {
		if nonInteractive {
			return "", hint
		}
		line, err := readInteractivePassword(bufio.NewReader(r), "Proxy URL, e.g. http://user:pass@proxy.example.com:3128 (input hidden): ")
		if err != nil {
			return "", err
		}
		if line = strings.TrimSpace(line); line == "" {
			return "", errors.New("no proxy URL entered")
		}
		return line, nil
	}
	line, err := bufio.NewReader(io.LimitReader(r, 4096)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if line = strings.TrimSpace(line); line == "" {
		return "", hint
	}
	return line, nil
}
