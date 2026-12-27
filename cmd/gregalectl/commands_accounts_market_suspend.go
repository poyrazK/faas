package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

// cmdAccountsMarketSuspend stops new calls to a marketplace service, or lifts
// that (ADR-20261224104108). Running calls finish and settle.
func cmdAccountsMarketSuspend(args []string) int {
	const action = "market-suspend"
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	fs.SetOutput(osStderr)
	service := fs.String("service", "", "service address, publisher/name")
	restore := fs.Bool("restore", false, "lift the suspension; the publisher then publishes the service again")
	reason := fs.String("reason", "", "audit reason slug ([a-z0-9_]{1,64})")
	traceID := fs.String("trace-id", "", "OTel 32-char-hex trace id (auto-generated when empty)")
	ack := fs.Bool("yes", false, "acknowledge the change")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *traceID == "" {
		*traceID = wire.NewTraceID()
	}
	publisher, name, ok := strings.Cut(*service, "/")
	if !ok || publisher == "" || name == "" || fs.NArg() != 0 || !*ack || !accountReasonShape.MatchString(*reason) || !accountTraceIDShape.MatchString(*traceID) {
		_, _ = fmt.Fprintf(osStderr, "gregalectl accounts %s: --service publisher/name, --reason matching [a-z0-9_]{1,64} and --yes are required, and --trace-id must be 32 lowercase hex characters\n", action)
		return 2
	}
	sess, err := loadOperatorSession()
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl accounts %s: %v\n", action, err)
		return 1
	}
	change := "suspend"
	if *restore {
		change = "restore"
	}
	path := "/v1/admin/ops/market/" + url.PathEscape(publisher) + "/" + url.PathEscape(name) + "/" + change + "?" +
		url.Values{"confirm": {"true"}, "reason": {*reason}}.Encode()
	headers := http.Header{}
	headers.Set(operatorTraceIDHeader, *traceID)
	var response api.ObsMarketListingResponse
	if err := newOperatorHTTPClient(&sess).doJSONWithHeaders(context.Background(), http.MethodPost, path, nil, &response, true, nil, headers); err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl accounts %s: %v\n", action, err)
		return 1
	}
	if jsonEnabled() {
		return emitOperatorJSON(response)
	}
	_, _ = fmt.Fprintf(osStdout, "action=%s service=%s state=%s trace_id=%s\n", action, response.Address, response.State, *traceID)
	return 0
}
