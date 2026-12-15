package oci

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// TagDigestResolver answers which manifest a tag points at with one HEAD
// request. Docker Hub does not count a manifest HEAD against its anonymous
// pull limit, so a poller can skip the GETs while a tag has not moved
// (ADR-20261205152258 amendment 1).
type TagDigestResolver interface {
	ResolveTagDigest(ctx context.Context, ref string) (string, error)
}

// ResolveTagDigest returns the digest of the manifest ref's tag points at
// (the image index for a multi-platform tag), the same digest ResolveImage
// reports as SourceDigest. It is anonymous and goes through the Docker Hub
// mirrors like every anonymous pull. A digest reference returns its digest.
func (c *RegistryClient) ResolveTagDigest(ctx context.Context, ref string) (string, error) {
	r, err := ParseReference(ref)
	if err != nil {
		return "", err
	}
	if r.Digest != "" {
		return r.Digest, nil
	}
	return pullFrom(ctx, c, r, nil, func(at Reference, auth *BasicAuth) (string, error) {
		return c.headManifestDigest(ctx, at, auth)
	})
}

func (c *RegistryClient) headManifestDigest(ctx context.Context, r Reference, auth *BasicAuth) (string, error) {
	ctx = withProxy(ctx, auth)
	url := c.baseURL(r) + "/v2/" + r.Repository + "/manifests/" + r.ManifestRef()
	head := func(authz string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
		if err != nil {
			return nil, fmt.Errorf("oci: build manifest head: %w", err)
		}
		req.Header.Set("Accept", manifestAccept)
		req.Header.Set("User-Agent", c.ua)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		resp, err := c.doPullRequest(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("oci: head manifest: %w", err)
		}
		return resp, nil
	}
	resp, err := head("")
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenges := resp.Header.Values("Www-Authenticate")
		_ = resp.Body.Close()
		authz, err := c.authorization(ctx, challenges, auth)
		if err != nil {
			return "", err
		}
		if resp, err = head(authz); err != nil {
			return "", err
		}
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return "", fmt.Errorf("%w: manifest %s: registry returned 404", ErrImageNotFound, r.String())
	case resp.StatusCode != http.StatusOK:
		return "", fmt.Errorf("oci: head manifest %s returned %d", r.String(), resp.StatusCode)
	}
	dg := strings.TrimSpace(resp.Header.Get("Docker-Content-Digest"))
	if dg == "" {
		return "", fmt.Errorf("oci: head manifest %s: no Docker-Content-Digest", r.String())
	}
	if err := validateDigest(dg); err != nil {
		return "", fmt.Errorf("oci: %s returned malformed Docker-Content-Digest: %w", r.String(), err)
	}
	return dg, nil
}
