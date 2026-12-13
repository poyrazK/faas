package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/internalmail"
)

// Customer email tenant standings (ADR-20261209094951 §7): list paused,
// suspended and held customers, read one, suspend one (the kill switch) and
// resume one after review.
func parseTenantCommand(args []string, diagnostics io.Writer) (command, error) {
	key := args[1]
	fs := flag.NewFlagSet("mailctl tenants "+key, flag.ContinueOnError)
	fs.SetOutput(diagnostics)
	var namespace, after string
	var reviewed bool
	var audit internalmail.OperatorAuditInput
	limit := api.InternalMailOperatorPageSize
	expected := int64(-1)
	switch key {
	case "list":
		addPageFlags(fs, &limit, &after)
	case "standing", "suspend", "resume":
		fs.StringVar(&namespace, "namespace", "", "tenant namespace t-<32 hex>")
		if key != "standing" {
			addAuditFlags(fs, &audit)
		}
		if key == "resume" {
			fs.Int64Var(&expected, "expected-revision", -1, "standing revision from tenants standing")
			fs.BoolVar(&reviewed, "confirmed-reviewed", false, "operator reviewed the cause and evidence")
		}
	default:
		return command{}, fmt.Errorf("unknown tenants command; use mailctl help")
	}
	if err := fs.Parse(args[2:]); err != nil {
		return command{}, err
	}
	if fs.NArg() != 0 {
		return command{}, fmt.Errorf("positional arguments are not accepted")
	}
	if key == "list" {
		if limit < 1 || limit > api.InternalMailMaxOperatorPageSize || after != "" && !strings.HasPrefix(after, "t-") {
			return command{}, fmt.Errorf("invalid page bounds")
		}
		query := url.Values{"limit": {strconv.Itoa(limit)}}
		if after != "" {
			query.Set("after", after)
		}
		return command{http.MethodGet, internalmail.TenantStandingPath + "?" + query.Encode(), nil}, nil
	}
	if !internalmail.ValidTenantNamespace(namespace) {
		return command{}, fmt.Errorf("--namespace must be t- followed by 32 lowercase hex characters")
	}
	root := internalmail.TenantStandingPath + "/" + namespace
	switch key {
	case "standing":
		return command{http.MethodGet, root + "/standing", nil}, nil
	case "suspend":
		if audit.Validate() != nil {
			return command{}, fmt.Errorf("suspend requires all audit flags")
		}
		return command{http.MethodPost, root + "/suspend", audit}, nil
	}
	input := internalmail.TenantResumeRequest{OperatorAuditInput: audit, ExpectedRevision: &expected, ConfirmedReviewed: reviewed}
	if input.Validate() != nil {
		return command{}, fmt.Errorf("resume requires a positive revision, --confirmed-reviewed and all audit flags")
	}
	return command{http.MethodPost, root + "/resume", input}, nil
}
