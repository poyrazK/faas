package outbound

// adr: 20261223163000 — amendment: what one gateway process holds when every
// Free agent streams at once.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// trickleProvider answers Claude streams with one delta per interval until
// release closes.
func trickleProvider(release <-chan struct{}, interval time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(event, data string) {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
			w.(http.Flusher).Flush()
		}
		send("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[],"usage":{"input_tokens":20,"output_tokens":1}}}`)
		send("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for open := true; open; {
			select {
			case <-r.Context().Done():
				return
			case <-release:
				open = false
			case <-tick.C:
				send("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"a few words "}}`)
			}
		}
		send("content_block_stop", `{"type":"content_block_stop","index":0}`)
		send("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":10}}`)
		send("message_stop", `{"type":"message_stop"}`)
	}
}

// residentMB reads a process's resident memory.
func residentMB(t *testing.T, pid int) float64 {
	t.Helper()
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // our own child.
	if err != nil {
		t.Fatal(err)
	}
	kb, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	return float64(kb) / 1024
}

// freeAgents creates n Free accounts, each with one app bound to one Claude
// integration, and returns the "account/app" and integration of each.
func (f *aiPreviewFixture) freeAgents(n int) (callers, integrations []string) {
	f.t.Helper()
	callers, integrations = make([]string, n), make([]string, n)
	group, ctx := errgroup.WithContext(f.t.Context())
	group.SetLimit(4)
	for i := range n {
		group.Go(func() error {
			account, err := f.store.CreateAccount(ctx, "free-agent-"+uuid.NewString()+"@example.com", api.PlanFree)
			if err != nil {
				return err
			}
			app, err := f.store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "agent-" + uuid.NewString()[:13], RAMMB: 128})
			if err != nil {
				return err
			}
			offer, err := f.store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
				ID: uuid.NewString(), AccountID: account.ID, Name: "claude", Origin: api.OutboundAIAgentAllowanceOrigin,
				AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, Enabled: true,
				CredentialSource: CredentialSourceCustomerSealed, OwnerKind: IntegrationOwnerCustomer, AIProvider: api.OutboundAIProviderAnthropic,
				RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 10, Burst: 20, MaxInFlight: 2, RequestTimeoutMS: 30_000},
			})
			if err != nil {
				return err
			}
			callers[i], integrations[i] = account.ID+"/"+app.ID, offer.ID
			_, err = f.store.BindOutboundIntegration(ctx, account.ID, app.ID, offer.ID)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		f.t.Fatal(err)
	}
	return callers, integrations
}

// TestAIGatewayOpenStreams holds FAAS_AI_STREAMS Claude streams open on one
// gateway process, two for each Free account, for FAAS_AI_STREAM_SECONDS,
// then ends them all at once. It logs the process's memory and checks that no
// stream broke and every call was settled.
func TestAIGatewayOpenStreams(t *testing.T) {
	if os.Getenv("FAAS_AI_LOAD") != "1" {
		t.Skip("set FAAS_AI_LOAD=1 to hold many streams open on one AI gateway")
	}
	streams := soakEnvInt("FAAS_AI_STREAMS", 1000)
	hold := time.Duration(soakEnvInt("FAAS_AI_STREAM_SECONDS", 40)) * time.Second
	interval := time.Duration(soakEnvInt("FAAS_AI_STREAM_DELTA_MS", 250)) * time.Millisecond
	bodyKB := soakEnvInt("FAAS_AI_STREAM_BODY_KB", 32)
	release := make(chan struct{})
	f := newAIPreviewFixture(t, trickleProvider(release, interval), state.OutboundAIPolicy{})
	f.providerAddress = f.upstream.Listener.Addr().String()
	callers, integrations := f.freeAgents((streams + 1) / 2)
	host, _ := f.startGatewayHost(uuid.NewString(), aiLeaseRenewMin)
	idle := residentMB(t, f.hostPID)

	body := `{"model":"claude-haiku-4-5","max_tokens":256,"stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("word ", bodyKB*1024/5) + `"}]}`
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: streams}}
	var opened, broken atomic.Int64
	first := make([]time.Duration, streams)
	var opening, wg sync.WaitGroup
	slots := make(chan struct{}, 32) // callers that wait for a first byte at once
	begin := time.Now()
	for i := range streams {
		opening.Add(1)
		wg.Go(func() {
			started := sync.OnceFunc(func() { <-slots; opening.Done() })
			slots <- struct{}{}
			defer started()
			sent := time.Now()
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, host+Prefix+integrations[i/2]+"/v1/messages", strings.NewReader(body))
			if err != nil {
				t.Error(err)
				return
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set(gatewayHostCaller, callers[i/2])
			response, err := client.Do(request)
			if err != nil {
				broken.Add(1)
				t.Errorf("stream %d: %v", i, err)
				return
			}
			defer func() { _ = response.Body.Close() }()
			first[i] = time.Since(sent)
			if response.StatusCode == http.StatusOK {
				opened.Add(1)
				started()
			}
			raw, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(raw), "message_stop") {
				if broken.Add(1) <= 3 {
					t.Errorf("stream %d broke: status %d, %v, %.200q", i, response.StatusCode, err, raw)
				}
			}
		})
	}
	opening.Wait()
	openedIn := time.Since(begin)
	peak := residentMB(t, f.hostPID)
	for end := time.Now().Add(hold); time.Now().Before(end); time.Sleep(time.Second) {
		peak = max(peak, residentMB(t, f.hostPID))
	}
	var live int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM outbound_admission_leases WHERE expires_at > now()`).Scan(&live); err != nil {
		t.Fatal(err)
	}
	held := opened.Load() - broken.Load()
	ending := time.Now()
	close(release)
	wg.Wait()
	settled := f.waitForSettled(int64(streams), time.Minute)
	settledIn := time.Since(ending)
	peak = max(peak, residentMB(t, f.hostPID))
	slices.Sort(first)
	t.Logf("%d streams held %s with %d KB requests and a delta every %s: opened in %s, first byte p50 %s p99 %s", held, hold, bodyKB, interval,
		openedIn.Round(time.Millisecond), first[streams/2].Round(time.Millisecond), first[streams*99/100].Round(time.Millisecond))
	t.Logf("gateway memory: %.0f MB idle, %.0f MB at most, %.0f KB per stream; all ended and settled in %s", idle, peak,
		(peak-idle)*1024/float64(streams), settledIn.Round(time.Millisecond))
	if held != int64(streams) || broken.Load() != 0 || live != streams || settled != int64(streams) {
		t.Errorf("%d streams held of %d, %d broke, %d leases were live, %d calls settled", held, streams, broken.Load(), live, settled)
	}
}

// waitForSettled waits until want AI calls are settled with known usage, and
// returns how many are.
func (f *aiPreviewFixture) waitForSettled(want int64, limit time.Duration) (settled int64) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), limit)
	defer cancel()
	for {
		if err := f.pool.QueryRow(f.t.Context(), `SELECT COALESCE(sum(requests - usage_unknown_requests), 0)::bigint FROM outbound_ai_usage_daily`).Scan(&settled); err != nil {
			f.t.Fatal(err)
		}
		if settled >= want || ctx.Err() != nil {
			return settled
		}
		time.Sleep(200 * time.Millisecond)
	}
}
