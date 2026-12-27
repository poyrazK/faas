package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

const millicentsPerCent = 1000

// cmdAccountsMarketCredit gives an account test money for the service
// marketplace (ADR-20261224104108). It never becomes real money.
func cmdAccountsMarketCredit(args []string) int {
	const action = "market-credit"
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	fs.SetOutput(osStderr)
	accountID := fs.String("account-id", "", "account id (uuid)")
	cents := fs.Int64("cents", 0, "test credit in US cents")
	grantID := fs.String("grant-id", "", "grant id (uuid); repeat it to retry a grant safely (generated when empty)")
	reason := fs.String("reason", "", "audit reason slug ([a-z0-9_]{1,64})")
	traceID := fs.String("trace-id", "", "OTel 32-char-hex trace id (auto-generated when empty)")
	ack := fs.Bool("yes", false, "acknowledge the grant")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	id, ok := validateAccountCommand(fs, action, *accountID)
	if !ok {
		return 2
	}
	if *traceID == "" {
		*traceID = wire.NewTraceID()
	}
	if *grantID == "" {
		*grantID = uuid.NewString()
	}
	refusal := ""
	switch {
	case *cents < 1 || *cents > api.MarketMaxCreditMillicents/millicentsPerCent:
		refusal = "--cents must be between 1 and 1000000"
	case uuid.Validate(*grantID) != nil:
		refusal = "--grant-id must be a UUID"
	case !accountReasonShape.MatchString(strings.TrimSpace(*reason)):
		refusal = "--reason is required and must match [a-z0-9_]{1,64}"
	case !*ack || !accountTraceIDShape.MatchString(*traceID):
		refusal = "--yes is required, and --trace-id must be 32 lowercase hex characters"
	}
	if refusal != "" {
		_, _ = fmt.Fprintf(osStderr, "gregalectl accounts %s: %s\n", action, refusal)
		return 2
	}
	return postAccountMarketCredit(id, *grantID, strings.TrimSpace(*reason), *traceID, *cents)
}

func postAccountMarketCredit(id, grantID, reason, traceID string, cents int64) int {
	fail := func(err error) int {
		_, _ = fmt.Fprintf(osStderr, "gregalectl accounts market-credit: %v (retry with --grant-id %s)\n", err, grantID)
		return 1
	}
	sess, err := loadOperatorSession()
	if err != nil {
		return fail(err)
	}
	query := url.Values{"confirm": {"true"}, "grant_id": {grantID}, "reason": {reason}, "millicents": {strconv.FormatInt(cents*millicentsPerCent, 10)}}
	headers := make(http.Header)
	headers.Set(operatorTraceIDHeader, traceID)
	path := "/v1/admin/ops/accounts/" + url.PathEscape(id) + "/market-credit?" + query.Encode()
	var response api.ObsMarketCreditResponse
	if err := newOperatorHTTPClient(&sess).doJSONWithHeaders(context.Background(), http.MethodPost, path, nil, &response, true, nil, headers); err != nil {
		return fail(err)
	}
	if jsonEnabled() {
		return emitOperatorJSON(response)
	}
	_, _ = fmt.Fprintf(osStdout, "action=market-credit account_id=%s grant_id=%s balance_cents=%d test_money=true trace_id=%s\n",
		response.AccountID, response.GrantID, response.Balance.BalanceMillicents/millicentsPerCent, traceID)
	return 0
}
