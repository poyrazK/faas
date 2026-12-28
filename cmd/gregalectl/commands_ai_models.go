package main

// commands_ai_models.go: the suppliers and models Gregale resells through the
// AI gateway, plan allowances and account credit (ADR-20261223123851).

import (
	"bufio"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const dispatchAIModels = "ai-models"

const aiModelsAdminPath = "/v1/admin/ai-models"

func cmdAIModels(args []string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(osStderr, "gregalectl ai-models: missing subcommand; want list|supplier|model|allowances|grant")
		return 2
	}
	switch args[0] {
	case "list":
		return cmdAIModelsList(args[1:])
	case "supplier":
		return cmdAIModelsSupplier(args[1:])
	case "model":
		return cmdAIModelsModel(args[1:])
	case "allowances":
		return cmdAIModelsAllowances(args[1:])
	case "grant":
		return cmdAIModelsGrant(args[1:])
	default:
		_, _ = fmt.Fprintf(osStderr, "gregalectl ai-models: unknown subcommand %q\n", args[0])
		return 2
	}
}

// usdMillicents reads a dollar amount with at most five decimals exactly.
func usdMillicents(value string) (int64, bool) {
	whole, fraction, _ := strings.Cut(strings.TrimSpace(value), ".")
	if whole == "" || len(fraction) > 5 || strings.ContainsAny(whole+fraction, "+-_ ") {
		return 0, false
	}
	dollars, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || dollars > api.MaxOutboundAICostMillicents/100_000 {
		return 0, false
	}
	part, err := strconv.ParseInt(fraction+strings.Repeat("0", 5-len(fraction)), 10, 64)
	return dollars*100_000 + part, err == nil
}

func usdFromMillicents(v int64) string {
	sign := ""
	if v < 0 {
		sign, v = "-", -v
	}
	return fmt.Sprintf("%s$%d.%05d", sign, v/100_000, v%100_000)
}

// usdFlags reads named dollar flags, reporting the first bad one.
func usdFlags(label string, flags map[string]*string, targets map[string]*int64) bool {
	for name, value := range flags {
		amount, ok := usdMillicents(*value)
		if !ok {
			_, _ = fmt.Fprintf(osStderr, "gregalectl %s: --%s must be US dollars with at most 5 decimals\n", label, name)
			return false
		}
		*targets[name] = amount
	}
	return true
}

func aiModelsSaved(label, detail string) int {
	if jsonEnabled() {
		return emitOperatorJSON(map[string]any{"saved": true})
	}
	_, _ = fmt.Fprintf(osStdout, "%s saved: %s\n", label, detail)
	return 0
}

func cmdAIModelsList(args []string) int {
	const label = "ai-models list"
	if !parseOperatorFlags(flag.NewFlagSet(label, flag.ContinueOnError), args) {
		return 2
	}
	var out api.AIModelCatalog
	if code := operatorAPIRequest(label, http.MethodGet, aiModelsAdminPath, nil, &out, "", false); code != 0 {
		return code
	}
	if jsonEnabled() {
		return emitOperatorJSON(out)
	}
	for _, s := range out.Suppliers {
		_, _ = fmt.Fprintf(osStdout, "supplier=%s origin=%s enabled=%t key=%t today=%s limit=%s resale_approval=%q\n", s.Name, s.Origin, s.Enabled,
			s.KeyConfigured, usdFromMillicents(s.SpentTodayMillicents), usdFromMillicents(s.DailyCostLimitMillicents), s.ResaleApproval)
	}
	for _, m := range out.Models {
		_, _ = fmt.Fprintf(osStdout, "model=%s supplier=%s supplier_model=%s kind=%s enabled=%t input=%s cached=%s output=%s\n", m.Name, m.Supplier, m.SupplierModel,
			m.Kind, m.Enabled, usdFromMillicents(m.InputMillicentsPerMTok), usdFromMillicents(m.CachedInputMillicentsPerMTok), usdFromMillicents(m.OutputMillicentsPerMTok))
	}
	_, _ = fmt.Fprintf(osStdout, "allowances hobby=%s pro=%s scale=%s\n", usdFromMillicents(out.Allowances.HobbyMillicents),
		usdFromMillicents(out.Allowances.ProMillicents), usdFromMillicents(out.Allowances.ScaleMillicents))
	return 0
}

func cmdAIModelsSupplier(args []string) int {
	const label = "ai-models supplier"
	fs := flag.NewFlagSet(label, flag.ContinueOnError)
	name := fs.String("name", "", "supplier name")
	origin := fs.String("origin", "", "HTTPS origin of its OpenAI-compatible API, without /v1")
	approval := fs.String("resale-approval", "", "reference to the supplier's written resale approval")
	limit := fs.String("daily-limit", "", "UTC-day cost limit in US dollars")
	keyStdin := fs.Bool("key-stdin", false, "read a new API key from stdin")
	enabled := fs.Bool("enabled", false, "serve this supplier's models")
	if !parseOperatorFlags(fs, args) {
		return 2
	}
	if !api.ValidAIModelSupplierName(*name) || *origin == "" {
		_, _ = fmt.Fprintf(osStderr, "gregalectl %s: --name and --origin are required\n", label)
		return 2
	}
	req := api.PutAIModelSupplierRequest{Origin: *origin, ResaleApproval: *approval, Enabled: *enabled}
	if !usdFlags(label, map[string]*string{"daily-limit": limit}, map[string]*int64{"daily-limit": &req.DailyCostLimitMillicents}) {
		return 2
	}
	if *keyStdin {
		line, _ := bufio.NewReader(operatorStdin).ReadString('\n')
		if req.APIKey = strings.TrimSpace(line); req.APIKey == "" {
			_, _ = fmt.Fprintf(osStderr, "gregalectl %s: no key on stdin\n", label)
			return 2
		}
	}
	if code := operatorAPIRequest(label, http.MethodPut, aiModelsAdminPath+"/suppliers/"+url.PathEscape(*name), req, nil, "", false); code != 0 {
		return code
	}
	return aiModelsSaved("supplier", *name)
}

func cmdAIModelsModel(args []string) int {
	const label = "ai-models model"
	fs := flag.NewFlagSet(label, flag.ContinueOnError)
	var m api.AISuppliedModel
	fs.StringVar(&m.Name, "name", "", "public model name")
	fs.StringVar(&m.Supplier, "supplier", "", "supplier name")
	fs.StringVar(&m.SupplierModel, "supplier-model", "", "the supplier's name for the model")
	fs.StringVar(&m.Kind, "kind", api.AIModelKindChat, "chat or embeddings")
	fs.StringVar(&m.OutputLimitField, "output-limit-field", "max_tokens", "max_tokens or max_completion_tokens, whichever the supplier honors")
	input := fs.String("input", "", "US dollars per million input tokens")
	cached := fs.String("cached-input", "", "US dollars per million cached input tokens (default --input)")
	output := fs.String("output", "0", "US dollars per million output tokens")
	fs.Int64Var(&m.ContextTokens, "context", 0, "context window in tokens")
	fs.Int64Var(&m.MaxOutputTokens, "max-output", 0, "largest answer in tokens")
	fs.BoolVar(&m.Enabled, "enabled", false, "offer the model to customers")
	if !parseOperatorFlags(fs, args) {
		return 2
	}
	if *cached == "" {
		cached = input
	}
	if !usdFlags(label, map[string]*string{"input": input, "cached-input": cached, "output": output},
		map[string]*int64{"input": &m.InputMillicentsPerMTok, "cached-input": &m.CachedInputMillicentsPerMTok, "output": &m.OutputMillicentsPerMTok}) {
		return 2
	}
	if !m.Valid() {
		_, _ = fmt.Fprintf(osStderr, "gregalectl %s: --name, --supplier, --supplier-model, --input and --context are required; chat models also need --output and --max-output\n", label)
		return 2
	}
	if code := operatorAPIRequest(label, http.MethodPut, aiModelsAdminPath+"/models", m, nil, "", true); code != 0 {
		return code
	}
	return aiModelsSaved("model", m.Name)
}

func cmdAIModelsAllowances(args []string) int {
	const label = "ai-models allowances"
	fs := flag.NewFlagSet(label, flag.ContinueOnError)
	hobby := fs.String("hobby", "", "US dollars a month on Hobby")
	pro := fs.String("pro", "", "US dollars a month on Pro")
	scale := fs.String("scale", "", "US dollars a month on Scale")
	if !parseOperatorFlags(fs, args) {
		return 2
	}
	var req api.AIModelAllowances
	if !usdFlags(label, map[string]*string{"hobby": hobby, "pro": pro, "scale": scale},
		map[string]*int64{"hobby": &req.HobbyMillicents, "pro": &req.ProMillicents, "scale": &req.ScaleMillicents}) {
		return 2
	}
	if code := operatorAPIRequest(label, http.MethodPut, aiModelsAdminPath+"/allowances", req, nil, "", true); code != 0 {
		return code
	}
	return aiModelsSaved("allowances", fmt.Sprintf("hobby=%s pro=%s scale=%s", *hobby, *pro, *scale))
}

func cmdAIModelsGrant(args []string) int {
	const label = "ai-models grant"
	fs := flag.NewFlagSet(label, flag.ContinueOnError)
	accountID := fs.String("account-id", "", "account id (uuid)")
	amount := fs.String("amount", "", "credit in US dollars")
	note := fs.String("note", "", "note the customer sees (3..500 chars)")
	ack := fs.Bool("yes", false, "acknowledge granting credit")
	if !parseOperatorFlags(fs, args) {
		return 2
	}
	id, ok := validOperatorUUID(label, "account-id", *accountID)
	if !ok {
		return 2
	}
	text, ok := validOperatorNote(label, "note", *note)
	if !ok {
		return 2
	}
	req := api.GrantAIModelCreditRequest{Note: text}
	if !usdFlags(label, map[string]*string{"amount": amount}, map[string]*int64{"amount": &req.AmountMillicents}) {
		return 2
	}
	if req.AmountMillicents == 0 || !*ack {
		_, _ = fmt.Fprintf(osStderr, "gregalectl %s: --amount must be positive and --yes is required\n", label)
		return 2
	}
	// Re-running the same command is a retry; a second equal grant needs
	// another note.
	key := stableOperatorKey("ctl-ai-credit-", id, strconv.FormatInt(req.AmountMillicents, 10), text)
	var balance api.AIModelCreditGrant
	if code := operatorAPIRequest(label, http.MethodPost, "/v1/admin/accounts/"+url.PathEscape(id)+"/ai-model-credit", req, &balance, key, false); code != 0 {
		return code
	}
	if jsonEnabled() {
		return emitOperatorJSON(balance)
	}
	if balance.AlreadyGranted {
		_, _ = fmt.Fprintf(osStdout, "account_id=%s granted=0 credit=%s\nThis grant was already made; nothing was added. For another equal grant, change --note\n", id, usdFromMillicents(balance.CreditMillicents))
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "account_id=%s granted=%s credit=%s\n", id, usdFromMillicents(req.AmountMillicents), usdFromMillicents(balance.CreditMillicents))
	return 0
}
