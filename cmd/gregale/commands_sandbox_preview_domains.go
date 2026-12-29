package main

// `gregale sandbox preview domain` manages the account's own domains for
// sandbox previews (ADR-20261225220552): add prints the DNS records to
// publish, verify checks them now.

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxPreviewDomainsUsage = "usage: gregale sandbox preview domain <list | add DOMAIN | get DOMAIN | verify DOMAIN | remove DOMAIN>"

func cmdSandboxPreviewDomains(args []string) int {
	if len(args) == 1 && args[0] == subList {
		return sandboxPreviewDomainList()
	}
	if len(args) != 2 || args[1] == "" {
		PrintUsage(os.Stderr, sandboxPreviewDomainsUsage, "sandbox-preview-domains")
		return 1
	}
	domain := args[1]
	switch args[0] {
	case subAdd:
		return sandboxPreviewDomainRun("Could not add the preview domain", func(ctx context.Context, c *api.Client) (api.SandboxPreviewDomain, error) {
			return c.CreateSandboxPreviewDomain(ctx, api.CreateSandboxPreviewDomainRequest{Domain: domain})
		})
	case subGet:
		return sandboxPreviewDomainRun("Could not read the preview domain", func(ctx context.Context, c *api.Client) (api.SandboxPreviewDomain, error) {
			return c.SandboxPreviewDomain(ctx, domain)
		})
	case "verify":
		return sandboxPreviewDomainRun("Could not check the preview domain", func(ctx context.Context, c *api.Client) (api.SandboxPreviewDomain, error) {
			return c.VerifySandboxPreviewDomain(ctx, domain)
		})
	case "remove":
		return sandboxPreviewDomainRemove(domain)
	}
	PrintUsage(os.Stderr, sandboxPreviewDomainsUsage, "sandbox-preview-domains")
	return 1
}

func sandboxPreviewDomainRun(failed string, call func(context.Context, *api.Client) (api.SandboxPreviewDomain, error)) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	d, err := call(context.Background(), client)
	if err != nil {
		return printErr(failed, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	printSandboxPreviewDomain(osStdout, d)
	return 0
}

func sandboxPreviewDomainRemove(domain string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxPreviewDomain(context.Background(), domain); err != nil {
		return printErr("Could not remove the preview domain", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"domain": domain, "removed": true}))
	}
	PrintOK(osStdout, "Removed "+domain+"; its preview addresses stop answering within seconds")
	return 0
}

func sandboxPreviewDomainList() int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.SandboxPreviewDomains(context.Background())
	if err != nil {
		return printErr("Could not list the preview domains", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No preview domains. Add one with `gregale sandbox preview domain create preview.example.com`.")
		return 0
	}
	for _, d := range list.Items {
		_, _ = fmt.Fprintf(osStdout, "%s  %s\n", d.Domain, d.State)
	}
	return 0
}

func printSandboxPreviewDomain(w io.Writer, d api.SandboxPreviewDomain) {
	_, _ = fmt.Fprintf(w, "%s  %s\n", d.Domain, d.State)
	if d.State == api.SandboxPreviewDomainActive {
		_, _ = fmt.Fprintf(w, "  Previews answer at https://<port>-<sandbox id>.%s\n", d.Domain)
	}
	_, _ = fmt.Fprintln(w, "  DNS records:")
	for _, r := range d.Records {
		mark := "missing"
		if r.OK {
			mark = "ok"
		}
		_, _ = fmt.Fprintf(w, "    %-7s %-5s %s -> %s  (%s)\n", mark, r.Type, r.Name, r.Value, r.Purpose)
	}
	if d.CertificateExpiresAt != nil {
		_, _ = fmt.Fprintf(w, "  Certificate valid until %s\n", d.CertificateExpiresAt.UTC().Format(time.DateOnly))
	}
	if d.CertificateError != "" {
		_, _ = fmt.Fprintf(w, "  Last certificate order failed: %s\n", d.CertificateError)
		if d.NextAttemptAt != nil {
			_, _ = fmt.Fprintf(w, "  Next attempt at %s\n", d.NextAttemptAt.UTC().Format(time.RFC3339))
		}
	}
	if d.Warning != "" {
		_, _ = fmt.Fprintf(w, "  Warning: %s.\n", d.Warning)
	}
	if d.State == api.SandboxPreviewDomainPending {
		_, _ = fmt.Fprintf(w, "  Publish the missing records, then run `gregale sandbox preview domain verify %s`.\n", d.Domain)
	}
}
