package s3gateway

import (
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

const multipartPartsCountHeader = "X-Amz-Mp-Parts-Count"

func objectPartReadNumber(w http.ResponseWriter, r *http.Request, id string) (int32, bool) {
	values := r.URL.Query()["partNumber"]
	if len(values) == 1 {
		number, err := strconv.ParseUint(values[0], 10, 32)
		if err == nil && number >= 1 && number <= api.MaxMultipartParts {
			if r.Header.Values("Range") != nil {
				writeS3Error(w, http.StatusBadRequest, "InvalidRequest", "Specify either Range or partNumber.", r.URL.Path, id)
				return 0, false
			}
			return int32(number), true
		}
	}
	writeS3Error(w, http.StatusBadRequest, "InvalidArgument", "partNumber must be a single integer from 1 to 10000.", r.URL.Path, id)
	return 0, false
}

func writeObjectPartReadError(w http.ResponseWriter, r *http.Request, id string, status int) {
	if status == http.StatusNotImplemented {
		writeS3Error(w, status, "NotImplemented", "Part-number reads require a stored part layout for multipart objects.", r.URL.Path, id)
	} else {
		writeS3Error(w, status, "InvalidPartNumber", "The requested part does not exist in this object.", r.URL.Path, id)
	}
}

func validObjectPartReadResponse(response *http.Response, number int32) bool {
	size := response.ContentLength
	if len(response.Header.Values(multipartPartsCountHeader)) == 0 {
		return number == 1 && response.StatusCode == http.StatusOK &&
			size >= 0 && size <= api.MaxObjectSinglePutBytes && len(response.Header.Values("Content-Range")) == 0
	}
	_, ok := objectstorage.ObjectMultipartPartRange(response.Header, response.StatusCode, size)
	return ok
}

type diskPartResponse struct {
	*replicaResponse
	object objectnode.Object
	part   objectchecksum.Part
	offset int64
	status int
}

func serveDiskObjectPart(w *replicaResponse, r *http.Request, o objectnode.Object, file io.ReaderAt, number int32) {
	selected := diskPartResponse{replicaResponse: w, object: o, status: http.StatusRequestedRangeNotSatisfiable}
	switch {
	case o.MultipartParts == 0 && number == 1:
		selected.part.Size, selected.status = o.Size, http.StatusOK
	case o.MultipartParts > 0 && len(o.CompletedParts) == 0:
		selected.status = http.StatusNotImplemented
	default:
		for _, part := range o.CompletedParts {
			if part.Number == number {
				selected.part, selected.status = part, http.StatusOK
				break
			}
			selected.offset += part.Size
		}
	}
	// ServeContent applies the object's conditional headers before the selected
	// range is served or reported missing. The reader cannot escape this part.
	http.ServeContent(&selected, r, o.Key, o.Modified, io.NewSectionReader(file, selected.offset, selected.part.Size))
}

func (w *diskPartResponse) WriteHeader(status int) {
	if status != http.StatusOK {
		w.replicaResponse.WriteHeader(status)
		return
	}
	header := w.Header()
	if w.status != http.StatusOK {
		for _, name := range []string{"Accept-Ranges", "Content-Length", "Content-Encoding", "Content-Disposition", "Content-Language", "Expires"} {
			header.Del(name)
		}
		writeObjectPartReadError(w.replicaResponse, w.request, w.id, w.status)
		return
	}
	header.Set("Content-Length", strconv.FormatInt(w.part.Size, 10))
	if w.object.MultipartParts > 0 {
		header.Set(multipartPartsCountHeader, strconv.Itoa(w.object.MultipartParts))
		if w.part.Size > 0 {
			header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", w.offset, w.offset+w.part.Size-1, w.object.Size))
			status = http.StatusPartialContent
		}
		if w.part.Value != "" && checksumMode(w.request) == "ENABLED" {
			header.Set(checksumHeader(w.object.ChecksumAlgorithm), w.part.Value)
		}
	}
	w.replicaResponse.WriteHeader(status)
}
