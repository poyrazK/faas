// Package httpkit is the request/response kit shared by cmd/apid and the
// pkg/apid/<domain> packages that are being lifted out of it (ADR-982).
//
// Everything here is stateless: no *server, no store, no globals. A domain
// package that needs the authenticated app takes an AppLoader; one that needs
// a logger takes a *slog.Logger. cmd/apid keeps thin facades (writeJSON,
// decodeJSON, s.notFound, …) that delegate here, so the ~2,000 existing call
// sites are untouched while new and moved code imports this package directly.
package httpkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
)

// DefaultJSONBodyMaxBytes caps control-plane JSON request bodies when the
// caller does not pass a route-specific limit.
const DefaultJSONBodyMaxBytes int64 = 1 << 20

// WriteJSON writes v as a JSON response with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// DecodeJSON decodes a request body capped at DefaultJSONBodyMaxBytes.
func DecodeJSON(r *http.Request, v any) error {
	return DecodeJSONSized(r, v, DefaultJSONBodyMaxBytes)
}

// DecodeJSONSized is the single bounded JSON decoder for apid control-plane
// requests. It rejects unknown fields and consumes the remainder so both
// Content-Length and chunked requests are held to the same byte cap.
func DecodeJSONSized(r *http.Request, v any, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = DefaultJSONBodyMaxBytes
	}
	if r.Body == nil {
		return io.EOF
	}
	if r.ContentLength > maxBytes {
		return &http.MaxBytesError{Limit: maxBytes}
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	// Consume the remainder so chunked requests with a valid JSON prefix
	// and an oversized/trailing payload cannot evade the reader cap.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("request body must contain a single JSON value")
		}
		return err
	}
	return nil
}

// DecodeJSONLimit is a MaxBytesReader-wrapped variant of DecodeJSON.
// The plan's MaxSourceBytesPerInvocation caps each event-driven payload
// (Hobby 64 KB, Pro 256 KB, Scale 1 MB); anything larger is a 413, not
// a 422 — the size limit is a plan cap, not a malformed-body problem.
//
// Returns false if the read or decode fails; the helper writes the
// appropriate Problem response in that case so the caller can simply
// `return`.
func DecodeJSONLimit(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) bool {
	if maxBytes <= 0 {
		maxBytes = 1 << 20 // 1 MB hard fallback — defensive only
	}
	if r.ContentLength > maxBytes {
		api.WriteProblem(w, api.ErrPlanSourceBytes(int(maxBytes), r.ContentLength))
		return false
	}
	if r.Body == nil {
		api.WriteProblem(w, api.ErrValidation("empty request body"))
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			api.WriteProblem(w, api.ErrValidation("empty request body"))
			return false
		}
		// MaxBytesReader returns a *http.MaxBytesError on overflow;
		// surface as a 413 with the source-bytes cap code.
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			api.WriteProblem(w, api.ErrPlanSourceBytes(int(maxBytes), int64(mbe.Limit)))
			return false
		}
		api.WriteProblem(w, api.ErrValidation("malformed JSON: "+decodeErrorText(err)))
		return false
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			api.WriteProblem(w, api.ErrPlanSourceBytes(int(maxBytes), int64(maxBytes)))
			return false
		}
		if err == nil {
			err = errors.New("request body must contain a single JSON value")
		}
		api.WriteProblem(w, api.ErrValidation("malformed JSON: "+err.Error()))
		return false
	}
	return true
}

// decodeErrorText says a decode error in the request's own terms. A value
// of the wrong type is named by its JSON field and the JSON type it needs:
// encoding/json's own text names the handler's Go types ("Go struct field
// createBody.CreateSandboxRequest.browser of type bool"), which tells a
// caller nothing and leaks internals.
func decodeErrorText(err error) string {
	var te *json.UnmarshalTypeError
	if !errors.As(err, &te) || te.Type == nil {
		return err.Error()
	}
	field := jsonFieldPath(te.Field)
	if field == "" {
		return fmt.Sprintf("the request body must be %s, not %s", jsonTypeName(te.Type), te.Value)
	}
	return fmt.Sprintf("%s must be %s, not %s", field, jsonTypeName(te.Type), te.Value)
}

// jsonFieldPath drops the embedded Go struct names encoding/json puts in a
// field path: the request's keys are lower case, a Go type's name is not.
func jsonFieldPath(path string) string {
	parts := strings.Split(path, ".")
	kept := parts[:0]
	for _, p := range parts {
		if p == "" || unicode.IsUpper([]rune(p)[0]) {
			continue
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, ".")
}

func jsonTypeName(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Bool:
		return "a boolean"
	case reflect.String:
		return "a string"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Slice, reflect.Array:
		return "an array"
	case reflect.Map, reflect.Struct:
		return "an object"
	}
	return "a different type"
}
