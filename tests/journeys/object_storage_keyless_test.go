package journeys

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Keyless bucket bindings (ADR-20261208152756) are a preview: apid serves
// them only to accounts the object-storage-keyless-bindings capability
// admits, and the journey skips while `add bucket --keyless` answers that
// the capability is not released.

// keylessJourney is the state TestKeylessBucketBinding's steps share.
type keylessJourney struct {
	tg      *target
	key     string // API key for the bucket cleanup's object calls
	bucket  *journeyBucket
	base    string
	src     string
	binding string
	// unavailable is set when the account has no keyless bindings; the
	// journey then skips instead of failing its later steps.
	unavailable string
}

// TestKeylessBucketBinding is a customer's keyless bucket journey: deploy an
// app that uses an unchanged AWS SDK, bind a bucket to it with `gregale add
// bucket --keyless`, and check the app reads and writes the bucket with a
// 30-minute workload credential while no stored key reaches it. Revoking
// the binding stops the app's access.
//
// The beta gate (ADR-20261210085843) adds moving an existing binding off its
// key: the bucket is bound again with a stored key, `audit` lists that
// binding, `convert --all --wait` switches it, and the app reads and writes
// with a workload credential again with no key in its environment.
func TestKeylessBucketBinding(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "object-storage")
	j := &keylessJourney{tg: tg, bucket: &journeyBucket{app: tg.app(t, "keyless")}}
	j.base = tg.appURL(j.bucket.app)
	j.key = tg.scopedKey(t, "keyless-storage")
	// The source outlives every step: a subtest's TempDir is gone when it ends.
	j.src = fixtureSource(t, "keyless-bucket")
	// Gregale refuses to delete an app that still has buckets, so the
	// bucket goes first (cleanups run last-registered first).
	t.Cleanup(func() { tg.removeBucket(t, j.key, j.bucket) })
	s := newStory(t)
	s.step("deploy_app", j.deploy)
	s.step("bind_keyless", j.bind)
	if j.unavailable != "" {
		t.Skipf("keyless bindings are not released to this account: %s", j.unavailable)
	}
	s.step("app_gets_no_stored_key", j.noStoredKey)
	// A step, not a check: revoking proves nothing unless access worked first.
	s.step("sdk_reads_and_writes_with_workload_credential", j.roundtrip)
	s.step("revoke_stops_access", j.revoke)
	s.step("rebind_with_stored_key", j.bindKeyed)
	s.check("audit_lists_the_stored_key", j.audit)
	s.step("convert_all_switches_it", j.convertAll)
	s.step("converted_app_gets_no_stored_key", j.noStoredKey)
	s.step("converted_sdk_reads_and_writes_with_workload_credential", j.roundtrip)
	s.step("revoke_converted_binding", j.revoke)
}

func (j *keylessJourney) deploy(t *testing.T) {
	j.tg.deploy(t, j.bucket.app, "--path", j.src)
}

// bind adds the bucket keyless and redeploys, so the app starts with the
// binding's variables and, as it sets no AWS variables of its own, the AWS
// SDK defaults.
func (j *keylessJourney) bind(t *testing.T) {
	res := j.tg.run(t, 6*time.Minute, "add", "bucket", objectBucket, "--app", j.bucket.app, "--env", "default", "--keyless")
	if res.exit != 0 {
		if code := res.problemCode(); code == "object_storage_keyless_unavailable" || code == "capability_not_released" {
			j.unavailable = res.problem()
			t.Skipf("keyless bindings are not released to this account: %s", res.problem())
		}
		t.Fatalf("add bucket --keyless failed (exit %d): %s", res.exit, res.problem())
	}
	doc := object(t, res.stdout)
	j.bucket.id, j.binding = str(doc, "bucket.id"), str(doc, "binding.id")
	if j.bucket.id == "" || j.binding == "" || str(doc, "binding.keyless") != "true" || str(doc, "binding.aws_sdk_defaults") != "true" ||
		str(doc, "binding.secret_keys.access_key_id") != "" || !strings.HasSuffix(str(doc, "binding.secret_keys.credentials_uri"), "_CREDENTIALS_URI") {
		t.Fatalf("add bucket --keyless returned an unexpected binding: %s", compact(doc))
	}
	j.tg.deploy(t, j.bucket.app, "--path", j.src, "--rollout", "immediate")
}

// bindKeyed binds the bucket again, this time with a stored key, and
// redeploys, so the app starts with the key: the binding a customer had
// before keyless bindings.
func (j *keylessJourney) bindKeyed(t *testing.T) {
	res := j.tg.ok(t, 6*time.Minute, "add", "bucket", objectBucket, "--app", j.bucket.app, "--env", "default")
	doc := object(t, res.stdout)
	j.binding = str(doc, "binding.id")
	if j.binding == "" || str(doc, "binding.keyless") == "true" || str(doc, "binding.secret_keys.access_key_id") == "" {
		t.Fatalf("add bucket without --keyless returned an unexpected binding: %s", compact(doc))
	}
	j.tg.deploy(t, j.bucket.app, "--path", j.src, "--rollout", "immediate")
	eventually(t, "the app sees the stored key", 3*time.Minute, 5*time.Second, func() (bool, string) {
		r := get(j.base + "/")
		if r.status != http.StatusOK {
			return false, r.String()
		}
		doc := jsonBody(t, r)
		return str(doc, "stored_key") == "true" && str(doc, "keyless") == "false", compact(doc)
	})
}

// audit lists the app's bindings that still hand it a stored key: the one
// just made, and nothing once it is converted.
func (j *keylessJourney) audit(t *testing.T) {
	if !j.audited(t, j.binding) {
		t.Fatalf("audit did not list stored-key binding %s", j.binding)
	}
}

// audited reports whether `audit` lists binding (any binding when empty).
func (j *keylessJourney) audited(t *testing.T, binding string) bool {
	doc := object(t, j.tg.ok(t, time.Minute, "app", "binding", "object-storage", "audit", j.bucket.app).stdout)
	for _, item := range asSlice(field(doc, "items")) {
		if str(item, "app") != j.bucket.app {
			t.Fatalf("audit of %s listed another app's binding: %s", j.bucket.app, compact(doc))
		}
		if binding == "" || str(item, "id") == binding {
			return true
		}
	}
	return false
}

// convertAll switches every stored-key binding of the app, waits for the
// app's instances to roll onto the keyless variables, and checks that audit
// then lists none.
func (j *keylessJourney) convertAll(t *testing.T) {
	res := j.tg.ok(t, 8*time.Minute, "app", "binding", "object-storage", "convert", j.bucket.app, "--all", "--yes", "--wait")
	doc := object(t, res.stdout)
	items := asSlice(field(doc, "items"))
	if len(items) != 1 || str(items[0], "id") != j.binding || str(items[0], "result") != "switched" {
		t.Fatalf("convert --all = %s; want binding %s switched", compact(doc), j.binding)
	}
	if j.audited(t, "") {
		t.Fatal("audit still lists a stored-key binding after convert --all")
	}
}

// noStoredKey waits for the app to see the keyless binding and checks that
// no access key variable reached it.
func (j *keylessJourney) noStoredKey(t *testing.T) {
	eventually(t, "the app sees the keyless binding", 3*time.Minute, 5*time.Second, func() (bool, string) {
		r := get(j.base + "/")
		if r.status != http.StatusOK {
			return false, r.String()
		}
		doc := jsonBody(t, r)
		return str(doc, "keyless") == "true" && str(doc, "bucket") != "", compact(doc)
	})
	if doc := jsonBody(t, get(j.base+"/")); str(doc, "stored_key") != "false" {
		t.Fatalf("a keyless binding delivered a stored key: %s", compact(doc))
	}
}

// roundtrip writes and reads an object through the app's AWS SDK client,
// which resolved a workload credential (GRGW…) from the guest endpoint.
func (j *keylessJourney) roundtrip(t *testing.T) {
	body := "keyless " + j.tg.slug("object")
	r := get(j.base + "/roundtrip?" + url.Values{"key": {"e2e/keyless.txt"}, "body": {body}}.Encode())
	if r.status != http.StatusOK {
		t.Fatalf("the app's S3 round trip failed: %s", r.String())
	}
	doc := jsonBody(t, r)
	if str(doc, "body") != body || str(doc, "access_key_prefix") != "GRGW" {
		t.Fatalf("the app's S3 round trip returned %s, want body %q from a GRGW workload credential", compact(doc), body)
	}
}

// revoke deletes the binding: its variables go, its workload credentials
// stop resolving, and the app can no longer reach the bucket. Only the app's
// own answer counts: 409 once the variables are gone, or the S3 gateway's
// 403 for the revoked credential; an edge 5xx during the refresh does not.
func (j *keylessJourney) revoke(t *testing.T) {
	j.tg.ok(t, 2*time.Minute, "app", "binding", "object-storage", "revoke", j.bucket.app, j.bucket.id, j.binding)
	eventually(t, "the app loses the bucket", 5*time.Minute, 10*time.Second, func() (bool, string) {
		r := get(j.base + "/roundtrip?" + url.Values{"key": {"e2e/after-revoke.txt"}, "body": {"denied"}}.Encode())
		switch r.status {
		case http.StatusConflict:
			return true, r.String()
		case http.StatusBadGateway:
			// The app's own 502 carries the gateway's status; an edge 502 has
			// no JSON body and does not count.
			var doc struct {
				Status int `json:"status"`
			}
			return json.Unmarshal(r.body, &doc) == nil && doc.Status == http.StatusForbidden, r.String()
		}
		return false, r.String()
	})
}
