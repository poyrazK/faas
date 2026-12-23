package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// SandboxSDK lists the sandbox SDK package files the control plane serves
// to beta accounts (ADR-20261027090013 §12, amendment 2026-12-17).
func (c *Client) SandboxSDK(ctx context.Context) (SandboxSDK, error) {
	var out SandboxSDK
	return out, c.do(ctx, "GET", "/v1/sandbox-sdk", nil, &out)
}

// DownloadSandboxSDKFile writes one package file to dst.
func (c *Client) DownloadSandboxSDKFile(ctx context.Context, name string, dst io.Writer) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/sandbox-sdk/"+url.PathEscape(name), nil)
	if err != nil {
		return 0, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	cli := *c.http
	cli.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cli.Do(req)
	if err != nil {
		return 0, fmt.Errorf("download sandbox SDK file: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		data, err := readBoundedResponse(resp, maxResponseBodyBytes)
		if err != nil {
			return 0, err
		}
		return 0, apiErrorFromResponse(resp, data)
	}
	if resp.ContentLength < 0 {
		return 0, fmt.Errorf("download sandbox SDK file: no content length")
	}
	got, err := io.Copy(dst, io.LimitReader(resp.Body, resp.ContentLength+1))
	if err != nil {
		return got, fmt.Errorf("download sandbox SDK file: %w", err)
	}
	if got != resp.ContentLength {
		return got, &ResponseTruncatedError{Expected: resp.ContentLength, Received: got}
	}
	return got, nil
}
