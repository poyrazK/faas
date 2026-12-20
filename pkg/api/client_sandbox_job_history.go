package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	SandboxJobPublicationSave      = "save"
	SandboxJobPublicationPromotion = "promotion"
	SandboxJobPublicationRollback  = "rollback"
	SandboxJobPublicationLegacy    = "legacy"
	SandboxJobPublicationPageSize  = 20
	SandboxJobPublicationPageMax   = 50
)

// SandboxJobDefinitionPublication describes one change to the active plan.
// Legacy revisions have no publication snapshot. PublishedAt is distinct
// from the time a draft was first staged.
type SandboxJobDefinitionPublication struct {
	Revision               int                             `json:"revision"`
	PreviousActiveRevision int                             `json:"previous_active_revision,omitempty"`
	Method                 string                          `json:"method"`
	PublishedAt            *time.Time                      `json:"published_at,omitempty"`
	PublishedBy            string                          `json:"published_by,omitempty"`
	RestoredFromRevision   int                             `json:"restored_from_revision,omitempty"`
	Protection             *SandboxJobDefinitionProtection `json:"protection,omitempty"`
	Gate                   *SandboxJobDefinitionGateResult `json:"gate,omitempty"`
}

type SandboxJobDefinitionHistory struct {
	Name               string                            `json:"name"`
	Items              []SandboxJobDefinitionPublication `json:"items"`
	NextBeforeRevision int                               `json:"next_before_revision,omitempty"`
}

type SandboxJobDefinitionHistoryOptions struct {
	BeforeRevision int `json:"before_revision,omitempty" jsonschema:"Only include published revisions below this number. Use next_before_revision from the last page."`
	Limit          int `json:"limit,omitempty" jsonschema:"Number of publications to return, from 1 to 50. Defaults to 20."`
}

func (o SandboxJobDefinitionHistoryOptions) Validate(name string) *Problem {
	if prob := ValidateSandboxJobDefinitionRef(name, o.BeforeRevision); prob != nil {
		return prob
	}
	if o.Limit < 0 || o.Limit > SandboxJobPublicationPageMax {
		return ErrValidation("limit must be between 1 and 50")
	}
	return nil
}

// GetSandboxJobDefinitionHistory returns the newest publications first.
func (c *Client) GetSandboxJobDefinitionHistory(ctx context.Context, name string) (SandboxJobDefinitionHistory, error) {
	return c.GetSandboxJobDefinitionHistoryWithOptions(ctx, name, SandboxJobDefinitionHistoryOptions{})
}

func (c *Client) GetSandboxJobDefinitionHistoryWithOptions(ctx context.Context, name string, opts SandboxJobDefinitionHistoryOptions) (SandboxJobDefinitionHistory, error) {
	var out SandboxJobDefinitionHistory
	if prob := opts.Validate(name); prob != nil {
		return out, prob
	}
	query := url.Values{}
	if opts.BeforeRevision > 0 {
		query.Set("before_revision", strconv.Itoa(opts.BeforeRevision))
	}
	if opts.Limit > 0 {
		query.Set("limit", strconv.Itoa(opts.Limit))
	}
	path := jobDefinitionPath(name) + "/history"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}
