package journeys

import (
	"bytes"
	"compress/gzip"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// TestFlagsAndExperiments' export destinations (ADR 20261205221000): daily
// files to a bucket and the webhook stream, each delivered for real to a
// destination the journey owns and read back.

// exportPrefix is the bucket destination's object prefix.
const exportPrefix = "gregale-e2e"

// ingestKey creates a server ingest key named name and revokes it when t
// ends. It skips t when event sources are not available to the account.
func (j *flagsJourney) ingestKey(t *testing.T, name string) string {
	t.Helper()
	return j.ingestKeyUntil(t, t, name)
}

// ingestKeyUntil creates an ingest key and deletes it when owner ends. A
// step whose key later steps use passes the parent test as owner: a key
// deleted with its step answers 401 to every later batch (prod load run
// 2026-12-20).
func (j *flagsJourney) ingestKeyUntil(t, owner *testing.T, name string) string {
	t.Helper()
	res := j.tg.run(t, time.Minute, "--json", "insight", "key", "create", name, "--project", j.project)
	if res.exit != 0 {
		p := res.problem()
		if strings.Contains(p, "no such API route") || strings.Contains(p, "unknown") || strings.Contains(p, "product analytics") {
			t.Skipf("event sources are not available: %s", p)
		}
		t.Fatalf("create ingest key: %s", p)
	}
	created := object(t, res.stdout)
	key := str(created, "key")
	if key != "" {
		j.tg.addSensitive(key)
	}
	if !strings.HasPrefix(key, "gik_s_") {
		t.Fatalf("ingest key = %s, want a gik_s_ server key", j.tg.redact(compact(created)))
	}
	owner.Cleanup(func() {
		j.tg.run(owner, time.Minute, "insight", "key", "delete", str(created, "id"), "--project", j.project)
	})
	return key
}

// ingest posts events to /v1/events with key and wants all of them accepted.
func (j *flagsJourney) ingest(t *testing.T, key string, events ...map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"events": events})
	r := send(http.MethodPost, j.tg.api+"/v1/events", map[string]string{"Authorization": "Bearer " + key, "Content-Type": "application/json"}, body)
	if r.status != http.StatusOK && r.status != http.StatusAccepted {
		t.Fatalf("POST /v1/events = %s", j.tg.redact(r.String()))
	}
	if accepted := num(jsonBody(t, r), "accepted"); int(accepted) != len(events) {
		t.Fatalf("POST /v1/events accepted %v of %d events: %s", accepted, len(events), j.tg.redact(r.String()))
	}
}

// destination creates an export destination from args (after the name) and
// deletes it when t ends. stdin, when set, is the bucket's secret key.
func (j *flagsJourney) destination(t *testing.T, name, stdin string, args ...string) map[string]any {
	t.Helper()
	full := append([]string{"--json", "insight", "destination", "create", name}, args...)
	full = append(full, "--project", j.project)
	var res cliResult
	if stdin != "" {
		res = j.tg.execStdin(t, stdin+"\n", time.Minute, full...)
	} else {
		res = j.tg.run(t, time.Minute, full...)
	}
	if res.exit != 0 {
		t.Fatalf("create %s destination: %s", name, j.tg.redact(res.problem()))
	}
	t.Cleanup(func() {
		j.tg.run(t, time.Minute, "insight", "destination", "delete", name, "--project", j.project)
	})
	return object(t, res.stdout)
}

// destinationError is the destination's LAST ERROR, for failure messages.
func (j *flagsJourney) destinationError(t *testing.T, name string) string {
	res := j.tg.run(t, time.Minute, "--json", "insight", "destination", "list", "--project", j.project)
	if res.exit != 0 {
		return res.problem()
	}
	docs, err := decodeObjects(res.stdout)
	if err != nil {
		return err.Error()
	}
	for _, doc := range docs {
		items, _ := field(doc, "items").([]any)
		if items == nil {
			items = []any{doc}
		}
		for _, item := range items {
			if str(item, "name") == name {
				return fmt.Sprintf("last_error=%q exported_through_day=%q next_attempt_at=%s",
					str(item, "last_error"), str(item, "exported_through_day"), str(item, "next_attempt_at"))
			}
		}
	}
	return "destination not listed"
}

// exportToBucket sends an event dated yesterday, points a bucket destination
// at a Gregale bucket and reads yesterday's gzipped NDJSON file back. A new
// destination's first file is yesterday's, written within minutes once the
// UTC day has settled (00:15).
func (j *flagsJourney) exportToBucket(t *testing.T) {
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	// The event must be yesterday's yet within FlagEventMaxAge (24 h) of now.
	if now.Before(today.Add(20*time.Minute)) || now.After(today.Add(23*time.Hour+50*time.Minute)) {
		t.Skipf("at %s UTC yesterday's file is not ready or yesterday is out of an event's reach; run between 00:20 and 23:50 UTC", now.Format("15:04"))
	}
	key := j.ingestKey(t, "e2e-bucket-export")
	c := j.customers[0]
	at := today.Add(-2 * time.Minute)
	j.ingest(t, key, map[string]any{"name": "order_archived", "customer_id": c.tenant, "value": 700, "at": at.Format(time.RFC3339)})

	storageKey := j.tg.scopedKey(t, "storage")
	b := &journeyBucket{app: j.tg.app(t, "flags-export")}
	t.Cleanup(func() { j.tg.removeBucket(t, storageKey, b) })
	j.tg.addBucket(t, b)
	cred := j.tg.mintS3Credential(t, storageKey, b)
	j.tg.addSensitive(cred.secret)

	j.destination(t, "e2e-bucket", cred.secret, "--kind", "bucket", "--endpoint", cred.endpoint, "--region", cred.region,
		"--bucket", objectBucket, "--prefix", exportPrefix, "--access-key-id", cred.accessKey, "--secret-access-key-stdin")

	client := s3Client(cred)
	day := "date=" + at.Format("2006-01-02") + "/"
	var file string
	eventually(t, "yesterday's export file lands in the bucket", 5*time.Minute, 15*time.Second, func() (bool, string) {
		out, err := client.ListObjectsV2(opContext(t), &s3.ListObjectsV2Input{Bucket: aws.String(objectBucket), Prefix: aws.String(exportPrefix + "/")})
		if err != nil {
			return false, err.Error()
		}
		var keys []string
		for _, o := range out.Contents {
			k := aws.ToString(o.Key)
			keys = append(keys, k)
			if strings.Contains(k, "/"+day) && strings.HasSuffix(k, ".ndjson.gz") {
				file = k
			}
		}
		return file != "", fmt.Sprintf("objects %v; %s", keys, j.destinationError(t, "e2e-bucket"))
	})
	if !strings.HasPrefix(file, exportPrefix+"/environment=") {
		t.Fatalf("export file %q is not under %s/environment=<slug>/date=YYYY-MM-DD/", file, exportPrefix)
	}
	obj, err := client.GetObject(opContext(t), &s3.GetObjectInput{Bucket: aws.String(objectBucket), Key: aws.String(file)})
	if err != nil {
		t.Fatalf("get %s: %v", file, err)
	}
	defer obj.Body.Close()
	got, err := io.ReadAll(obj.Body)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(got))
	if err != nil {
		t.Fatalf("%s is not gzip (%v): Content-Type %q, Content-Encoding %q, first bytes %q", file, err,
			aws.ToString(obj.ContentType), aws.ToString(obj.ContentEncoding), tail(string(got[:min(len(got), 80)]), 80))
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip %s: %v", file, err)
	}
	for _, line := range objects(t, raw) {
		if str(line, "name") == "order_archived" && str(line, "customer_id") == c.tenant && num(line, "value") == 700 && str(line, "source") == "server" {
			return
		}
	}
	t.Fatalf("%s has no order_archived event of %s: %s", file, c.tenant, tail(string(raw), 2000))
}

// exportToWebhook points a webhook destination at the probe's
// /hooks/analytics, sends an event and checks that a delivery carrying it
// arrives signed with the secret the create showed once.
func (j *flagsJourney) exportToWebhook(t *testing.T) {
	if j.runtime != "node" {
		t.Skipf("only the Node probe records webhook deliveries")
	}
	key := j.ingestKey(t, "e2e-webhook-export")
	created := j.destination(t, "e2e-stream", "", "--kind", "webhook", "--url", j.base+"/hooks/analytics")
	secret := str(created, "signing_secret")
	if !strings.HasPrefix(secret, "whsec_") {
		t.Fatalf("webhook create showed no whsec_ signing secret: %s", j.tg.redact(compact(created)))
	}
	j.tg.addSensitive(secret)
	// A webhook starts with events received after it was created.
	c := j.customers[1%len(j.customers)]
	j.ingest(t, key, map[string]any{"name": "order_streamed", "customer_id": c.tenant, "value": 300})

	var got map[string]any
	eventually(t, "a signed delivery with the event reaches the probe", 5*time.Minute, 10*time.Second, func() (bool, string) {
		r := get(j.base + "/hooks/analytics")
		if r.status != http.StatusOK {
			return false, r.String()
		}
		list, _ := field(jsonBody(t, r), "deliveries").([]any)
		for _, d := range list {
			if strings.Contains(str(d, "body"), "order_streamed") {
				got, _ = d.(map[string]any)
				return true, ""
			}
		}
		return false, fmt.Sprintf("%d deliveries without the event; %s", len(list), j.destinationError(t, "e2e-stream"))
	})

	id, ts, sig, body := str(got, "id"), str(got, "timestamp"), str(got, "signature"), str(got, "body")
	if id == "" || ts == "" || sig == "" {
		t.Fatalf("delivery lacks X-Faas-Delivery-Id, -Webhook-Timestamp or -Webhook-Signature; headers %v", field(got, "headers"))
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "." + id + "."))
	mac.Write([]byte(body))
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); !hmac.Equal([]byte(sig), []byte(want)) {
		t.Fatalf("delivery %s signature does not verify with the shown secret", id)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("delivery body is not JSON: %v", err)
	}
	events, _ := field(doc, "payload.events").([]any)
	for _, e := range events {
		if str(e, "name") == "order_streamed" && str(e, "customer_id") == c.tenant && str(e, "source") == "server" {
			return
		}
	}
	t.Fatalf("delivery payload.events has no order_streamed event of %s: %s", c.tenant, tail(body, 2000))
}
