// adr: 20261217094200
package object

import (
	"context"
	"io"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

// ReadAgentObject reads an internal signed request and matches the observed
// object before returning bytes to the staging store.
func (s *Service) ReadAgentObject(ctx context.Context, signed api.ObjectSignedRequest, etag string, size int64) ([]byte, error) {
	u, err := url.Parse(signed.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		signed.Method != http.MethodGet || signed.UploadID != "" || len(signed.Headers) != 0 ||
		!objectstorage.ValidExactETag(etag) || size < 0 || size > api.AgentArtifactMaxBytes {
		return nil, objectstorage.ErrInvalid
	}
	resp, err := s.sendSignedObjectRequest(ctx, signed, nil, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	tags := resp.Header.Values("ETag")
	if resp.StatusCode != http.StatusOK || len(tags) != 1 || tags[0] != etag || (resp.ContentLength >= 0 && resp.ContentLength != size) {
		return nil, objectstorage.ErrUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, size+1))
	if err != nil || int64(len(data)) != size {
		return nil, objectstorage.ErrUnavailable
	}
	return data, nil
}
