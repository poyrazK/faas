// adr: 20261218082208
package secretsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/secretimport"
)

// onePasswordTokenPrefix marks a 1Password service account token. Personal
// sessions and Connect tokens are not service accounts and are refused.
const onePasswordTokenPrefix = "ops_"

// ValidateOnePasswordToken refuses anything but a 1Password service
// account token.
func ValidateOnePasswordToken(token string) error {
	switch {
	case token == "":
		return errors.New("a 1Password service account token is required")
	case strings.ContainsAny(token, " \t\r\n"):
		return errors.New("the token is not a 1Password token")
	case !strings.HasPrefix(token, onePasswordTokenPrefix):
		return errors.New("use a 1Password service account token (ops_…) with read access to this one vault")
	}
	return nil
}

// OnePasswordRef names a vault or an item.
type OnePasswordRef struct{ ID, Title string }

// OnePasswordField is one item field: its label and value.
type OnePasswordField struct{ Label, Value string }

// OnePasswordClient is the part of 1Password a sync reads. The SDK adapter
// (pkg/secretsync/opsdk) implements it; tests fake it.
type OnePasswordClient interface {
	ListVaults(ctx context.Context) ([]OnePasswordRef, error)
	// ListItems lists the vault's active items.
	ListItems(ctx context.Context, vaultID string) ([]OnePasswordRef, error)
	// ItemFields returns the item's fields, notes left out.
	ItemFields(ctx context.Context, vaultID, itemID string) ([]OnePasswordField, error)
}

// OnePassword reads one item through a 1Password service account.
type OnePassword struct {
	// Open signs in with the service account token. Errors must be FetchErrors
	// or are read as provider_auth_failed.
	Open func(ctx context.Context, token string) (OnePasswordClient, error)
}

// Fetch reads op://<vault>/<item> and returns its fields as pairs, sorted by
// key, through the same parser as `env import`. The token must reach only
// the named vault, so a sync holds no more than it reads
// (ADR-20261218082208 §1).
func (o OnePassword) Fetch(ctx context.Context, token, source string) ([]secretimport.Pair, error) {
	src, err := secretimport.ParseSource(source)
	if err != nil || src.Provider != secretimport.OnePass {
		return nil, &FetchError{Code: CodeSourceInvalid, Err: errors.New("source must be op://<vault>/<item>")}
	}
	if err := ValidateOnePasswordToken(token); err != nil {
		return nil, &FetchError{Code: CodeProviderAuthFailed, Err: err}
	}
	if o.Open == nil {
		return nil, &FetchError{Code: CodeProviderUnavailable, Err: errors.New("1Password is not configured")}
	}
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	client, err := o.Open(ctx, token)
	if err != nil {
		return nil, asFetchError(err, CodeProviderAuthFailed, "sign in to 1Password")
	}
	vault, err := o.vault(ctx, client, src.Vault)
	if err != nil {
		return nil, err
	}
	items, err := client.ListItems(ctx, vault.ID)
	if err != nil {
		return nil, asFetchError(err, CodeProviderUnavailable, "list 1Password items")
	}
	item, err := pick(items, src.Item, "item")
	if err != nil {
		return nil, err
	}
	fields, err := client.ItemFields(ctx, vault.ID, item.ID)
	if err != nil {
		return nil, asFetchError(err, CodeProviderUnavailable, "read the 1Password item")
	}
	return onePasswordPairs(fields)
}

// vault finds the named vault and refuses a token that reaches any other.
func (o OnePassword) vault(ctx context.Context, client OnePasswordClient, name string) (OnePasswordRef, error) {
	vaults, err := client.ListVaults(ctx)
	if err != nil {
		return OnePasswordRef{}, asFetchError(err, CodeProviderUnavailable, "list 1Password vaults")
	}
	vault, err := pick(vaults, name, "vault")
	if err != nil {
		return OnePasswordRef{}, err
	}
	if len(vaults) > 1 {
		return OnePasswordRef{}, &FetchError{Code: CodeProviderAuthFailed, Err: fmt.Errorf(
			"the service account reaches %d vaults; make one with read access to %q only", len(vaults), name)}
	}
	return vault, nil
}

// pick matches a vault or item by ID, else by its one title, as `op` does.
func pick(refs []OnePasswordRef, name, noun string) (OnePasswordRef, error) {
	var byTitle []OnePasswordRef
	for _, r := range refs {
		if r.ID == name {
			return r, nil
		}
		if r.Title == name {
			byTitle = append(byTitle, r)
		}
	}
	switch len(byTitle) {
	case 1:
		return byTitle[0], nil
	case 0:
		return OnePasswordRef{}, &FetchError{Code: CodeProviderNotFound, Err: fmt.Errorf("the service account sees no 1Password %s %q", noun, name)}
	}
	return OnePasswordRef{}, &FetchError{Code: CodeSourceInvalid, Err: fmt.Errorf("%d 1Password %ss are titled %q; name it by its ID", len(byTitle), noun, name)}
}

// onePasswordPairs runs the fields through import's 1Password parser, which
// keeps fields with a label and a value.
func onePasswordPairs(fields []OnePasswordField) ([]secretimport.Pair, error) {
	type opField struct {
		Label string  `json:"label"`
		Value *string `json:"value"`
	}
	item := struct {
		Fields []opField `json:"fields"`
	}{Fields: make([]opField, 0, len(fields))}
	for _, f := range fields {
		item.Fields = append(item.Fields, opField{Label: f.Label, Value: &f.Value})
	}
	body, err := json.Marshal(item)
	if err != nil {
		return nil, &FetchError{Code: CodeSourceInvalid, Err: err}
	}
	if len(body) > secretimport.MaxOutputBytes {
		return nil, &FetchError{Code: CodeSourceInvalid, Err: fmt.Errorf("the 1Password item holds more than %d bytes", secretimport.MaxOutputBytes)}
	}
	pairs, err := secretimport.Parse(secretimport.OnePass, body, "")
	if err != nil {
		return nil, &FetchError{Code: CodeSourceInvalid, Err: fmt.Errorf("could not read the 1Password item: %w", err)}
	}
	// As with Doppler, an empty item fails the run and never empties the
	// target (ADR-20261218082208 §3).
	if len(pairs) == 0 {
		return nil, &FetchError{Code: CodeSourceInvalid, Err: errors.New("the 1Password item has no fields with a label and a value")}
	}
	return pairs, nil
}

// asFetchError keeps a FetchError's code and gives any other error the
// fallback code.
func asFetchError(err error, code, op string) error {
	var fe *FetchError
	if errors.As(err, &fe) {
		return fe
	}
	return &FetchError{Code: code, Err: fmt.Errorf("%s: %w", op, err)}
}
