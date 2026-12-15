package s3gateway

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestDiskObjectPartReadSparseAndLegacyLayouts(t *testing.T) {
	_, handler := diskFixture(t)
	data := append(bytes.Repeat([]byte("a"), int(api.MinMultipartPartBytes)), bytes.Repeat([]byte("b"), int(api.MinMultipartPartBytes))...)
	o := objectnode.Object{
		Key: "object", ETag: `"multi-3"`, Size: int64(len(data)), MultipartParts: 3,
		CompletedParts: []objectchecksum.Part{
			{Number: 2, Size: api.MinMultipartPartBytes},
			{Number: 7, Size: api.MinMultipartPartBytes},
			{Number: 9, Size: 0},
		},
	}
	read := func(object objectnode.Object, number int32) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/bucket/object", nil)
		w := httptest.NewRecorder()
		w.Header().Set("ETag", object.ETag)
		serveDiskObjectPart(&replicaResponse{ResponseWriter: w, handler: handler, request: request}, request, object, bytes.NewReader(data), number)
		return w
	}
	sparse := read(o, 7)
	if sparse.Code != http.StatusPartialContent || sparse.Header().Get(multipartPartsCountHeader) != "3" ||
		!bytes.Equal(sparse.Body.Bytes(), data[api.MinMultipartPartBytes:]) {
		t.Fatal("sparse part did not select its actual bytes", sparse.Code, sparse.Header(), sparse.Body.Len())
	}
	if missing := read(o, 1); missing.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatal("nonexistent part number was accepted", missing.Code)
	}
	if empty := read(o, 9); empty.Code != http.StatusOK || empty.Header().Get("Content-Length") != "0" ||
		empty.Header().Get("Content-Range") != "" || empty.Header().Get(multipartPartsCountHeader) != "3" || empty.Body.Len() != 0 {
		t.Fatal("wrong response for empty final part", empty.Code, empty.Header(), empty.Body.Len())
	}
	o.CompletedParts = nil
	if legacy := read(o, 1); legacy.Code != http.StatusNotImplemented {
		t.Fatal("legacy multipart object did not require a stored layout", legacy.Code)
	}
}
