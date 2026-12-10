package s3gateway

import (
	"mime"
	"net/http"
	"net/url"
)

// responseDispositionQuery is the one S3 response-header override the gateway
// honours on a GET or HEAD of an object. Data API signed file links ask for a
// download name with it (ADR-20261021101510 amendment 4); before it was
// accepted every such link answered 501 NotImplemented on prod (journey run
// on rc.398, 2026-12-06). A presigned request signs every query key, so the
// override is the signer's, never a later addition. The other response-*
// overrides stay refused: a response-content-type could turn an inert object
// into a page on the shared gateway host (object storage audit OS-9).
const responseDispositionQuery = "response-content-disposition"

// dispositionOverrideQuery reports whether query, a GET or HEAD's operation
// query, holds only one response-content-disposition.
func dispositionOverrideQuery(r *http.Request, query url.Values) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && queryKeysOnly(query, responseDispositionQuery) && len(query[responseDispositionQuery]) == 1
}

// validResponseDisposition accepts attachment or inline with parameters
// that parse, such as filename.
func validResponseDisposition(value string) bool {
	kind, _, err := mime.ParseMediaType(value)
	return err == nil && (kind == "attachment" || kind == "inline")
}

// admitResponseDisposition answers 400 for a disposition override that does
// not parse. Callers run it after the read permission check, so a
// credential without read access still gets AccessDenied first.
func admitResponseDisposition(w http.ResponseWriter, r *http.Request, req requestContext, query url.Values) bool {
	if !query.Has(responseDispositionQuery) || validResponseDisposition(query.Get(responseDispositionQuery)) {
		return true
	}
	writeS3Error(w, http.StatusBadRequest, "InvalidArgument", "response-content-disposition must be attachment or inline with valid parameters.", r.URL.Path, req.requestID)
	return false
}

// applyResponseDisposition sets the requested Content-Disposition on links
// signed with a customer key. Gregale-issued URL capabilities never reach
// it with an override: they refuse any extra query (boundURLQuery). It runs
// before sandboxObjectResponse, so an active type still becomes an
// attachment, keeping the requested filename.
func applyResponseDisposition(headers http.Header, r *http.Request) {
	value := operationQuery(r.URL.Query()).Get(responseDispositionQuery)
	if value == "" || !validResponseDisposition(value) {
		return
	}
	kind, params, _ := mime.ParseMediaType(value)
	if formatted := mime.FormatMediaType(kind, params); formatted != "" {
		headers.Set("Content-Disposition", formatted)
	}
}
