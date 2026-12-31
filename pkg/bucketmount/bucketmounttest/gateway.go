// Package bucketmounttest is a gateway in memory for tests of
// pkg/bucketmount.
package bucketmounttest

import (
	"bytes"
	"crypto/md5" //nolint:gosec // an S3 ETag is an MD5
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/bucketmount"
)

// Gateway answers the mount's requests from Objects, with every key under
// Prefix, which the caller of the mount does not see.
type Gateway struct {
	Prefix string

	mu       sync.Mutex
	objects  map[string]object
	requests []string
	// Before, when set, may answer a request itself.
	Before func(w http.ResponseWriter, r *http.Request) bool
}

type object struct {
	body     []byte
	etag     string
	modified time.Time
}

// Put stores an object.
func (g *Gateway) Put(key string, body []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.objects == nil {
		g.objects = map[string]object{}
	}
	g.objects[key] = object{body: body, etag: etag(body), modified: time.Unix(1_700_000_000, 0).UTC()}
}

// Delete removes an object.
func (g *Gateway) Delete(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.objects, key)
}

// Requests returns the requests since the last call, as "list <prefix>" and
// "object <key> <range>".
func (g *Gateway) Requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.requests
	g.requests = nil
	return out
}

func etag(body []byte) string {
	sum := md5.Sum(body) //nolint:gosec // an S3 ETag is an MD5
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	_, route, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	g.mu.Lock()
	if route == bucketmount.ListRoute {
		g.requests = append(g.requests, "list "+q.Get("prefix"))
	} else {
		g.requests = append(g.requests, "object "+q.Get("key")+" "+r.Header.Get("Range"))
	}
	before := g.Before
	g.mu.Unlock()
	if before != nil && before(w, r) {
		return
	}
	switch route {
	case bucketmount.ListRoute:
		g.list(w, q)
	case bucketmount.ObjectRoute:
		g.mu.Lock()
		o, ok := g.objects[q.Get("key")]
		g.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("ETag", o.etag)
		http.ServeContent(w, r, "", o.modified, bytes.NewReader(o.body))
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

type listed struct {
	Key, LastModified, ETag string
	Size                    int
}

type common struct{ Prefix string }

func (g *Gateway) list(w http.ResponseWriter, q url.Values) {
	limit, _ := strconv.Atoi(q.Get("max"))
	prefix, cursor := q.Get("prefix"), q.Get("cursor")
	encode := func(s string) string { return strings.ReplaceAll(url.QueryEscape(g.Prefix+s), "+", "%20") }
	res := struct {
		XMLName               xml.Name `xml:"ListBucketResult"`
		Prefix                string
		IsTruncated           bool
		NextContinuationToken string `xml:",omitempty"`
		Contents              []listed
		CommonPrefixes        []common
	}{Prefix: encode(prefix)}
	g.mu.Lock()
	defer g.mu.Unlock()
	keys := make([]string, 0, len(g.objects))
	for k := range g.objects {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	last, n := "", 0
	for _, k := range keys {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		name, dir := k, false
		if q.Get("dir") != "" {
			if i := strings.Index(k[len(prefix):], "/"); i >= 0 {
				name, dir = k[:len(prefix)+i+1], true
			}
		}
		if name <= cursor && cursor != "" || name == last {
			continue
		}
		if n == limit {
			res.IsTruncated, res.NextContinuationToken = true, last
			break
		}
		last = name
		n++
		if dir {
			res.CommonPrefixes = append(res.CommonPrefixes, common{encode(name)})
		} else {
			o := g.objects[k]
			res.Contents = append(res.Contents, listed{encode(k), o.modified.Format(time.RFC3339), o.etag, len(o.body)})
		}
	}
	body, err := xml.Marshal(res)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = fmt.Fprintf(w, "%s%s", xml.Header, body)
}
