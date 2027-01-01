package middleware

import (
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// RefuseNULInURL answers 400 to a path or query with a NUL byte. No API value
// may hold one, and PostgreSQL refuses it in text, which the caller saw as a
// 500 or 503 (prod hunt r202).
func RefuseNULInURL(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.IndexByte(r.URL.Path, 0) >= 0 || strings.Contains(r.URL.RawQuery, "%00") || strings.IndexByte(r.URL.RawQuery, 0) >= 0 {
			api.WriteProblem(w, api.ErrNULValue("the URL"))
			return
		}
		next.ServeHTTP(w, r)
	})
}
