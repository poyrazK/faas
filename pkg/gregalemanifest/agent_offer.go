package gregalemanifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

// AgentOfferConfig sells the agent to the account's platform tenants
// (ADR-20261222164500 amendment 9). The block of the released version is the
// agent's offer: a release or a rollback changes both, and a release without
// the block withdraws it. PriceUSD charges each run that succeeds; Usage
// charges what each run uses.
type AgentOfferConfig struct {
	Title       string                 `yaml:"title"`
	Description string                 `yaml:"description,omitempty"`
	PriceUSD    string                 `yaml:"price_usd,omitempty"`
	Usage       *AgentOfferUsageConfig `yaml:"usage,omitempty"`
	// FailedChecks charges a run at PriceUSD whose outcome checks failed for
	// what it used, at most that price. Without it such a run is free.
	FailedChecks *AgentOfferFailedChecksConfig `yaml:"failed_checks,omitempty"`
	ModelKey     string                        `yaml:"model_key,omitempty"`
	InputSchema  OrderedJSON                   `yaml:"input_schema,omitempty"`
	Start        bool                          `yaml:"customer_start,omitempty"`
	TrialRuns    int                           `yaml:"trial_runs,omitempty"`
	Files        string                        `yaml:"files,omitempty"`
	Chat         bool                          `yaml:"chat,omitempty"`
	// ChatPricing is message, or conversation to charge PriceUSD once for up
	// to ChatMessagesMax messages.
	ChatPricing     string `yaml:"chat_pricing,omitempty"`
	ChatMessagesMax int    `yaml:"chat_messages_max,omitempty"`
	// ChatPerson lets a person of the seller's take over a conversation.
	ChatPerson  bool                    `yaml:"chat_person,omitempty"`
	Connections []AgentOfferConnections `yaml:"connections,omitempty"`
}

// AgentOfferUsageConfig prices what a run uses. ChargeFailedRuns has no
// default: whether customers pay for failures is the seller's to decide.
type AgentOfferUsageConfig struct {
	AIMarkupPercent     string `yaml:"ai_markup_percent,omitempty"`
	ComputeUSDPerGBHour string `yaml:"compute_usd_per_gb_hour"`
	ChargeFailedRuns    *bool  `yaml:"charge_failed_runs"`
	// ChargeFailedChecks says the same of runs whose outcome checks failed;
	// absent follows ChargeFailedRuns.
	ChargeFailedChecks *bool `yaml:"charge_failed_checks,omitempty"`
}

// AgentOfferFailedChecksConfig prices what a run used.
type AgentOfferFailedChecksConfig struct {
	AIMarkupPercent     string `yaml:"ai_markup_percent,omitempty"`
	ComputeUSDPerGBHour string `yaml:"compute_usd_per_gb_hour"`
}

// AgentOfferConnections is an account of the customer's the agent works on.
type AgentOfferConnections struct {
	Provider string   `yaml:"provider"`
	Scopes   []string `yaml:"scopes"`
}

var (
	offerAmount  = regexp.MustCompile(`^[0-9]{1,8}(\.[0-9]{1,5})?$`)
	offerPercent = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,2})?$`)
)

// Request is the block as PUT /v1/agent-offers/{agent} takes it. The deploy
// checks it as that route does.
func (o *AgentOfferConfig) Request() (api.AgentOfferRequest, error) {
	out := api.AgentOfferRequest{Title: o.Title, Description: o.Description, ModelKey: o.ModelKey, InputSchema: json.RawMessage(o.InputSchema),
		CustomerStart: o.Start, TrialRuns: o.TrialRuns, Files: o.Files, Chat: o.Chat,
		ChatPricing: o.ChatPricing, ChatMessagesMax: o.ChatMessagesMax, ChatPerson: o.ChatPerson}
	for _, c := range o.Connections {
		out.Connections = append(out.Connections, api.AgentOfferConnection{Provider: c.Provider, Scopes: c.Scopes})
	}
	switch {
	case (o.PriceUSD == "") == (o.Usage == nil):
		return out, errors.New("set either price_usd, for each run that succeeds, or usage")
	case o.Usage == nil:
		price, err := scaled("price_usd", o.PriceUSD, offerAmount, 100_000)
		out.Pricing = api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price}
		if err != nil || o.FailedChecks == nil {
			return out, err
		}
		charge := true
		out.Pricing.ChargeFailedChecks = &charge
		return out, usagePrices("failed_checks", o.FailedChecks.ComputeUSDPerGBHour, o.FailedChecks.AIMarkupPercent, &out.Pricing)
	case o.FailedChecks != nil:
		return out, errors.New("failed_checks goes with price_usd; with usage, set usage.charge_failed_checks")
	}
	out.Pricing = api.AgentOfferPricing{Model: api.AgentPricingUsage, ChargeFailedRuns: o.Usage.ChargeFailedRuns, ChargeFailedChecks: o.Usage.ChargeFailedChecks}
	return out, usagePrices("usage", o.Usage.ComputeUSDPerGBHour, o.Usage.AIMarkupPercent, &out.Pricing)
}

// usagePrices reads the prices of what a run uses from the named block.
func usagePrices(block, computeUSD, markupPercent string, out *api.AgentOfferPricing) error {
	compute, err := scaled(block+".compute_usd_per_gb_hour", computeUSD, offerAmount, 100_000)
	if err != nil {
		return err
	}
	out.ComputeMillicentsPerGBHour = &compute
	if markupPercent == "" {
		return nil
	}
	markup, err := scaled(block+".ai_markup_percent", markupPercent, offerPercent, 100)
	if err != nil {
		return err
	}
	out.AIMarkupBasisPoints = &markup
	return nil
}

// scaled multiplies a decimal that the pattern limits to as many places as
// the unit has.
func scaled(field, text string, pattern *regexp.Regexp, unit int64) (int64, error) {
	amount, ok := new(big.Rat).SetString(text)
	if !ok || !pattern.MatchString(text) {
		return 0, fmt.Errorf("%s %q must be a plain number of zero or more, such as 0.50", field, text)
	}
	return amount.Mul(amount, big.NewRat(unit, 1)).Num().Int64(), nil
}

// OrderedJSON is JSON written as YAML that keeps the order of its fields: a
// customer's form shows an input schema's properties in that order.
type OrderedJSON json.RawMessage

const orderedJSONDepth = 40

// UnmarshalYAML writes the node as JSON.
func (o *OrderedJSON) UnmarshalYAML(node *yaml.Node) error {
	var out bytes.Buffer
	if err := writeOrderedJSON(&out, node, orderedJSONDepth); err != nil {
		return err
	}
	*o = OrderedJSON(out.Bytes())
	return nil
}

// MarshalYAML writes the fields in the order they have. JSON is YAML.
func (o OrderedJSON) MarshalYAML() (any, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(o, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	blockStyle(doc.Content[0])
	return doc.Content[0], nil
}

func blockStyle(n *yaml.Node) {
	n.Style = 0
	for _, c := range n.Content {
		blockStyle(c)
	}
}

// writeOrderedJSON bounds both depth and size, so aliases cannot make a small
// file large.
func writeOrderedJSON(out *bytes.Buffer, n *yaml.Node, depth int) error {
	if depth == 0 || out.Len() > api.AgentOfferSchemaMaxBytes {
		return fmt.Errorf("line %d: the value is nested too deeply or is larger than %d bytes", n.Line, api.AgentOfferSchemaMaxBytes)
	}
	switch n.Kind {
	case yaml.AliasNode:
		return writeOrderedJSON(out, n.Alias, depth-1)
	case yaml.MappingNode:
		return writeOrderedObject(out, n, depth)
	case yaml.SequenceNode:
		out.WriteByte('[')
		for i, item := range n.Content {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeOrderedJSON(out, item, depth-1); err != nil {
				return err
			}
		}
		out.WriteByte(']')
		return nil
	}
	var value any
	if err := n.Decode(&value); err != nil {
		return err
	}
	if n.ShortTag() == "!!timestamp" { // JSON has no dates: keep what was written
		value = n.Value
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	out.Write(raw)
	return nil
}

func writeOrderedObject(out *bytes.Buffer, n *yaml.Node, depth int) error {
	seen := map[string]bool{}
	out.WriteByte('{')
	for i := 0; i+1 < len(n.Content); i += 2 {
		key := n.Content[i]
		if key.Kind != yaml.ScalarNode || key.Tag == "!!merge" || seen[key.Value] {
			return fmt.Errorf("line %d: each key must be a name used once", key.Line)
		}
		seen[key.Value] = true
		if i > 0 {
			out.WriteByte(',')
		}
		name, err := json.Marshal(key.Value)
		if err != nil {
			return fmt.Errorf("line %d: %w", key.Line, err)
		}
		out.Write(name)
		out.WriteByte(':')
		if err := writeOrderedJSON(out, n.Content[i+1], depth-1); err != nil {
			return err
		}
	}
	out.WriteByte('}')
	return nil
}
