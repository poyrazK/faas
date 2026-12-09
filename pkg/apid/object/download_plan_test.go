package object

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

func TestObjectDownloadPlanUsesOneProviderMetadataRequest(t *testing.T) {
	const physical, key, partCount, etag = "physical", "planned-download", 40, `"selected"`
	const partSize = 2
	parts := make([]objectchecksum.Part, partCount)
	var partXML strings.Builder
	for i := range parts {
		text := fmt.Sprintf("%02d", i+1)
		digest := sha256.Sum256([]byte(text))
		checksum := base64.StdEncoding.EncodeToString(digest[:])
		parts[i] = objectchecksum.Part{Number: int32(i + 1), Size: partSize, Value: checksum}
		fmt.Fprintf(&partXML, "<Part><PartNumber>%d</PartNumber><Size>%d</Size><ChecksumSHA256>%s</ChecksumSHA256></Part>", i+1, partSize, checksum)
	}
	composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	if err != nil {
		t.Fatal(err)
	}
	var metadata, data, heads atomic.Int32
	var overwritten, holdDisconnected, wrongSuffix atomic.Bool
	firstEntered, releaseFirst, disconnectEntered := make(chan struct{}), make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+physical+"/"+key {
			t.Error("unexpected provider path", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		selected := etag
		if overwritten.Load() {
			selected = `"replacement"`
		}
		w.Header().Set("ETag", selected)
		switch {
		case r.Method == http.MethodGet && r.URL.Query().Has("attributes"):
			metadata.Add(1)
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, "<GetObjectAttributesResponse><ETag>%s</ETag><ObjectSize>%d</ObjectSize><Checksum><ChecksumType>COMPOSITE</ChecksumType><ChecksumSHA256>%s</ChecksumSHA256></Checksum>"+
				"<ObjectParts><PartsCount>%d</PartsCount><MaxParts>1000</MaxParts><PartNumberMarker>0</PartNumberMarker><IsTruncated>false</IsTruncated>%s</ObjectParts></GetObjectAttributesResponse>",
				selected, partCount*partSize, composite.Value, partCount, partXML.String())
		case r.Method == http.MethodHead:
			heads.Add(1)
			t.Error("download plan issued a provider HEAD")
			w.WriteHeader(http.StatusBadRequest)
		case r.Method == http.MethodGet && r.Header.Get("Range") != "":
			data.Add(1)
			if r.Header.Get("Range") != "bytes=3-3" || r.Header.Get("If-Match") != etag ||
				r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("X-Amz-Checksum-Mode") != "" ||
				r.URL.Query().Has("partNumber") {
				t.Error("provider suffix read lacked its exact range and revision")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			suffix := "bytes 3-3/80"
			if wrongSuffix.Load() {
				suffix = "bytes 2-2/80"
			}
			w.Header().Set("Content-Length", "1")
			w.Header().Set("Content-Range", suffix)
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "2")
		case r.Method == http.MethodGet:
			readNumber := data.Add(1)
			number, err := strconv.Atoi(r.URL.Query().Get("partNumber"))
			if err != nil || number < 1 || number > partCount || r.Header.Get("If-Match") != etag {
				t.Error("provider read lacked the fixed revision and part number")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if selected != etag {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			if readNumber == 1 {
				close(firstEntered)
				select {
				case <-releaseFirst:
				case <-r.Context().Done():
					return
				}
			}
			if holdDisconnected.Load() {
				close(disconnectEntered)
				<-r.Context().Done()
				return
			}
			offset := (number - 1) * partSize
			w.Header().Set("Content-Length", strconv.Itoa(partSize))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+partSize-1, partCount*partSize))
			w.Header().Set("X-Amz-Mp-Parts-Count", strconv.Itoa(partCount))
			w.Header().Set("X-Amz-Checksum-Sha256", parts[number-1].Value)
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, fmt.Sprintf("%02d", number))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(upstream.Close)

	ctx := t.Context()
	fixture := &downloadClaimFixtureStore{MemStore: state.NewMemStore(), finished: make(chan struct{}, partCount+4)}
	st := statetest.NewMem(fixture)
	config := receiptRecoveryBackend(upstream.URL, false)
	config.VerifiedDownloadSHA256, config.VerifiedMultipartDownloadSHA256 = true, true
	config.ResumableVerifiedDownloads = true
	policy := api.ObjectStoragePolicy{
		MaxAccountBytes: 1000, MaxBucketBytes: 1000, MaxAccountKeys: 100, MaxMonthlyCostMillicents: 100,
		MaxMonthlyRequests: 10000, MaxMonthlyEgressBytes: 1000, MaxMonthlyAuthorizations: 10000, MaxReportAgeSeconds: 3600,
	}
	registry := receiptRecoveryRegistry(t, policy, config)
	registry.SignedPartDownloadsEnabled = true
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	acct, err := st.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "planned-parts", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	bucket := receiptRecoveryBucket(t, st, backend, acct.ID, app.ID, "assets", physical)
	var timeShift atomic.Int64
	for range api.MaxObjectURLCapabilitiesPerBucket - 2 {
		id := uuid.NewString()
		accessKey, _, err := api.GenerateObjectS3Credential()
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = st.IssueObjectURLCredential(ctx, state.ObjectS3Credential{
			ID: id, AccountID: bucket.AccountID, BucketID: bucket.ID, AccessKeyID: accessKey,
			SecretSealed: []byte("seed"), KID: "seed", Label: "seed", Permission: state.ObjectBucketPermissionRead,
			Status: state.ObjectS3CredentialStatusActive,
			URL: &state.ObjectURLCapability{
				Request:   api.ObjectSignRequest{Method: http.MethodGet, Key: "seed", ExpiresIn: 600},
				ExpiresAt: time.Now().Add(10 * time.Minute).Truncate(time.Second),
			},
		}, state.ObjectUploadCompletion{}, policy)
		if err != nil {
			t.Fatal("fill bucket URL slots", err)
		}
	}
	issue, redeem, plan, batch, client := newSignedDownloadFixture(t, st, registry, bucket, &timeShift)
	result := plan(api.ObjectDownloadPlanRequest{Key: key}, http.StatusOK)
	if result.ETag != etag || result.SizeBytes != partCount*partSize || result.Manifest.ChecksumSHA256 != composite.Value ||
		len(result.PartProofs) != partCount || len(result.Manifest.Parts) != partCount || !time.Now().Before(result.ExpiresAt) || !result.PartRangeRetries {
		t.Fatal("download plan differs from the provider layout")
	}
	partRequest := func(number int32) api.ObjectSignRequest {
		return api.ObjectSignRequest{Method: http.MethodGet, Key: key, IfMatch: etag, PartNumber: &number, ChecksumMode: "ENABLED", ExpiresIn: 60}
	}
	issue(partRequest(1), http.StatusBadRequest, result.PartProofs[1])
	batchRequest := api.ObjectDownloadPartBatchRequest{
		ObjectDownloadPlanRequest: api.ObjectDownloadPlanRequest{Key: key, IfMatch: etag},
		ExpiresIn:                 60,
		Parts: []api.ObjectDownloadPartProof{
			{PartNumber: 1, Proof: result.PartProofs[0]},
			{PartNumber: 2, Proof: result.PartProofs[2]},
		},
	}
	batch(batchRequest, http.StatusBadRequest)
	batchRequest.Parts[1] = batchRequest.Parts[0]
	batch(batchRequest, http.StatusBadRequest)
	batchRequest.Parts[1] = api.ObjectDownloadPartProof{PartNumber: 2, Proof: result.PartProofs[1]}
	batchRequest.Parts = append(batchRequest.Parts, api.ObjectDownloadPartProof{PartNumber: 3, Proof: result.PartProofs[2]})
	issued := batch(batchRequest, http.StatusOK).Parts
	if len(issued) != 2 || issued[0].PartNumber != 1 || issued[1].PartNumber != 2 {
		t.Fatalf("expected the first two parts with two slots free, got %d grants", len(issued))
	}
	first := issued[0].Signed
	if metadata.Load() != 1 || heads.Load() != 0 || data.Load() != 0 || strings.Contains(first.URL, result.PartProofs[0]) {
		t.Fatal("planned signing made an extra provider request or exposed the proof")
	}
	firstRead := startPlannedDownload(t, ctx, client, first)
	waitForDownloadEvent(t, firstEntered)
	if status, _, body := redeem(first, nil); status != http.StatusForbidden || body == "01" || data.Load() != 1 {
		t.Fatal("concurrent replay reached the provider", status, body, data.Load())
	}
	batchRequest.Parts = batchRequest.Parts[2:]
	batch(batchRequest, http.StatusConflict)
	issue(partRequest(3), http.StatusConflict, result.PartProofs[2])
	close(releaseFirst)
	select {
	case got := <-firstRead:
		if got.status != http.StatusPartialContent || got.body != "01" || got.err != nil {
			t.Fatal("winning download failed", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("winning download did not complete")
	}
	waitForDownloadEvent(t, fixture.finished)
	if status, _, _ := redeem(first, nil); status != http.StatusForbidden || data.Load() != 1 {
		t.Fatal("finished URL could be reused", status, data.Load())
	}
	if status, _, body := redeem(issued[1].Signed, nil); status != http.StatusPartialContent || body != "02" {
		t.Fatal("second batch grant did not redeem", status, body)
	}
	waitForDownloadEvent(t, fixture.finished)
	for i := 2; i < partCount; i++ {
		signed := issue(partRequest(int32(i+1)), http.StatusOK, result.PartProofs[i])
		if status, _, body := redeem(signed, nil); status != http.StatusPartialContent || body != fmt.Sprintf("%02d", i+1) {
			t.Fatal("part response differs from the plan", status, body)
		}
		waitForDownloadEvent(t, fixture.finished)
	}
	if metadata.Load() != 1 || heads.Load() != 0 || data.Load() != partCount {
		t.Fatal("provider request count differs from the plan", metadata.Load(), heads.Load(), data.Load())
	}

	holdDisconnected.Store(true)
	abandoned := issue(partRequest(1), http.StatusOK, result.PartProofs[0])
	fetchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	abandonedRead := startPlannedDownload(t, fetchCtx, client, abandoned)
	waitForDownloadEvent(t, disconnectEntered)
	cancel()
	select {
	case got := <-abandonedRead:
		if got.err == nil {
			t.Fatal("canceled read completed", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("canceled read did not unwind")
	}
	waitForDownloadEvent(t, fixture.finished)
	holdDisconnected.Store(false)

	last := issue(partRequest(partCount), http.StatusOK, result.PartProofs[partCount-1])
	overwritten.Store(true)
	if status, _, body := redeem(last, nil); status != http.StatusPreconditionFailed || body == "40" {
		t.Fatal("stale plan returned bytes after an overwrite", status, body)
	}
	plan(api.ObjectDownloadPlanRequest{Key: key, IfMatch: etag}, http.StatusPreconditionFailed)
	waitForDownloadEvent(t, fixture.finished)
	overwritten.Store(false)

	resume := partRequest(2)
	resume.ChecksumMode = ""
	for _, interval := range []api.ObjectDownloadPartResumeRange{
		{Start: 2, End: 3}, // includes the whole part
		{Start: 3, End: 4}, // crosses into the next part
		{Start: 5, End: 5}, // selects a different part
	} {
		resume.PartResumeRange = &interval
		issue(resume, http.StatusBadRequest, result.PartProofs[1])
	}
	resume.PartResumeRange = &api.ObjectDownloadPartResumeRange{Start: 3, End: 3}
	issue(resume, http.StatusBadRequest)
	issue(resume, http.StatusBadRequest, result.PartProofs[0])
	signed := issue(resume, http.StatusOK, result.PartProofs[1])
	before := data.Load()
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Range") },
		func(r *http.Request) { r.Header.Set("Range", "bytes=2-3") },
		func(r *http.Request) { r.Header.Set("If-Range", etag) },
		func(r *http.Request) { r.URL.RawQuery += "&partNumber=2" },
	} {
		if status, _, _ := redeem(signed, mutate); status != http.StatusForbidden || data.Load() != before {
			t.Fatal("altered suffix capability reached the provider", status, data.Load())
		}
	}
	if status, header, body := redeem(signed, nil); status != http.StatusPartialContent ||
		header.Get("Content-Range") != "bytes 3-3/80" || body != "2" {
		t.Fatal("valid suffix did not redeem", status, header, body)
	}
	waitForDownloadEvent(t, fixture.finished)
	if status, _, _ := redeem(signed, nil); status != http.StatusForbidden || data.Load() != before+1 {
		t.Fatal("a suffix capability was reusable", status)
	}
	wrongSuffix.Store(true)
	signed = issue(resume, http.StatusOK, result.PartProofs[1])
	if status, _, body := redeem(signed, nil); status != http.StatusBadGateway || body == "2" {
		t.Fatal("invalid upstream range returned object bytes", status, body)
	}
}

type downloadClaimFixtureStore struct {
	MemStore *state.MemStore
	finished chan struct{}
}

func (s *downloadClaimFixtureStore) FinishObjectURLDownload(ctx context.Context, id string) error {
	err := s.MemStore.FinishObjectURLDownload(ctx, id)
	if err == nil {
		s.finished <- struct{}{}
	}
	return err
}

type plannedDownloadResult struct {
	status int
	body   string
	err    error
}

func startPlannedDownload(t *testing.T, ctx context.Context, client *http.Client, signed api.ObjectSignedRequest) <-chan plannedDownloadResult {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, signed.Method, signed.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range signed.Headers {
		req.Header.Set(name, value)
	}
	done := make(chan plannedDownloadResult, 1)
	go func() {
		res, err := client.Do(req)
		if err != nil {
			done <- plannedDownloadResult{err: err}
			return
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		done <- plannedDownloadResult{status: res.StatusCode, body: string(body), err: err}
	}()
	return done
}

func waitForDownloadEvent(t *testing.T, event <-chan struct{}) {
	t.Helper()
	select {
	case <-event:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for download event")
	}
}

func TestObjectDownloadPartProofExpires(t *testing.T) {
	now := time.Unix(1000, 0)
	key := []byte("fixture-key")
	bucket := state.ObjectBucket{ID: "bucket", AccountID: "account", PhysicalName: "physical"}
	number := int32(1)
	request := objectstorage.SignRequest{Key: "object", PartNumber: &number, IfMatch: `"selected"`}
	claims := objectDownloadPartClaims{Expires: now.Unix(), Range: state.ObjectURLDownloadPart{SizeBytes: 5, ObjectSizeBytes: 5, PartsCount: 1}}
	proof := sealObjectDownloadPartProof(key, bucket, request, "", claims)
	if _, err := verifyObjectDownloadPartProof(key, bucket, request, "", proof, now); !errors.Is(err, errObjectDownloadPlanExpired) {
		t.Fatal("expired proof accepted", err)
	}
	if _, err := verifyObjectDownloadPartProof([]byte("another-host"), bucket, request, "", proof, now.Add(-time.Second)); !errors.Is(err, errObjectDownloadPlanUnavailable) {
		t.Fatal("proof accepted with a different host key", err)
	}
	request.IfMatch = `"other"`
	if _, err := verifyObjectDownloadPartProof(key, bucket, request, "", proof, now.Add(-time.Second)); !errors.Is(err, objectstorage.ErrInvalid) {
		t.Fatal("proof accepted for a different ETag", err)
	}
}

func TestObjectDownloadPlanFallsBackForInheritedBranchObject(t *testing.T) {
	const key, tag = "inherited.bin", `"same-revision"`
	payload := strings.Repeat("b", int(api.MinMultipartPartBytes)+1)
	var attributes, parentReads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/branch-physical/" + key, "/parent-physical/missing.bin":
			if r.URL.Query().Has("attributes") {
				attributes.Add(1)
			}
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code><Message>Not local</Message></Error>")
		case "/parent-physical/" + key:
			if r.Method != http.MethodGet || r.Header.Get("If-Match") != tag {
				t.Errorf("unpinned provider read: %s %s", r.Method, r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			parentReads.Add(1)
			w.Header().Set("ETag", tag)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			digest := sha256.Sum256([]byte(payload))
			w.Header().Set("X-Amz-Checksum-Type", "FULL_OBJECT")
			w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(digest[:]))
			_, _ = io.WriteString(w, payload)
		default:
			t.Errorf("unexpected provider request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer upstream.Close()
	ctx := t.Context()
	store := state.NewMemStore()
	config := receiptRecoveryBackend(upstream.URL, false)
	config.VerifiedDownloadSHA256, config.VerifiedMultipartDownloadSHA256 = true, true
	registry := receiptRecoveryRegistry(t, api.ObjectStoragePolicy{
		MaxAccountBytes: 64 << 20, MaxBucketBytes: 64 << 20, MaxAccountKeys: 100, MaxMonthlyCostMillicents: 100,
		MaxMonthlyRequests: 1000, MaxMonthlyEgressBytes: 64 << 20, MaxMonthlyAuthorizations: 1000, MaxReportAgeSeconds: 3600,
	}, config)
	registry.SignedPartDownloadsEnabled = true
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	account, err := store.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "branch-pull-fixture", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	source := receiptRecoveryBucket(t, store, backend, account.ID, app.ID, "parent", "parent-physical")
	branch := receiptRecoveryBucket(t, store, backend, account.ID, app.ID, "branch", "branch-physical")
	if _, err := store.PutObjectBucketOverlay(ctx, state.ObjectBucketOverlay{
		BucketID: branch.ID, AccountID: account.ID, SourceBucketID: source.ID, SourceAppID: app.ID,
		Consistency: state.ObjectBucketOverlayLiveParent, AsOf: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	var timeShift atomic.Int64
	issue, redeem, plan, _, _ := newSignedDownloadFixture(t, store, registry, branch, &timeShift)
	signed := issue(api.ObjectSignRequest{
		Method: http.MethodGet, Key: key, IfMatch: tag, ChecksumMode: "ENABLED", ExpiresIn: 60,
	}, http.StatusOK)
	status, headers, body := redeem(signed, nil)
	if status != http.StatusOK || body != payload || headers.Get("ETag") != tag || parentReads.Load() != 1 {
		t.Fatalf("fixture did not exercise an inherited pinned read: HTTP %d, bytes %d, ETag %q, parent reads %d", status, len(body), headers.Get("ETag"), parentReads.Load())
	}
	plan(api.ObjectDownloadPlanRequest{Key: key, IfMatch: tag}, http.StatusNotImplemented)
	_, _, parentPlan, _, _ := newSignedDownloadFixture(t, store, registry, source, &timeShift)
	parentPlan(api.ObjectDownloadPlanRequest{Key: "missing.bin", IfMatch: tag}, http.StatusNotFound)
	if attributes.Load() != 2 {
		t.Fatalf("expected both plans to check native object attributes, got %d", attributes.Load())
	}
}
