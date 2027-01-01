package buildcache

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/buildcache"
)

// tools are the build tools whose protocol is a GET and a PUT of one file per
// path, by their name in the path. Turborepo has routes of its own.
var tools = map[string]string{
	"sccache": store.ToolSccache,
	"go":      store.ToolGo,
	"gradle":  store.ToolGradle,
	"bazel":   store.ToolBazel,
	"nx":      store.ToolNx,
	"ccache":  store.ToolCcache,
}

// keyShape allows the slashes of sccache's folders and Bazel's ac/ and cas/.
var keyShape = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)

// keyMaxBytes is the longest key the index takes.
const keyMaxBytes = 128

// sccacheCheck is the file sccache reads and writes at every start to learn
// whether it may write. It is not a result, so it is neither stored nor
// counted.
const sccacheCheck = ".sccache_check"

// file returns the tool and key a request names. If there is none, it has
// answered.
func file(w http.ResponseWriter, r *http.Request) (tool, key string, ok bool) {
	tool, ok = tools[r.PathValue("tool")]
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "the build cache does not serve this build tool"))
		return "", "", false
	}
	key = r.PathValue("path")
	if tool == store.ToolNx {
		key = strings.TrimPrefix(key, "v1/cache/")
	}
	if len(key) > keyMaxBytes || !keyShape.MatchString(key) {
		badRequest(w, fmt.Sprintf("the key must be at most %d letters, digits, dots, dashes, underscores and slashes", keyMaxBytes))
		return "", "", false
	}
	return tool, key, true
}

// GetFile answers GET and HEAD for one entry of any tool but Turborepo.
func (h *Handler) GetFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tool, key, ok := file(w, r)
	if !ok {
		return
	}
	if key == sccacheCheck {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	h.get(w, r, acct, tool, key)
}

// PutFile stores one entry of any tool but Turborepo.
func (h *Handler) PutFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tool, key, ok := file(w, r)
	if !ok {
		return
	}
	if key == sccacheCheck || h.put(w, r, acct, tool, key) {
		w.WriteHeader(http.StatusOK)
	}
}

// Stat answers sccache's WebDAV PROPFIND. The cache has no folders, so every
// folder exists.
func (h *Handler) Stat(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !webDAV(w, r) {
		return
	}
	if path := r.PathValue("path"); path == "" || strings.HasSuffix(path, "/") {
		writeStat(w, r, "<D:collection/>", 0, time.Now())
		return
	}
	tool, key, ok := file(w, r)
	if !ok {
		return
	}
	entry, err := h.index.Find(r.Context(), acct.ID, tool, key)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	writeStat(w, r, "", entry.SizeBytes, entry.LastUsedAt)
}

// MakeCollection answers sccache's WebDAV MKCOL, which has nothing to do.
func (h *Handler) MakeCollection(w http.ResponseWriter, r *http.Request, _ state.Account) {
	if webDAV(w, r) {
		w.WriteHeader(http.StatusCreated)
	}
}

// webDAV refuses WebDAV methods for the tools that do not use them.
func webDAV(w http.ResponseWriter, r *http.Request) bool {
	if tools[r.PathValue("tool")] == store.ToolSccache {
		return true
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
	return false
}

// writeStat writes one WebDAV property list. The path is already escaped and
// the rest is ours, so nothing needs XML escaping but the ampersand.
func writeStat(w http.ResponseWriter, r *http.Request, kind string, size int64, modified time.Time) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?><D:multistatus xmlns:D="DAV:"><D:response><D:href>%s</D:href><D:propstat><D:prop><D:getlastmodified>%s</D:getlastmodified><D:getcontentlength>%d</D:getcontentlength><D:resourcetype>%s</D:resourcetype></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`,
		strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(r.URL.EscapedPath()), modified.UTC().Format(http.TimeFormat), size, kind)
}
