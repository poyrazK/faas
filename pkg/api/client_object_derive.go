package api

import (
	"context"
	"net/http"
	"net/url"
)

func objectDeriveRulesPath(slug, bucket string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/derive-rules"
}

// ListObjectDeriveRules returns a public bucket's derive rules
// (ADR-20261207225454).
func (c *Client) ListObjectDeriveRules(ctx context.Context, slug, bucket string) (ObjectDeriveRules, error) {
	var out ObjectDeriveRules
	err := c.do(ctx, http.MethodGet, objectDeriveRulesPath(slug, bucket), nil, &out)
	return out, err
}

// PutObjectDeriveRules replaces the rules one owner (api or manifest) set on
// a bucket and returns the bucket's whole set.
func (c *Client) PutObjectDeriveRules(ctx context.Context, slug, bucket string, req ObjectDeriveRulesRequest) (ObjectDeriveRules, error) {
	var out ObjectDeriveRules
	err := c.do(ctx, http.MethodPut, objectDeriveRulesPath(slug, bucket), req, &out)
	return out, err
}

// DeleteObjectDeriveRule deletes one rule; the objects it rendered stay.
func (c *Client) DeleteObjectDeriveRule(ctx context.Context, slug, bucket, rule string) error {
	return c.do(ctx, http.MethodDelete, objectDeriveRulesPath(slug, bucket)+"/"+url.PathEscape(rule), nil, nil)
}

// PurgeObjectDeriveRule deletes the objects a rule rendered.
func (c *Client) PurgeObjectDeriveRule(ctx context.Context, slug, bucket, rule string, req ObjectDerivePurgeRequest) (ObjectDerivePurgeResult, error) {
	var out ObjectDerivePurgeResult
	err := c.do(ctx, http.MethodPost, objectDeriveRulesPath(slug, bucket)+"/"+url.PathEscape(rule)+"/purge", req, &out)
	return out, err
}
