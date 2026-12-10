package api

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/http/httpguts"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// Per-consumer upstream credentials (ADR-20261206150000): a seller declares
// the credentials its consumers supply; each consumer's values are sealed to
// the consumer seal domain and reach the app per call, by header or by a
// fetch ticket, without the gateway or the seller ever reading them.

// Delivery modes of a consumer credential field.
const (
	ConsumerCredentialDeliveryHeader = "header"
	ConsumerCredentialDeliveryFetch  = "fetch"
)

// Headers the gateway and vmmd own. The gateway removes every client-sent
// header with one of these prefixes before it stamps its own.
const (
	// ConsumerIDHeader carries the calling consumer's ID to the app.
	ConsumerIDHeader = "Gregale-Consumer-Id"
	// ConsumerHeaderPrefix and CredentialHeaderPrefix are reserved.
	ConsumerHeaderPrefix   = "Gregale-Consumer-"
	CredentialHeaderPrefix = "Gregale-Credential-"
	// CredentialTicketHeader carries a fetch-mode ticket (§5).
	CredentialTicketHeader = "Gregale-Credential-Ticket"
)

// ConsumerCredentialSealNamespace prefixes the secretbox namespace of a
// sealed consumer credential value.
const ConsumerCredentialSealNamespace = "consumer-credential"

// ConsumerCredentialNamespace is the authenticated namespace a value is
// sealed under: it names the account, consumer and field, so secretd opens a
// value only for the row it was written to, and a value copied into another
// consumer's row or field fails.
func ConsumerCredentialNamespace(accountID, consumerID, name string) string {
	return ConsumerCredentialSealNamespace + "/" + strings.ToLower(accountID) + "/" + strings.ToLower(consumerID) + "/" + name
}

// MCP URL-mode elicitation (MCP 2025-11-25): a request that needs the user
// to visit a URL first fails with this JSON-RPC code.
const MCPURLElicitationRequiredCode = -32042

// Problem codes.
const (
	CodeConsumerCredentialRequired     = "consumer_credential_required"
	CodeConsumerCredentialsUnavailable = "consumer_credentials_unavailable"
	CodeConsumerCredentialInvalid      = "consumer_credential_invalid"
	CodeConsumerCredentialsRateLimited = "consumer_credentials_rate_limited"
	CodeConsumerCredentialFieldLimit   = "consumer_credential_field_limit_exceeded"
)

// ConsumerCredentialField is one credential a seller asks consumers for.
type ConsumerCredentialField struct {
	Name      string    `json:"name"`
	Label     string    `json:"label"`
	HelpURL   string    `json:"help_url,omitempty"`
	Pattern   string    `json:"pattern,omitempty"`
	Required  bool      `json:"required"`
	Delivery  string    `json:"delivery"`
	CreatedAt time.Time `json:"created_at,omitzero"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
	// SetCount is how many consumers stored a value (seller view only).
	SetCount int `json:"set_count,omitempty"`
}

// PutConsumerCredentialFieldRequest declares or replaces one field. Required
// defaults to true and Delivery to header.
type PutConsumerCredentialFieldRequest struct {
	Label    string `json:"label"`
	HelpURL  string `json:"help_url,omitempty"`
	Pattern  string `json:"pattern,omitempty"`
	Required *bool  `json:"required,omitempty"`
	Delivery string `json:"delivery,omitempty"`
}

// ConsumerCredentialFieldsResponse lists an app's fields.
type ConsumerCredentialFieldsResponse struct {
	Fields []ConsumerCredentialField `json:"fields"`
}

// PutConsumerCredentialRequest stores one value for the calling consumer.
type PutConsumerCredentialRequest struct {
	Value string `json:"value"`
}

// ConsumerCredentialStatus is one field as a consumer sees it: never the
// value, only whether it is set.
type ConsumerCredentialStatus struct {
	Name      string     `json:"name"`
	Label     string     `json:"label"`
	HelpURL   string     `json:"help_url,omitempty"`
	Required  bool       `json:"required"`
	Set       bool       `json:"set"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// ConsumerCredentialsResponse is a consumer's view of an app's fields.
type ConsumerCredentialsResponse struct {
	Credentials []ConsumerCredentialStatus `json:"credentials"`
	// SetupURL opens the hosted page, when the caller may use it.
	SetupURL string `json:"setup_url,omitempty"`
}

var consumerCredentialName = lazyregexp.New(`^[a-z][a-z0-9_]{0,31}$`)

// ValidConsumerCredentialName reports whether name can name a field.
// "ticket" is reserved: its header is CredentialTicketHeader.
func ValidConsumerCredentialName(name string) bool {
	return name != "ticket" && consumerCredentialName.MatchString(name)
}

// ConsumerCredentialHeaderName is the header a header-mode field reaches
// the app in: Gregale-Credential- and the name with '_' as '-'.
func ConsumerCredentialHeaderName(name string) string {
	return CredentialHeaderPrefix + strings.ReplaceAll(name, "_", "-")
}

// ReservedConsumerHeader reports whether a header name belongs to the
// gateway (§3); a client-sent one is removed.
func ReservedConsumerHeader(name string) bool {
	return hasPrefixFold(name, ConsumerHeaderPrefix) || hasPrefixFold(name, CredentialHeaderPrefix)
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// NormalizeConsumerCredentialField validates a declaration and fills its
// defaults.
func NormalizeConsumerCredentialField(name string, req PutConsumerCredentialFieldRequest) (ConsumerCredentialField, error) {
	f := ConsumerCredentialField{Name: name, Label: strings.TrimSpace(req.Label), HelpURL: strings.TrimSpace(req.HelpURL),
		Pattern: req.Pattern, Required: true, Delivery: req.Delivery}
	if req.Required != nil {
		f.Required = *req.Required
	}
	if f.Delivery == "" {
		f.Delivery = ConsumerCredentialDeliveryHeader
	}
	switch {
	case !ValidConsumerCredentialName(f.Name):
		return f, fmt.Errorf("credential name must be 1 to %d bytes of lowercase letters, digits and '_', starting with a letter",
			ConsumerCredentialNameMaxBytes)
	case f.Label == "" || len(f.Label) > ConsumerCredentialLabelMaxBytes || !utf8.ValidString(f.Label):
		return f, fmt.Errorf("credential label must be 1 to %d bytes", ConsumerCredentialLabelMaxBytes)
	case f.Delivery != ConsumerCredentialDeliveryHeader && f.Delivery != ConsumerCredentialDeliveryFetch:
		return f, fmt.Errorf("credential delivery must be %q or %q", ConsumerCredentialDeliveryHeader, ConsumerCredentialDeliveryFetch)
	case len(f.Pattern) > ConsumerCredentialPatternMaxBytes:
		return f, fmt.Errorf("credential pattern must be at most %d bytes", ConsumerCredentialPatternMaxBytes)
	}
	if f.HelpURL != "" {
		u, err := url.Parse(f.HelpURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(f.HelpURL) > ConsumerCredentialHelpURLMaxBytes {
			return f, fmt.Errorf("credential help URL must be an https URL of at most %d bytes", ConsumerCredentialHelpURLMaxBytes)
		}
	}
	if f.Pattern != "" {
		if _, err := regexp.Compile(f.Pattern); err != nil {
			return f, fmt.Errorf("credential pattern is not a valid regular expression: %w", err)
		}
	}
	return f, nil
}

// ValidateConsumerCredentialValue checks a value against its field. The
// error never quotes the value.
func ValidateConsumerCredentialValue(f ConsumerCredentialField, value string) error {
	if value == "" || len(value) > ConsumerCredentialValueMaxBytes || !httpguts.ValidHeaderFieldValue(value) ||
		strings.TrimSpace(value) != value {
		return fmt.Errorf("%s must be 1 to %d bytes of printable text without leading or trailing spaces",
			f.Label, ConsumerCredentialValueMaxBytes)
	}
	if f.Pattern != "" {
		re, err := regexp.Compile(f.Pattern)
		if err != nil || !re.MatchString(value) {
			return fmt.Errorf("%s does not have the expected format", f.Label)
		}
	}
	return nil
}
