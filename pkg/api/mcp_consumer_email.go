package api

import (
	"context"
	"net/url"
)

// MCPConsumerEmailResponse is GET and PUT /v1/apps/{slug}/consumer-email
// (ADR-20261209184217 §5): whether Gregale emails the server's consumers
// about breaking tool changes. Only addresses the consumer's OAuth issuer
// verified are mailed, and every email carries an unsubscribe link.
type MCPConsumerEmailResponse struct {
	App     string `json:"app"`
	Enabled bool   `json:"enabled"`
}

// PutMCPConsumerEmailRequest turns consumer email on or off.
type PutMCPConsumerEmailRequest struct {
	Enabled *bool `json:"enabled"`
}

// GetMCPConsumerEmail reads an app's consumer email setting.
func (c *Client) GetMCPConsumerEmail(ctx context.Context, slug string) (MCPConsumerEmailResponse, error) {
	var out MCPConsumerEmailResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/consumer-email", nil, &out)
}

// PutMCPConsumerEmail turns an app's consumer email on or off.
func (c *Client) PutMCPConsumerEmail(ctx context.Context, slug string, enabled bool) (MCPConsumerEmailResponse, error) {
	var out MCPConsumerEmailResponse
	return out, c.do(ctx, "PUT", "/v1/apps/"+url.PathEscape(slug)+"/consumer-email", PutMCPConsumerEmailRequest{Enabled: &enabled}, &out)
}
