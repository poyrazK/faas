package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRequestTimeoutDefaultsAndIsolation(t *testing.T) {
	for _, duration := range []time.Duration{0, -time.Second, 90 * time.Second} {
		client := api.NewClientWithRequestTimeout("https://example.test", "", duration)
		want := duration
		if want <= 0 {
			want = 30 * time.Second
		}
		if got := client.HTTPClient().Timeout; got != want {
			t.Errorf("timeout %s: got %s, want %s", duration, got, want)
		}
	}
	if api.NewClient("https://example.test", "").HTTPClient().Timeout != 30*time.Second {
		t.Fatal("explicit client changed another client's defaults")
	}
}

// A flushed response distinguishes a whole-request deadline from a header wait.
func TestRequestTimeoutIncludesResponseBodyAndCallerDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	for _, upload := range []bool{false, true} {
		for _, callerDeadline := range []bool{false, true} {
			t.Run(strings.Join([]string{boolName(upload), boolName(callerDeadline)}, "/"), func(t *testing.T) {
				budget := 75 * time.Millisecond
				if callerDeadline {
					budget = time.Second
				}
				client := api.NewClientWithRequestTimeout(server.URL, "", budget)
				ctx := t.Context()
				if callerDeadline {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, 75*time.Millisecond)
					defer cancel()
				}
				var err error
				if upload {
					_, err = client.DeployMultipart(ctx, "app", strings.NewReader("source"), "source.tgz", "node22", "index.handler", false, api.DeployAnnotations{})
				} else {
					_, err = client.UsageSummary(ctx, "")
				}
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected response-body deadline, got %v", err)
				}
			})
		}
	}
}

func boolName(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

type timeoutRoundTripFunc func(*http.Request) (*http.Response, error)

func (f timeoutRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Explicit budgets must survive operation-specific clients and transport wrappers.
func TestRequestTimeoutOperationBudgets(t *testing.T) {
	operations := map[string]func(*api.Client) error{
		"rollback": func(c *api.Client) error { _, err := c.Rollback(t.Context(), "app"); return err },
		"hosting finalize": func(c *api.Client) error {
			_, err := c.FinalizeHostingRelease(t.Context(), "site", "release")
			return err
		},
		"invoice history": func(c *api.Client) error { _, err := c.BackfillInvoiceHistory(t.Context(), "", 0); return err },
		"invoice refresh": func(c *api.Client) error { _, err := c.RefreshInvoiceFacts(t.Context(), "invoice"); return err },
		"webhook replay": func(c *api.Client) error {
			_, err := c.ReplayDevBridgeWebhook(t.Context(), "bridge", api.ReplayDevBridgeWebhookRequest{})
			return err
		},
		"upload": func(c *api.Client) error {
			_, err := c.DeployMultipart(t.Context(), "app", strings.NewReader("source"), "source.tgz", "node22", "index.handler", false, api.DeployAnnotations{})
			return err
		},
	}
	for name, operation := range operations {
		for _, explicit := range []bool{false, true} {
			t.Run(name+"/explicit="+boolName(explicit), func(t *testing.T) {
				client := api.NewClient("https://example.test", "private-token")
				if explicit {
					client = api.NewClientWithRequestTimeout("https://example.test", "private-token", time.Second)
				}
				calls := 0
				client.WrapTransport(func(http.RoundTripper) http.RoundTripper {
					return timeoutRoundTripFunc(func(r *http.Request) (*http.Response, error) {
						calls++
						deadline, ok := r.Context().Deadline()
						remaining := time.Until(deadline)
						if !ok || remaining <= 0 || explicit && remaining > time.Second || !explicit && remaining < 20*time.Second {
							t.Errorf("unexpected request budget: deadline=%t remaining=%s", ok, remaining)
						}
						if r.Header.Get("Authorization") != "Bearer private-token" {
							t.Error("authentication lost")
						}
						return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), ContentLength: 2, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
					})
				})
				if err := operation(client); err != nil {
					t.Fatal(err)
				}
				if calls != 1 {
					t.Fatalf("wrapper saw %d requests, want one", calls)
				}
			})
		}
	}
}

func TestSandboxSourceUploadRequestBudget(t *testing.T) {
	const origin = "https://example.test"
	for _, test := range []struct {
		name   string
		client *api.Client
		caller time.Duration
		want   time.Duration
	}{
		{"default", api.NewClient(origin, "test-token"), 0, api.SandboxSourceUploadTimeout},
		{"request override", api.NewClientWithRequestTimeout(origin, "test-token", time.Minute), 0, time.Minute},
		{"upload override", api.NewClientWithDeployTimeout(origin, "test-token", 2*time.Minute), 0, 2 * time.Minute},
		{"caller deadline", api.NewClient(origin, "test-token"), 2 * time.Second, 2 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			if test.caller > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, test.caller)
				defer cancel()
			}
			called := false
			test.client.WrapTransport(func(http.RoundTripper) http.RoundTripper {
				return timeoutRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					called = true
					deadline, ok := r.Context().Deadline()
					if remaining := time.Until(deadline); !ok || remaining > test.want || remaining < test.want-time.Second {
						t.Errorf("source upload budget = %s, want %s", remaining, test.want)
					}
					if r.Header.Get("Authorization") != "Bearer test-token" {
						t.Error("source upload lost authorization")
					}
					return &http.Response{StatusCode: http.StatusCreated, Header: make(http.Header), ContentLength: 2, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				})
			})
			if _, err := test.client.UploadSandboxSource(ctx, strings.NewReader("archive"), 7, strings.Repeat("a", 64)); err != nil || !called {
				t.Fatalf("source upload failed: %v (transport called=%v)", err, called)
			}
		})
	}
}

func TestCacheRefreshRecheckUsesItsOperationBudget(t *testing.T) {
	for _, test := range []struct {
		name     string
		override time.Duration
		direct   *time.Duration
		caller   time.Duration
		want     time.Duration
	}{
		{"default", 0, nil, 0, api.CacheRefreshRecheckTimeout},
		{"explicit", 5 * time.Second, nil, 0, 5 * time.Second},
		{"direct", 0, new(4 * time.Second), 0, 4 * time.Second},
		{"disabled", 0, new(time.Duration), 0, 0},
		{"caller", 0, nil, time.Second, time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := api.NewClientWithRequestTimeout("https://example.test", "", test.override)
			if test.direct != nil {
				client.HTTPClient().Timeout = *test.direct
			}
			client.SetCompletionCache(nil).WrapTransport(func(http.RoundTripper) http.RoundTripper {
				return timeoutRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					deadline, ok := r.Context().Deadline()
					if test.want == 0 {
						if ok {
							t.Error("recheck installed a deadline on a client with its timeout disabled")
						}
					} else if remaining := time.Until(deadline); !ok || remaining > test.want || remaining < test.want-time.Second/2 {
						t.Errorf("request budget = %s, want %s", remaining, test.want)
					}
					if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/recheck-all") || r.Header.Get("Idempotency-Key") != "" {
						t.Errorf("unexpected recheck request: %s %s", r.Method, r.URL.Path)
					}
					return &http.Response{StatusCode: http.StatusOK, ContentLength: 2, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				})
			})
			ctx := t.Context()
			if test.caller > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, test.caller)
				defer cancel()
			}
			if _, err := client.RecheckAllCacheRefreshRoutes(ctx, "shop", "rule", "receipt"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRequestTimeoutStreamHeaderWait(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	client := api.NewClientWithRequestTimeout(server.URL, "", 75*time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	body, err := client.StreamDeploymentLogs(ctx, "deployment", nil, 10, true)
	if body != nil {
		_ = body.Close()
	}
	var timeout interface{ Timeout() bool }
	if !errors.As(err, &timeout) || !timeout.Timeout() || ctx.Err() != nil {
		t.Fatalf("expected response-header timeout, got %v", err)
	}
}

func TestRequestTimeoutStreamBodyRemainsUnbounded(t *testing.T) {
	// An inherited smaller header cap must be replaced, without mutating the
	// process default or applying the total deadline to the stream body.
	original := http.DefaultTransport
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = time.Nanosecond
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original; transport.CloseIdleConnections() })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
		_, _ = io.WriteString(w, "data: still connected\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	client := api.NewClientWithRequestTimeout(server.URL, "", 150*time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	body, err := client.StreamDeploymentLogs(ctx, "deployment", nil, 10, true)
	if err != nil {
		if body != nil {
			_ = body.Close()
		}
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	want := "data: still connected\n\n"
	data := make([]byte, len(want))
	if _, err := io.ReadFull(body, data); err != nil || string(data) != want {
		t.Fatalf("stream body ended at request timeout: %q, %v", data, err)
	}
	cancel()
	if _, err := body.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("caller could not cancel stream: %v", err)
	}
	if transport.ResponseHeaderTimeout != time.Nanosecond {
		t.Fatal("constructor mutated the default transport")
	}
}

func TestSandboxWorkspacePersistUsesArchiveDeadline(t *testing.T) {
	client := api.NewClient("https://example.test", "account-token")
	client.WrapTransport(func(http.RoundTripper) http.RoundTripper {
		return timeoutRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1/sandboxes/session/workspace:persist" ||
				r.Header.Get("Authorization") != "Bearer sandbox-token" {
				t.Errorf("incorrect persistence request: %s %s", r.Method, r.URL.Path)
			}
			deadline, ok := r.Context().Deadline()
			if !ok || time.Until(deadline) < api.SandboxWorkspacePersistTimeout()-time.Minute {
				t.Errorf("archive request budget = %v", time.Until(deadline))
			}
			const body = `{"snapshot_id":"snapshot","bytes":25}`
			return &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)),
			}, nil
		})
	})
	archive, err := client.PersistSandboxWorkspace(t.Context(), "session", "sandbox-token", "report")
	if err != nil || archive.SnapshotID != "snapshot" || archive.Bytes != 25 {
		t.Fatalf("archive = %+v, %v", archive, err)
	}
	if client.HTTPClient().Timeout != api.DefaultClientTimeout {
		t.Fatal("archive call changed the JSON client timeout")
	}
}

func TestSandboxArchiveResumesAfterTruncatedBody(t *testing.T) {
	const path = "/v1/sandbox-snapshots/snapshot/archive"
	const full = "ABCDEFGHIJ"
	client := api.NewClient("https://example.test", "account-token")
	var calls int
	client.WrapTransport(func(http.RoundTripper) http.RoundTripper {
		return timeoutRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Path != path || r.Header.Get("Authorization") != "" {
				t.Errorf("unexpected archive request: %s %s", r.Method, r.URL.Path)
			}
			switch calls {
			case 1:
				if r.Header.Get("Range") != "" {
					t.Errorf("first request unexpectedly has a range")
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Accept-Ranges": {"bytes"}},
					Body: io.NopCloser(strings.NewReader(full[:4])), ContentLength: int64(len(full))}, nil
			case 2:
				if r.Header.Get("Range") != "bytes=4-9" {
					t.Errorf("unexpected first resume: %v", r.Header)
				}
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
			case 3:
				if r.Header.Get("Range") != "bytes=4-9" || r.Header.Get("If-Range") != `"fixture-digest"` {
					t.Errorf("unexpected resume headers: %v", r.Header)
				}
				return &http.Response{StatusCode: http.StatusPartialContent,
					Header: http.Header{"Content-Range": {"bytes 4-9/10"}},
					Body:   io.NopCloser(strings.NewReader(full[4:])), ContentLength: 6}, nil
			default:
				t.Fatalf("unexpected archive request number %d", calls)
				return nil, nil
			}
		})
	})
	link := api.SandboxArchiveLink{SnapshotID: "snapshot", URL: path + "?" + api.SandboxFileLinkTokenParam + "=fixture",
		Bytes: int64(len(full)), SHA256: "fixture-digest"}
	body, err := client.OpenSandboxArchive(t.Context(), link)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil || string(got) != full || calls != 3 {
		t.Fatalf("resumed body = %q, %v, %d requests", got, err, calls)
	}
	if api.SandboxArchiveDownloadTimeout(20<<30) <= api.SandboxDataTimeout ||
		api.SandboxArchiveDownloadTimeout(20<<30) >= api.CustomerRequestEnvelopeTimeout {
		t.Fatal("large archive timeout falls outside the request envelope")
	}
}

func TestSandboxArchiveRetriesBeforeFirstByte(t *testing.T) {
	const path = "/v1/sandbox-snapshots/snapshot/archive"
	const full = "archive"
	client := api.NewClient("https://example.test", "account-token")
	var calls int
	client.WrapTransport(func(http.RoundTripper) http.RoundTripper {
		return timeoutRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Path != path || r.Header.Get("Range") != "" || r.Header.Get("Authorization") != "" {
				t.Errorf("unexpected request %s %v", r.URL.Path, r.Header)
			}
			payload := ""
			if calls > 1 {
				payload = full
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Accept-Ranges": {"bytes"}},
				Body: io.NopCloser(strings.NewReader(payload)), ContentLength: int64(len(full))}, nil
		})
	})
	link := api.SandboxArchiveLink{SnapshotID: "snapshot", URL: path + "?" + api.SandboxFileLinkTokenParam + "=fixture",
		Bytes: int64(len(full))}
	body, err := client.OpenSandboxArchive(t.Context(), link)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil || string(got) != full || calls != 2 {
		t.Fatalf("retried body = %q, %v, %d requests", got, err, calls)
	}
}

func TestSandboxArchiveRenewsLinkThatExpiresDuringResume(t *testing.T) {
	const path = "/v1/sandbox-snapshots/snapshot/archive"
	const receiptDigest = "fixture-digest"
	const full = "helloworld"
	client := api.NewClient("https://example.test", "account-token")
	var requests, renewals int
	var expires time.Time
	link := api.SandboxArchiveLink{SnapshotID: "snapshot", URL: path + "?" + api.SandboxFileLinkTokenParam + "=old",
		Bytes: int64(len(full)), SHA256: receiptDigest}
	expires = time.Now().Add(500 * time.Millisecond)
	link.ExpiresAt = expires
	client.WrapTransport(func(http.RoundTripper) http.RoundTripper {
		return timeoutRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				renewals++
				if r.URL.Path != path+"-link" || r.Header.Get("Authorization") != "Bearer account-token" {
					t.Errorf("unexpected renewal %s %v", r.URL.Path, r.Header)
				}
				renewed := link
				renewed.URL = path + "?" + api.SandboxFileLinkTokenParam + "=new"
				renewed.ExpiresAt = time.Now().Add(time.Minute)
				raw, err := json.Marshal(renewed)
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: http.StatusCreated, ContentLength: int64(len(raw)),
					Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
			}
			requests++
			if requests == 1 {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Accept-Ranges": {"bytes"}},
					Body: io.NopCloser(strings.NewReader(full[:5])), ContentLength: int64(len(full))}, nil
			}
			if r.Header.Get("Range") != "bytes=5-9" || r.Header.Get("If-Range") != `"fixture-digest"` ||
				r.Header.Get("Authorization") != "" {
				t.Errorf("unexpected resume headers %v", r.Header)
			}
			if r.URL.Query().Get(api.SandboxFileLinkTokenParam) == "old" {
				if !time.Now().Before(expires) {
					t.Fatal("the resume must begin before the link expires")
				}
				time.Sleep(time.Until(expires) + time.Millisecond)
				return &http.Response{StatusCode: http.StatusNotFound, ContentLength: 0, Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: http.StatusPartialContent, Header: http.Header{"Content-Range": {"bytes 5-9/10"}},
				Body: io.NopCloser(strings.NewReader(full[5:])), ContentLength: 5}, nil
		})
	})
	body, err := client.OpenSandboxArchive(t.Context(), link)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil || string(got) != full || requests != 3 || renewals != 1 {
		t.Fatalf("resumed body = %q, %v, %d downloads and %d renewals", got, err, requests, renewals)
	}
}

func TestSandboxArchiveResumeBudgetTracksProgress(t *testing.T) {
	const path = "/v1/sandbox-snapshots/snapshot/archive"
	const size int64 = 256 << 20
	for _, tc := range []struct {
		name         string
		fragment     int64
		wantBytes    int64
		wantRequests int
	}{
		{"making progress", 64 << 20, size, 4},
		{"persistently interrupted", 1, 3, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := api.NewClient("https://example.test", "")
			var requests int
			client.WrapTransport(func(http.RoundTripper) http.RoundTripper {
				return timeoutRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					offset := int64(requests) * tc.fragment
					requests++
					if want := fmt.Sprintf("bytes=%d-%d", offset, size-1); r.Header.Get("Range") != want {
						t.Fatalf("range = %q, want %q", r.Header.Get("Range"), want)
					}
					return &http.Response{
						StatusCode: http.StatusPartialContent,
						Header: http.Header{
							"Accept-Ranges": {"bytes"},
							"Content-Range": {fmt.Sprintf("bytes %d-%d/%d", offset, size-1, size)},
						},
						ContentLength: size - offset,
						Body:          io.NopCloser(io.LimitReader(archiveZeroReader{}, tc.fragment)),
					}, nil
				})
			})
			body, err := client.OpenSandboxArchive(t.Context(), api.SandboxArchiveLink{SnapshotID: "snapshot",
				URL: path + "?" + api.SandboxFileLinkTokenParam + "=fixture", Bytes: size, SHA256: "fixture-digest"})
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			got, err := io.Copy(io.Discard, body)
			wantErr := tc.wantBytes < size
			if (err != nil) != wantErr || got != tc.wantBytes || requests != tc.wantRequests {
				t.Fatalf("copied %d bytes in %d requests, err %v", got, requests, err)
			}
		})
	}
}

type archiveZeroReader struct{}

func (archiveZeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestSandboxArchiveResumesAfterHTTP2StreamReset(t *testing.T) {
	const full = "ABCDEFGHIJ"
	const path = "/v1/sandbox-snapshots/fixture/archive"
	var requests atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.URL.Path != path {
			t.Errorf("unexpected archive request: %s %s", r.Proto, r.URL.Path)
		}
		switch requests.Add(1) {
		case 1:
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", fmt.Sprint(len(full)))
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, full[:4])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		case 2:
			if got := r.Header.Get("Range"); got != "bytes=4-9" {
				t.Errorf("resume range %q", got)
			}
			w.Header().Set("Content-Length", "6")
			w.Header().Set("Content-Range", "bytes 4-9/10")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, full[4:])
		default:
			t.Error("unexpected extra archive request")
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	client := api.NewClient(server.URL, "")
	client.WrapTransport(func(http.RoundTripper) http.RoundTripper { return server.Client().Transport })
	body, err := client.OpenSandboxArchive(t.Context(), api.SandboxArchiveLink{
		SnapshotID: "fixture", URL: path + "?" + api.SandboxFileLinkTokenParam + "=fixture", Bytes: int64(len(full)), SHA256: "fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil || string(got) != full || requests.Load() != 2 {
		t.Fatalf("read %q, error %T %v, %d request(s)", got, err, err, requests.Load())
	}
}
