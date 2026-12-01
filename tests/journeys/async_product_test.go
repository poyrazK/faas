package journeys

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// deployFunctionsProject deploys a functions project fixture under project and
// stops the story when it fails.
func (tg *target) deployFunctionsProject(t *testing.T, src, project string) {
	t.Helper()
	tg.deploySlots <- struct{}{}
	defer func() { <-tg.deploySlots }()
	res := tg.exec(t, tg.token, t.TempDir(), 2*deployLimit+5*time.Minute, "deploy", "--path", src, "--name", project,
		"--wait", "--timeout", deployLimit.String(), "--yes", "--no-require-authn", "--reason", "e2e-journeys run "+tg.runID)
	if res.exit != 0 {
		t.Fatalf("deploy %s failed (exit %d): %s\n%s", project, res.exit, tg.redact(res.problem()), tg.redact(tail(string(res.stdout)+string(res.stderr), 2000)))
	}
}

// webhookDelivery is one provider's signed request: the headers that carry
// its identity and signature, and the body they sign.
type webhookDelivery struct {
	headers map[string]string
	body    []byte
	eventID string
}

// webhookProvider signs a delivery for an endpoint the way the provider
// does, and names the header a tampered delivery is refused for.
type webhookProvider struct {
	name            string
	secret          string
	signatureHeader string
	// bodyOnly providers (GitHub, Shopify) sign only the body, so their
	// delivery id is unsigned: Gregale deduplicates on event type and body,
	// and hands the delivery id to the app as X-Gregale-Webhook-Delivery-Id.
	bodyOnly bool
	sign     func(secret, eventID string, body []byte) webhookDelivery
}

func hmacSHA256(key, msg []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(msg)
	return mac.Sum(nil)
}

func webhookProviders(t *testing.T) []webhookProvider {
	t.Helper()
	plain := hex.EncodeToString(randomBytes(t, 24))
	return []webhookProvider{
		{
			name:            "standard_webhooks",
			secret:          "whsec_" + base64.StdEncoding.EncodeToString(randomBytes(t, 32)),
			signatureHeader: "webhook-signature",
			sign: func(secret, eventID string, body []byte) webhookDelivery {
				key, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
				ts := strconv.FormatInt(time.Now().Unix(), 10)
				sig := base64.StdEncoding.EncodeToString(hmacSHA256(key, []byte(eventID+"."+ts+"."+string(body))))
				return webhookDelivery{eventID: eventID, body: body, headers: map[string]string{
					"webhook-id": eventID, "webhook-timestamp": ts, "webhook-signature": "v1," + sig,
				}}
			},
		},
		{
			name:            "github",
			bodyOnly:        true,
			secret:          plain,
			signatureHeader: "X-Hub-Signature-256",
			sign: func(secret, eventID string, body []byte) webhookDelivery {
				return webhookDelivery{eventID: eventID, body: body, headers: map[string]string{
					"X-GitHub-Delivery": eventID, "X-GitHub-Event": "push",
					"X-Hub-Signature-256": "sha256=" + hex.EncodeToString(hmacSHA256([]byte(secret), body)),
				}}
			},
		},
		{
			name:            "shopify",
			bodyOnly:        true,
			secret:          plain,
			signatureHeader: "X-Shopify-Hmac-Sha256",
			sign: func(secret, eventID string, body []byte) webhookDelivery {
				return webhookDelivery{eventID: eventID, body: body, headers: map[string]string{
					"X-Shopify-Webhook-Id": eventID, "X-Shopify-Topic": "orders/create",
					"X-Shopify-Hmac-Sha256": base64.StdEncoding.EncodeToString(hmacSHA256([]byte(secret), body)),
				}}
			},
		},
	}
}

func postDelivery(endpoint string, d webhookDelivery) httpResult {
	headers := map[string]string{"Content-Type": "application/json"}
	for k, v := range d.headers {
		headers[k] = v
	}
	return send(http.MethodPost, endpoint, headers, d.body)
}

// TestInboundWebhookProviders creates an inbound webhook endpoint for each
// provider that signs its own way (Standard Webhooks, GitHub, Shopify) on a
// deployed receiver, then for each one: a correctly signed delivery is
// accepted (202), a tampered one is refused with 400
// inbound_webhook_bad_signature naming the provider's signature header, a
// redelivery of the accepted event is answered as a duplicate, and the
// delivery reaches the handler once with the provider's metadata. It skips
// on a plan without inbound webhooks.
func TestInboundWebhookProviders(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	project := tg.slug("hooks")
	recv := project + "-recv"
	tg.ownApp(t, recv)
	s := newStory(t)

	if !s.step("deploy_receiver", func(t *testing.T) {
		tg.deployFunctionsProject(t, fixtureSource(t, "webhook-receiver"), project)
	}) {
		return
	}
	key := tg.scopedKey(t, "hooks")

	for _, p := range webhookProviders(t) {
		var endpoint string
		if !s.step(p.name+"_endpoint", func(t *testing.T) {
			r := tg.apiCall(http.MethodPost, "/v1/apps/"+recv+"/inbound-webhooks", map[string]any{
				"name": "e2e-" + strings.ReplaceAll(p.name, "_", "-"), "provider": p.name,
				"signing_secret": p.secret, "delivery_path": "/hooks",
			}, key)
			if r.status == http.StatusPaymentRequired || r.status == http.StatusForbidden {
				t.Skipf("this account cannot create inbound webhooks: %s", r.String())
			}
			doc := jsonBody(t, r)
			endpoint = str(doc, "endpoint_url")
			if r.status != http.StatusCreated && r.status != http.StatusOK || endpoint == "" || str(doc, "provider") != p.name {
				t.Fatalf("create %s endpoint = %s, want 201 with an endpoint_url", p.name, r.String())
			}
		}) {
			continue
		}
		eventID := "e2e-" + tg.runID + "-" + p.name
		body := []byte(fmt.Sprintf(`{"type":"journey.ping","action":"created","run":%q}`, tg.runID))
		delivery := p.sign(p.secret, eventID, body)

		s.check(p.name+"_bad_signature_refused", func(t *testing.T) {
			// The signature covers another body, as if the payload were
			// changed in transit; the body itself stays valid JSON.
			tampered := p.sign(p.secret, eventID+"-tampered", []byte(`{"type":"journey.ping","tampered":true}`))
			tampered.body = body
			r := postDelivery(endpoint, tampered)
			doc := jsonBody(t, r)
			if r.status != http.StatusBadRequest || str(doc, "code") != "inbound_webhook_bad_signature" ||
				!strings.Contains(strings.ToLower(str(doc, "detail")), strings.ToLower(p.signatureHeader)) {
				t.Fatalf("tampered %s delivery = %s, want 400 inbound_webhook_bad_signature naming %s", p.name, r.String(), p.signatureHeader)
			}
		})
		var receipt string
		if !s.step(p.name+"_signed_accepted", func(t *testing.T) {
			r := postDelivery(endpoint, delivery)
			doc := jsonBody(t, r)
			receipt = str(doc, "receipt_id")
			if r.status != http.StatusAccepted || receipt == "" || field(doc, "duplicate") != false {
				t.Fatalf("signed %s delivery = %s, want 202 with a new receipt", p.name, r.String())
			}
		}) {
			continue
		}
		s.check(p.name+"_redelivery_duplicate", func(t *testing.T) {
			r := postDelivery(endpoint, p.sign(p.secret, eventID, body))
			doc := jsonBody(t, r)
			if r.status != http.StatusAccepted || field(doc, "duplicate") != true || str(doc, "receipt_id") != receipt {
				t.Fatalf("redelivered %s event = %s, want 202 duplicate with receipt %s", p.name, r.String(), receipt)
			}
		})
		if p.bodyOnly {
			s.check(p.name+"_replay_under_new_id_duplicate", func(t *testing.T) {
				// The delivery id is not signed; anyone who saw this delivery
				// could resend it under a fresh one. Same body, same event.
				r := postDelivery(endpoint, p.sign(p.secret, eventID+"-replayed", body))
				doc := jsonBody(t, r)
				if r.status != http.StatusAccepted || field(doc, "duplicate") != true || str(doc, "receipt_id") != receipt {
					t.Fatalf("%s replay under a new delivery id = %s, want 202 duplicate with receipt %s", p.name, r.String(), receipt)
				}
			})
		}
		s.check(p.name+"_reaches_handler_once", func(t *testing.T) {
			line := "e2e-webhook source=inbound_webhook provider=" + p.name + " delivery=" + eventID + " "
			var count int
			eventually(t, p.name+" delivery in `gregale logs`", 5*time.Minute, 5*time.Second, func() (bool, string) {
				res := tg.run(t, time.Minute, "logs", recv, "--grep", eventID, "--since", "30m")
				if res.exit != 0 {
					return false, res.problem()
				}
				count = strings.Count(string(res.stdout), line)
				return count > 0, "no " + line + " in output: " + tail(string(res.stdout), 300)
			})
			if count != 1 {
				t.Errorf("%s event reached the handler %d times, want once", p.name, count)
			}
		})
	}
}

var loopHopLine = regexp.MustCompile(`e2e-loop tag=(\S+) fn=(\w+) hop=(\d*)`)

// TestAsyncLoopGuard deploys two functions that send() to each other forever,
// forwarding the async hop of the delivery each handles, and starts one chain.
// Gregale runs hops 1 to 16, alternating pong and ping, and dead-letters the
// 17th delivery with async_loop_detected instead of running it, so the loop
// stops on its own. It skips on a plan without async invocations.
func TestAsyncLoopGuard(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	project := tg.slug("loop")
	ping, pong := project+"-ping", project+"-pong"
	for _, slug := range []string{ping, pong} {
		tg.ownApp(t, slug)
	}
	tag := "e2e-" + tg.runID
	s := newStory(t)

	if !s.step("deploy_project", func(t *testing.T) {
		tg.deployFunctionsProject(t, fixtureSource(t, "async-loop"), project)
	}) {
		return
	}
	if !s.step("start_chain", func(t *testing.T) {
		var doc map[string]any
		eventually(t, "ping sends the first message to pong", 2*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(tg.appURL(ping) + "/start?tag=" + tag)
			if r.status != http.StatusOK {
				return false, r.String()
			}
			doc = jsonBody(t, r)
			return num(doc, "status") != 0, compact(doc)
		})
		if num(doc, "status") == http.StatusForbidden && strings.Contains(compact(doc), "plan") {
			t.Skipf("the account's plan has no async invocations: %s", compact(doc))
		}
		if num(doc, "status") != http.StatusAccepted || str(doc, "body.id") == "" {
			t.Fatalf("start = %s, want 202 with an invocation id", compact(doc))
		}
	}) {
		return
	}

	s.check("loop_dead_lettered", func(t *testing.T) {
		requireCapabilities(t, tg, "dead-letter-queues")
		var dead map[string]any
		eventually(t, "hop 17 in pong's dead letters", 10*time.Minute, 10*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "dlq", "list", pong, "--source", "invocation", "--limit", "200")
			if res.exit != 0 {
				return false, res.problem()
			}
			for _, event := range items(object(t, res.stdout), "events") {
				if strings.Contains(compact(field(event, "payload")), tag) {
					dead = event
					return true, ""
				}
			}
			return false, "no dead letter for " + tag
		})
		detail := object(t, tg.ok(t, time.Minute, "dlq", "get", pong, str(dead, "id")).stdout)
		if !strings.Contains(compact(detail), "async_loop_detected") {
			t.Fatalf("pong's dead letter does not name async_loop_detected: %s", compact(detail))
		}
	})
	s.check("each_hop_ran_once", func(t *testing.T) {
		hops := map[int]string{}
		eventually(t, "hops 1 to 16 in `gregale logs`", 5*time.Minute, 10*time.Second, func() (bool, string) {
			hops = map[int]string{}
			for _, slug := range []string{ping, pong} {
				res := tg.run(t, time.Minute, "logs", slug, "--grep", tag, "--since", "30m")
				if res.exit != 0 {
					return false, res.problem()
				}
				for _, m := range loopHopLine.FindAllStringSubmatch(string(res.stdout), -1) {
					hop, err := strconv.Atoi(m[3])
					if m[1] != tag || err != nil {
						continue
					}
					if prev, seen := hops[hop]; seen && prev != m[2] {
						t.Fatalf("hop %d ran on both %s and %s", hop, prev, m[2])
					}
					hops[hop] = m[2]
				}
			}
			return len(hops) >= 16, fmt.Sprintf("saw hops %v", hops)
		})
		for hop := 1; hop <= 16; hop++ {
			want := pong
			if hop%2 == 0 {
				want = ping
			}
			if fn, ok := hops[hop]; !ok || project+"-"+fn != want {
				t.Errorf("hop %d ran on %q, want %s", hop, fn, want)
			}
		}
		for hop := range hops {
			if hop > 16 {
				t.Errorf("hop %d ran; the guard should have stopped the chain at 16", hop)
			}
		}
	})
}

// TestCronFrequencyLimit creates a cron that fires every five minutes. Free
// allows one cron that fires at most hourly, so it is refused with 402
// plan_cron_too_frequent there; every other plan accepts it.
func TestCronFrequencyLimit(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug, _ := tg.deployProbe(t, "cronfreq")
	plan := str(object(t, tg.ok(t, time.Minute, "whoami").stdout), "plan")

	res := tg.run(t, time.Minute, "cron", "create", "--app", slug, "--schedule", "*/5 * * * *", "--path", "/tick")
	if plan == "free" {
		if res.exit == 0 || res.problemCode() != "plan_cron_too_frequent" {
			t.Fatalf("a five-minute cron on Free: exit %d, %s; want plan_cron_too_frequent", res.exit, res.problem())
		}
		return
	}
	if res.exit != 0 {
		t.Fatalf("a five-minute cron on %s: exit %d, %s; want it created", plan, res.exit, res.problem())
	}
	if id := str(object(t, res.stdout), "id"); id != "" {
		tg.run(t, time.Minute, "cron", "delete", id)
	}
}
