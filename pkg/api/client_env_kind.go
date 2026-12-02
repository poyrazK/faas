package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// KindChangeNotice is told when a write replaced a key that existed as the
// other kind; nowPlain reports the kind the key has now.
type KindChangeNotice func(key string, nowPlain bool)

// WithKindChangeNotice returns a client whose env and secret writes, on 409
// env_key_kind_conflict, retry once with replace_kind=true and then call fn,
// so the caller can say `LOG_LEVEL was sealed; it is now plain`
// (ADR-20261128195037 §1.3). Without it a conflict is returned as an error.
func (c *Client) WithKindChangeNotice(fn KindChangeNotice) *Client {
	cp := *c
	cp.kindChangeNotice = fn
	return &cp
}

// IsEnvKeyKindConflict reports whether err is the 409 refusing a write of a
// key that exists as the other kind.
func IsEnvKeyKindConflict(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Problem.Code == CodeEnvKeyKindConflict
}

// putVariable writes one key with the kind-change retry described above.
func (c *Client) putVariable(ctx context.Context, base, scope, key string, plain bool, body any) error {
	err := c.do(ctx, http.MethodPut, c.configWriteQuery(base, scope), body, nil)
	if c.kindChangeNotice == nil || c.replaceKind || !IsEnvKeyKindConflict(err) {
		return err
	}
	replacing := c.WithReplaceKind()
	if err := replacing.do(ctx, http.MethodPut, replacing.configWriteQuery(base, scope), body, nil); err != nil {
		return err
	}
	c.kindChangeNotice(key, plain)
	return nil
}

// DeleteAppEnvInScope removes a plain runtime variable from one scope.
func (c *Client) DeleteAppEnvInScope(ctx context.Context, app, scope, key string) error {
	return c.do(ctx, http.MethodDelete, c.configWriteQuery("/v1/apps/"+url.PathEscape(app)+"/env/"+url.PathEscape(key), scope), nil, nil)
}
