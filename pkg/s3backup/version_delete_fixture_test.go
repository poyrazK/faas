package s3backup

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const (
	probeFixtureOlder  = "older+/=="
	probeFixtureNewer  = "newer+/=="
	probeFixtureMarker = "marker+/=="
)

func TestBackupVersionDeleteQualification(t *testing.T) {
	for _, mode := range []string{"acknowledged", "lost response", "ignored deletion", "wrong version", "suspended versioning", "lost first put", "lost second put", "lost marker", "lost cleanup data delete", "lost cleanup marker delete"} {
		t.Run(mode, func(t *testing.T) {
			fixture := &backupVersionFixture{
				t: t, mode: mode, deletes: make(map[string]int),
			}
			server := httptest.NewTLSServer(fixture)
			t.Cleanup(server.Close)
			target, err := NewTarget(server.URL, "test", "backups", "test-key", "test-secret", "")
			if err != nil {
				t.Fatal(err)
			}
			options := target.client.Options()
			options.HTTPClient = server.Client()
			target.client = s3.New(options)
			t.Cleanup(func() {
				fixture.mu.Lock()
				defer fixture.mu.Unlock()
				if len(fixture.versions) != 0 {
					t.Errorf("probe left fixture versions behind: %+v", fixture.versions)
				}
				if (mode == "acknowledged" || mode == "lost response") && fixture.deletes[probeFixtureOlder] != 1 {
					t.Errorf("deleted the older fixture version %d times, want once", fixture.deletes[probeFixtureOlder])
				}
				if mode == "suspended versioning" && fixture.writes != 0 {
					t.Errorf("probe wrote %d objects before checking versioning", fixture.writes)
				}
			})
			probe := newBackupVersionProbe(t, target)
			fixture.mu.Lock()
			fixture.key = probe.key
			fixture.mu.Unlock()

			ctx := t.Context()
			err = probe.seed(ctx)
			if mode == "suspended versioning" {
				if err == nil || !strings.Contains(err.Error(), "must have bucket versioning enabled") {
					t.Fatalf("probe did not reject suspended bucket versioning: %v", err)
				}
				return
			}
			switch mode {
			case "lost first put", "lost second put", "lost marker":
				want := map[string]string{
					"lost first put": "write first probe version", "lost second put": "write identical second probe version",
					"lost marker": "create probe delete marker",
				}[mode]
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("seed should report %q after the committed write: %v", want, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("seed probe fixture: %v", err)
			}
			err = probe.deleteVersion(ctx, probe.older)
			switch mode {
			case "lost response":
				if err == nil {
					t.Fatal("probe received an acknowledgement for the interrupted request")
				}
			case "wrong version":
				if !errors.Is(err, ErrVersionDeleteRejected) {
					t.Fatalf("probe accepted an acknowledgement for the wrong version: %v", err)
				}
			default:
				if err != nil {
					t.Fatalf("delete probe version: %v", err)
				}
			}
			err = probe.verifyDeletion(ctx)
			if mode == "ignored deletion" || mode == "wrong version" {
				if err == nil || !strings.Contains(err.Error(), "probe version inventory") {
					t.Fatalf("probe accepted a successful response with an incorrect resulting inventory: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("could not prove that only the requested version was deleted: %v", err)
			}
			if mode == "lost response" {
				// Reconciliation can be repeated without sending another DELETE.
				if err := probe.verifyDeletion(ctx); err != nil {
					t.Fatalf("could not repeat exact-version reconciliation: %v", err)
				}
			}
		})
	}
}

type backupVersionFixture struct {
	t    *testing.T
	mode string

	mu       sync.Mutex
	key      string
	versions []backupVersionFixtureObject
	writes   int
	deletes  map[string]int
}

type backupVersionFixtureObject struct {
	Key    string `xml:"Key"`
	ID     string `xml:"VersionId"`
	Latest bool   `xml:"IsLatest"`
	Size   int    `xml:"Size"`
	body   []byte
	marker bool
}

func (f *backupVersionFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	query := r.URL.Query()
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
		f.t.Error("probe sent an unsigned S3 request")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if strings.TrimSuffix(r.URL.Path, "/") == "/backups" && r.Method == http.MethodGet {
		switch {
		case query.Has("versioning"):
			status := "Enabled"
			if f.mode == "suspended versioning" {
				status = "Suspended"
			}
			_, _ = fmt.Fprintf(w, "<VersioningConfiguration><Status>%s</Status></VersioningConfiguration>", status)
			return
		case query.Has("versions"):
			f.listVersions(w, r)
			return
		}
	}
	if r.URL.Path != "/backups/"+f.key || !strings.HasPrefix(f.key, backupVersionProbePrefix) {
		f.t.Errorf("probe requested an unexpected key: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	version := query.Get("versionId")
	switch r.Method {
	case http.MethodPut:
		f.put(w, r)
	case http.MethodGet:
		f.get(w, version)
	case http.MethodDelete:
		if !query.Has("versionId") {
			f.markDeleted(w)
		} else {
			f.deleteVersion(w, version)
		}
	default:
		f.t.Errorf("unexpected method %s", r.Method)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *backupVersionFixture) put(w http.ResponseWriter, r *http.Request) {
	if f.writes != 0 && (r.Header.Get("If-None-Match") == "*" || r.Header.Get("If-Match") != "") {
		w.WriteHeader(http.StatusPreconditionFailed)
		_, _ = io.WriteString(w, "<Error><Code>PreconditionFailed</Code></Error>")
		return
	}
	if f.writes > 1 || f.writes == 0 && r.Header.Get("If-None-Match") != "*" {
		f.t.Error("probe attempted an unexpected or unguarded write")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	id := probeFixtureOlder
	if f.writes == 1 {
		id = probeFixtureNewer
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 1024))
	if err != nil {
		f.t.Error(err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.writes == 1 && string(data) != string(f.versions[0].body) {
		f.t.Error("probe versions did not have identical bytes")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.writes++
	f.versions = append([]backupVersionFixtureObject{{Key: f.key, ID: id, Size: len(data), body: data}}, f.versions...)
	if f.mode == "lost first put" && f.writes == 1 || f.mode == "lost second put" && f.writes == 2 {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("X-Amz-Version-Id", id)
	w.Header().Set("ETag", `"identical-etag"`)
}

func (f *backupVersionFixture) markDeleted(w http.ResponseWriter) {
	if len(f.versions) != 2 || f.versions[0].marker {
		f.t.Error("unqualified DELETE outside initial probe setup")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.versions = append([]backupVersionFixtureObject{{Key: f.key, ID: probeFixtureMarker, marker: true}}, f.versions...)
	if f.mode == "lost marker" {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("X-Amz-Delete-Marker", "true")
	w.Header().Set("X-Amz-Version-Id", probeFixtureMarker)
	w.WriteHeader(http.StatusNoContent)
}

func (f *backupVersionFixture) deleteVersion(w http.ResponseWriter, requested string) {
	if !ValidVersionID(requested) {
		f.t.Errorf("probe sent an invalid exact delete version ID %q", requested)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.deletes[requested]++
	actual := requested
	first := requested == probeFixtureOlder && f.deletes[requested] == 1
	if first {
		switch f.mode {
		case "ignored deletion":
			w.WriteHeader(http.StatusNoContent)
			return
		case "wrong version":
			actual = probeFixtureNewer
		}
	}
	f.versions = slices.DeleteFunc(f.versions, func(version backupVersionFixtureObject) bool { return version.ID == actual })
	if first && f.mode == "lost response" ||
		requested == probeFixtureNewer && f.mode == "lost cleanup data delete" ||
		requested == probeFixtureMarker && f.mode == "lost cleanup marker delete" {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			f.t.Error(err)
			return
		}
		_ = conn.Close()
		return
	}
	w.Header().Set("X-Amz-Version-Id", actual)
	w.WriteHeader(http.StatusNoContent)
}

func (f *backupVersionFixture) get(w http.ResponseWriter, id string) {
	if id == "" && len(f.versions) > 0 {
		id = f.versions[0].ID
		if f.versions[0].marker {
			w.Header().Set("X-Amz-Delete-Marker", "true")
			w.Header().Set("X-Amz-Version-Id", id)
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
			return
		}
	}
	for _, version := range f.versions {
		if version.ID == id && !version.marker {
			w.Header().Set("X-Amz-Version-Id", id)
			w.Header().Set("ETag", `"identical-etag"`)
			_, _ = w.Write(version.body)
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(w, "<Error><Code>NoSuchVersion</Code></Error>")
}

func (f *backupVersionFixture) listVersions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("prefix") != f.key || q.Get("delimiter") != "" {
		f.t.Error("probe attempted to list outside its fixture key")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	start := 0
	if q.Has("key-marker") {
		index := slices.IndexFunc(f.versions, func(version backupVersionFixtureObject) bool {
			return version.ID == q.Get("version-id-marker")
		})
		if q.Get("key-marker") != f.key || index < 0 {
			f.t.Error("probe did not resume the version listing with both markers")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		start = index + 1
	}
	var output struct {
		XMLName     xml.Name                     `xml:"ListVersionsResult"`
		Truncated   bool                         `xml:"IsTruncated"`
		NextKey     string                       `xml:"NextKeyMarker,omitempty"`
		NextVersion string                       `xml:"NextVersionIdMarker,omitempty"`
		Versions    []backupVersionFixtureObject `xml:"Version"`
		Markers     []backupVersionFixtureObject `xml:"DeleteMarker"`
	}
	if start < len(f.versions) {
		version := f.versions[start]
		version.Latest = start == 0
		if version.marker {
			output.Markers = []backupVersionFixtureObject{version}
		} else {
			output.Versions = []backupVersionFixtureObject{version}
		}
		// Force continuation within the same key to exercise both cursors.
		if output.Truncated = start+1 < len(f.versions); output.Truncated {
			output.NextKey, output.NextVersion = f.key, version.ID
		}
	}
	_ = xml.NewEncoder(w).Encode(output)
}
