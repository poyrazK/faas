package secretd_test

// adr: 20261117190000

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storagegrant"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

const (
	depA     = "0b8f5a8e-7c1e-4f3a-9d2b-1a2b3c4d5e6f" // a deployment of app-a (owned by owner-node)
	depB     = "1b8f5a8e-7c1e-4f3a-9d2b-1a2b3c4d5e6f" // a deployment of app-b (owned by other-node)
	acctS    = "11111111-2222-4333-8444-555555555555"
	jobJ     = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	captureC = "c0ffee00-0000-4000-8000-000000000001"
)

type fakeStorageStore struct {
	deployments map[string]string
	runsApp     map[[2]string]bool   // {app, node id}
	builds      map[[2]string]bool   // {deployment, node name}
	sandboxes   map[[2]string]bool   // {account, node id}
	volumes     map[[2]string]bool   // {account, node id}: may write its volumes
	jobs        map[[2]string]bool   // {job, node id}
	templates   map[[2]string]bool   // {app, node id}
	pinned      map[[2]string]string // {rootfs, node id} to account
	acctImages  map[[2]string]bool   // {app, node name}: prepares an image in app's account
	sharedBuild map[[2]string]bool   // {shared image, node name}: is building it
	profiles    map[[3]string]bool   // {account, profile, node id} to whether it may save
	agentRuns   map[[2]string]bool   // {account, node id}
	agentImages map[[2]string]bool   // {app, node id}
	contexts    map[[2]string]bool   // {account, node name}: builds one of its contexts
	setups      map[[2]string]bool   // {account, node name}: builds one of its agent setups
	records     []secretd.StorageGrantRecord
	failRecord  bool
}

func (f *fakeStorageStore) DeploymentApp(_ context.Context, id string) (string, error) {
	if app, ok := f.deployments[id]; ok {
		return app, nil
	}
	return "", secretd.ErrUnknownDeployment
}
func (f *fakeStorageStore) NodeRunsApp(_ context.Context, app, node string) (bool, error) {
	return f.runsApp[[2]string{app, node}], nil
}
func (f *fakeStorageStore) NodeBuildsDeployment(_ context.Context, dep, name string, _ time.Time) (bool, error) {
	return f.builds[[2]string{dep, name}], nil
}
func (f *fakeStorageStore) NodeRunsSandboxOf(_ context.Context, account, node string) (bool, error) {
	return f.sandboxes[[2]string{account, node}], nil
}
func (f *fakeStorageStore) NodeWritesSandboxVolumeOf(_ context.Context, account, node string) (bool, error) {
	return f.volumes[[2]string{account, node}], nil
}
func (f *fakeStorageStore) NodeHoldsBrowserProfile(_ context.Context, account, profile, node string, write bool) (bool, error) {
	saves, holds := f.profiles[[3]string{account, profile, node}]
	return holds && (saves || !write), nil
}
func (f *fakeStorageStore) NodeRunsAgentRunOf(_ context.Context, account, node string) (bool, error) {
	return f.agentRuns[[2]string{account, node}], nil
}
func (f *fakeStorageStore) NodeRunsAgentImageOf(_ context.Context, app, node string) (bool, error) {
	return f.agentImages[[2]string{app, node}], nil
}
func (f *fakeStorageStore) NodeBuildsAgentContextOf(_ context.Context, account, name string) (bool, error) {
	return f.contexts[[2]string{account, name}], nil
}
func (f *fakeStorageStore) NodeBuildsAgentSetupOf(_ context.Context, account, name string) (bool, error) {
	return f.setups[[2]string{account, name}], nil
}
func (f *fakeStorageStore) NodeRunsSandboxTemplateOf(_ context.Context, app, node string) (bool, error) {
	return f.templates[[2]string{app, node}], nil
}
func (f *fakeStorageStore) NodePreparesAccountImage(_ context.Context, app, name string, _ time.Time) (bool, error) {
	return f.acctImages[[2]string{app, name}], nil
}
func (f *fakeStorageStore) SandboxTemplateBootOwner(_ context.Context, key, node string) (string, error) {
	return f.pinned[[2]string{key, node}], nil
}
func (f *fakeStorageStore) NodeRunsJob(_ context.Context, job, node, sandboxBootKey string) (bool, error) {
	return f.jobs[[2]string{job, node}] || (sandboxBootKey != "" && f.pinned[[2]string{sandboxBootKey, node}] != ""), nil
}
func (f *fakeStorageStore) NodeBuildsSharedImage(_ context.Context, id, name string) (bool, error) {
	return f.sharedBuild[[2]string{id, name}], nil
}
func (f *fakeStorageStore) RecordStorageGrant(_ context.Context, r secretd.StorageGrantRecord) error {
	if f.failRecord {
		return errors.New("db down")
	}
	f.records = append(f.records, r)
	return nil
}

type fakeSigner struct{ signed []storagegrant.Request }

func (s *fakeSigner) Sign(_ context.Context, r storagegrant.Request, expires time.Time) (storagegrant.Grant, error) {
	if r.Op == storagegrant.OpReplace && r.Key == "layers/"+depA+".ext4" {
		return storagegrant.Grant{}, storagegrant.ErrUnsupported
	}
	s.signed = append(s.signed, r)
	return storagegrant.Grant{Method: "GET", URL: "https://store.test/" + r.Key, Expires: expires}, nil
}

func storageFixture(t *testing.T) (*fixture, *fakeStorageStore, *fakeSigner) {
	t.Helper()
	f := newFixture(t, 0)
	st := &fakeStorageStore{
		deployments: map[string]string{depA: "app-a", depB: "app-b"},
		runsApp:     map[[2]string]bool{}, builds: map[[2]string]bool{},
		sandboxes: map[[2]string]bool{}, jobs: map[[2]string]bool{}, templates: map[[2]string]bool{},
	}
	sig := &fakeSigner{}
	f.server.WithStorageGrants(st, sig)
	return f, st, sig
}

func grant(f *fixture, objs ...*secretdpb.StorageObjectRequest) (*secretdpb.GrantStorageObjectsResponse, codes.Code) {
	resp, err := f.server.GrantStorageObjects(f.ctx, &secretdpb.GrantStorageObjectsRequest{Objects: objs})
	return resp, status.Code(err)
}

func get(key string) *secretdpb.StorageObjectRequest {
	return &secretdpb.StorageObjectRequest{Key: key, Op: "get"}
}

func create(key string) *secretdpb.StorageObjectRequest {
	return &secretdpb.StorageObjectRequest{Key: key, Op: "create"}
}

func TestGrantStorageObjects_PlacementDecides(t *testing.T) {
	snapA := "snap/" + depA + "/captures/" + captureC + "/v2/mem"
	snapB := "snap/" + depB + "/captures/" + captureC + "/v2/mem"
	for name, tc := range map[string]struct {
		caller string
		setup  func(*fakeStorageStore, *fixture)
		objs   []*secretdpb.StorageObjectRequest
		want   codes.Code
	}{
		"owner reads and writes its app":    {caller: "owner-node", objs: []*secretdpb.StorageObjectRequest{get(snapA), create(snapA)}, want: codes.OK},
		"owner reads another app":           {caller: "owner-node", objs: []*secretdpb.StorageObjectRequest{get(snapB)}, want: codes.PermissionDenied},
		"one foreign key refuses the batch": {caller: "owner-node", objs: []*secretdpb.StorageObjectRequest{get(snapA), get(snapB)}, want: codes.PermissionDenied},
		"granted peer": {caller: "peer-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.grants[grantKey{"app-a", "n-peer"}] = f.now.Add(time.Hour)
		}, objs: []*secretdpb.StorageObjectRequest{get(snapA)}, want: codes.OK},
		"node with a live instance": {caller: "peer-node", setup: func(s *fakeStorageStore, _ *fixture) { s.runsApp[[2]string{"app-a", "n-peer"}] = true }, objs: []*secretdpb.StorageObjectRequest{get(snapA)}, want: codes.OK},
		"node preparing the image": {caller: "peer-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.preparing = map[[2]string]bool{{"app-a", "peer-node"}: true}
		}, objs: []*secretdpb.StorageObjectRequest{create("apps/shop/" + depA + ".ext4")}, want: codes.OK},
		"node building the deployment":    {caller: "peer-node", setup: func(s *fakeStorageStore, _ *fixture) { s.builds[[2]string{depA, "peer-node"}] = true }, objs: []*secretdpb.StorageObjectRequest{create("layers/" + depA + ".ext4")}, want: codes.OK},
		"unknown deployment":              {caller: "owner-node", objs: []*secretdpb.StorageObjectRequest{get("layers/22222222-2222-4222-8222-222222222222.ext4")}, want: codes.PermissionDenied},
		"platform read anywhere":          {caller: "other-node", objs: []*secretdpb.StorageObjectRequest{get("base/base-amd64.ext4"), get("kernel/1.12.0")}, want: codes.OK},
		"platform create anywhere":        {caller: "other-node", objs: []*secretdpb.StorageObjectRequest{create("base/base-amd64.ext4"), create("sigs/base/base-amd64.ext4.sig"), create("scans/base-amd64.ext4.scan.json")}, want: codes.OK},
		"platform conditioned replace":    {caller: "other-node", objs: []*secretdpb.StorageObjectRequest{{Key: "base/base-amd64.ext4", Op: "replace", Generation: 3}, {Key: "scans/base-amd64.ext4.scan.json", Op: "replace", Etag: `"e"`}}, want: codes.OK},
		"platform conditioned complete":   {caller: "other-node", objs: []*secretdpb.StorageObjectRequest{{Key: "base/base-amd64.ext4", Op: "complete_multipart", UploadId: "u", Etag: `"e"`}}, want: codes.OK},
		"platform unconditioned replace":  {caller: "owner-node", objs: []*secretdpb.StorageObjectRequest{{Key: "base/base-amd64.ext4", Op: "replace"}}, want: codes.InvalidArgument},
		"layer signature follows its app": {caller: "owner-node", objs: []*secretdpb.StorageObjectRequest{create("sigs/layers/" + depA + ".ext4.sig")}, want: codes.OK},
		"another app's signature":         {caller: "owner-node", objs: []*secretdpb.StorageObjectRequest{get("sigs/layers/" + depB + ".ext4.sig")}, want: codes.PermissionDenied},
		"builder creates its sbom": {caller: "peer-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.builds = map[string]secretd.BuildRun{jobJ: {AppID: "app-a", Running: false, StartedAt: f.now, Node: "peer-node"}}
		}, objs: []*secretdpb.StorageObjectRequest{create("sboms/" + jobJ + ".cdx.json")}, want: codes.OK},
		"another node's sbom": {caller: "other-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.builds = map[string]secretd.BuildRun{jobJ: {AppID: "app-a", Running: true, StartedAt: f.now, Node: "peer-node"}}
		}, objs: []*secretdpb.StorageObjectRequest{create("sboms/" + jobJ + ".cdx.json")}, want: codes.PermissionDenied},
		"image preparer writes the deployment's sbom": {caller: "other-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.builds = map[string]secretd.BuildRun{jobJ: {AppID: "app-a", StartedAt: f.now, Node: "peer-node"}}
			f.store.preparing = map[[2]string]bool{{"app-a", "other-node"}: true}
		}, objs: []*secretdpb.StorageObjectRequest{create("sboms/" + jobJ + ".cdx.json")}, want: codes.OK},
		"account image preparer cannot write": {caller: "other-node", setup: func(s *fakeStorageStore, f *fixture) {
			f.store.builds = map[string]secretd.BuildRun{jobJ: {AppID: "app-a", StartedAt: f.now, Node: "peer-node"}}
			s.acctImages = map[[2]string]bool{{"app-a", "other-node"}: true}
		}, objs: []*secretdpb.StorageObjectRequest{create("sboms/" + jobJ + ".cdx.json")}, want: codes.PermissionDenied},
		"account image preparer reads a reused layer's sbom": {caller: "other-node", setup: func(s *fakeStorageStore, f *fixture) {
			f.store.builds = map[string]secretd.BuildRun{jobJ: {AppID: "app-a", StartedAt: f.now.Add(-48 * time.Hour), Node: "peer-node"}}
			s.acctImages = map[[2]string]bool{{"app-a", "other-node"}: true}
		}, objs: []*secretdpb.StorageObjectRequest{get("sboms/" + jobJ + ".cdx.json")}, want: codes.OK},
		"no preparation reads no sbom": {caller: "other-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.builds = map[string]secretd.BuildRun{jobJ: {AppID: "app-a", StartedAt: f.now, Node: "peer-node"}}
		}, objs: []*secretdpb.StorageObjectRequest{get("sboms/" + jobJ + ".cdx.json")}, want: codes.PermissionDenied},
		"sbom never replaced": {caller: "peer-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.builds = map[string]secretd.BuildRun{jobJ: {AppID: "app-a", Running: true, StartedAt: f.now, Node: "peer-node"}}
		}, objs: []*secretdpb.StorageObjectRequest{{Key: "sboms/" + jobJ + ".cdx.json", Op: "replace", Generation: 2}}, want: codes.PermissionDenied},
		"sandbox session of the account": {caller: "peer-node", setup: func(s *fakeStorageStore, _ *fixture) { s.sandboxes[[2]string{acctS, "n-peer"}] = true }, objs: []*secretdpb.StorageObjectRequest{get("snap/sandbox-template-" + acctS + "/captures/" + captureC + "/v2/mem")}, want: codes.OK},
		"no sandbox session":             {caller: "peer-node", objs: []*secretdpb.StorageObjectRequest{get("snap/sandbox-template-" + acctS + "/captures/" + captureC + "/v2/mem")}, want: codes.PermissionDenied},
		"job lease holder": {caller: "peer-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.jobLeases = map[string]fakeJobLease{jobJ: {owner: "peer-node/claim", until: f.now.Add(time.Minute)}}
		}, objs: []*secretdpb.StorageObjectRequest{create("jobs/" + jobJ + ".ext4")}, want: codes.OK},
		"expired job lease": {caller: "peer-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.jobLeases = map[string]fakeJobLease{jobJ: {owner: "peer-node/claim", until: f.now.Add(-time.Minute)}}
		}, objs: []*secretdpb.StorageObjectRequest{get("jobs/" + jobJ + ".ext4")}, want: codes.PermissionDenied},
		"builder reads its source": {caller: "peer-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.builds = map[string]secretd.BuildRun{jobJ: {AppID: "app-a", Running: true, StartedAt: f.now, Node: "peer-node"}}
		}, objs: []*secretdpb.StorageObjectRequest{get("sources/" + jobJ + ".tar.gz")}, want: codes.OK},
		"another node's build source": {caller: "other-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.builds = map[string]secretd.BuildRun{jobJ: {AppID: "app-a", Running: true, StartedAt: f.now, Node: "peer-node"}}
		}, objs: []*secretdpb.StorageObjectRequest{get("sources/" + jobJ + ".tar.gz")}, want: codes.PermissionDenied},
		"no node writes sources": {caller: "peer-node", setup: func(_ *fakeStorageStore, f *fixture) {
			f.store.builds = map[string]secretd.BuildRun{jobJ: {AppID: "app-a", Running: true, StartedAt: f.now, Node: "peer-node"}}
		}, objs: []*secretdpb.StorageObjectRequest{create("sources/" + jobJ + ".tar.gz")}, want: codes.PermissionDenied},
		"session reads its template layer":    {caller: "peer-node", setup: func(s *fakeStorageStore, _ *fixture) { s.templates[[2]string{"app-a", "n-peer"}] = true }, objs: []*secretdpb.StorageObjectRequest{get("apps/tpl/" + depA + ".ext4")}, want: codes.OK},
		"session cannot write the template":   {caller: "peer-node", setup: func(s *fakeStorageStore, _ *fixture) { s.templates[[2]string{"app-a", "n-peer"}] = true }, objs: []*secretdpb.StorageObjectRequest{create("apps/tpl/" + depA + ".ext4")}, want: codes.PermissionDenied},
		"job task on the node":                {caller: "peer-node", setup: func(s *fakeStorageStore, _ *fixture) { s.jobs[[2]string{jobJ, "n-peer"}] = true }, objs: []*secretdpb.StorageObjectRequest{get("jobs/" + jobJ + ".ext4")}, want: codes.OK},
		"unknown key class":                   {caller: "owner-node", objs: []*secretdpb.StorageObjectRequest{get("sbom/x.json")}, want: codes.InvalidArgument},
		"delete is not an operation":          {caller: "owner-node", objs: []*secretdpb.StorageObjectRequest{{Key: snapA, Op: "delete"}}, want: codes.InvalidArgument},
		"unknown node":                        {caller: "stranger", objs: []*secretdpb.StorageObjectRequest{get("base/base-amd64.ext4")}, want: codes.PermissionDenied},
		"unsupported condition on this store": {caller: "owner-node", objs: []*secretdpb.StorageObjectRequest{{Key: "layers/" + depA + ".ext4", Op: "replace", Generation: 3}}, want: codes.FailedPrecondition},
	} {
		t.Run(name, func(t *testing.T) {
			f, st, _ := storageFixture(t)
			f.caller = tc.caller
			if tc.setup != nil {
				tc.setup(st, f)
			}
			resp, code := grant(f, tc.objs...)
			if code != tc.want {
				t.Fatalf("code = %v, want %v", code, tc.want)
			}
			if code == codes.OK && len(resp.GetGrants()) != len(tc.objs) {
				t.Fatalf("got %d grants for %d objects", len(resp.GetGrants()), len(tc.objs))
			}
			if code == codes.PermissionDenied && len(st.records) != 0 {
				t.Fatalf("a refused request was audited: %+v", st.records)
			}
		})
	}
}

// Grants come back in request order, expire after the TTL, and each tenant
// subject is audited once per access before anything is signed.
func TestGrantStorageObjects_AuditAndOrder(t *testing.T) {
	f, st, sig := storageFixture(t)
	mem := "snap/" + depA + "/captures/" + captureC + "/v2/mem"
	vmstate := "snap/" + depA + "/captures/" + captureC + "/v2/vmstate"
	resp, code := grant(f, get("base/base-amd64.ext4"), get(mem), get(vmstate), create(mem+".age"))
	if code != codes.OK {
		t.Fatalf("code = %v", code)
	}
	for i, want := range []string{"base/base-amd64.ext4", mem, vmstate, mem + ".age"} {
		if resp.GetGrants()[i].GetKey() != want || resp.GetGrants()[i].GetUrl() != "https://store.test/"+want {
			t.Errorf("grant %d = %+v, want %s", i, resp.GetGrants()[i], want)
		}
	}
	if got := resp.GetGrants()[0].GetExpiresAt(); got != f.now.Add(storagegrant.TTL).UTC().Format(time.RFC3339) {
		t.Errorf("expires_at = %s", got)
	}
	want := []secretd.StorageGrantRecord{
		{NodeID: "n-owner", Class: "deployment", SubjectID: depA, AppID: "app-a", Access: "read", Objects: 2},
		{NodeID: "n-owner", Class: "deployment", SubjectID: depA, AppID: "app-a", Access: "write", Objects: 1},
	}
	if len(st.records) != len(want) {
		t.Fatalf("records = %+v, want %+v", st.records, want)
	}
	for i := range want {
		if st.records[i] != want[i] {
			t.Errorf("record %d = %+v, want %+v", i, st.records[i], want[i])
		}
	}
	if len(sig.signed) != 4 {
		t.Fatalf("signed %d", len(sig.signed))
	}

	st.failRecord = true
	sig.signed = nil
	if _, code := grant(f, get(mem)); code != codes.Unavailable || len(sig.signed) != 0 {
		t.Fatalf("unrecordable grant: code %v, signed %d; want Unavailable and nothing signed", code, len(sig.signed))
	}
}

// Every account may boot a shared image, so any node reads it, but only the
// node building it creates it and nobody replaces it (ADR-20261225133000).
func TestGrantStorageObjects_SharedImage(t *testing.T) {
	key := "jobs/shared-" + jobJ + ".ext4"
	sig := "sigs/" + key + ".sig"
	build := func(st *fakeStorageStore) { st.sharedBuild = map[[2]string]bool{{jobJ, "peer-node"}: true} }
	written := []secretd.StorageGrantRecord{{NodeID: "n-peer", Class: "platform", SubjectID: jobJ, Access: "write", Objects: 2}}
	for name, tc := range map[string]struct {
		caller string
		objs   []*secretdpb.StorageObjectRequest
		want   codes.Code
		audit  []secretd.StorageGrantRecord
	}{
		"any node reads":            {"other-node", []*secretdpb.StorageObjectRequest{get(key), get(sig)}, codes.OK, nil},
		"the builder creates":       {"peer-node", []*secretdpb.StorageObjectRequest{create(key), create(sig)}, codes.OK, written},
		"another node cannot":       {"other-node", []*secretdpb.StorageObjectRequest{create(key)}, codes.PermissionDenied, nil},
		"the builder can't replace": {"peer-node", []*secretdpb.StorageObjectRequest{{Key: key, Op: "replace", Etag: `"e"`}}, codes.PermissionDenied, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f, st, _ := storageFixture(t)
			build(st)
			f.caller = tc.caller
			if _, code := grant(f, tc.objs...); code != tc.want {
				t.Fatalf("code = %v, want %v", code, tc.want)
			}
			if !slices.Equal(st.records, tc.audit) {
				t.Fatalf("audit = %+v, want %+v", st.records, tc.audit)
			}
		})
	}
}

// Platform reads stay out of the audit; platform creates and conditioned
// replaces are recorded under the nil subject (ADR-20261117190000
// amendment 1).
func TestGrantStorageObjects_PlatformWritesAudited(t *testing.T) {
	f, st, _ := storageFixture(t)
	if _, code := grant(f, get("base/base-amd64.ext4"), create("base/new-amd64.ext4"), create("scans/new-amd64.ext4.scan.json"),
		&secretdpb.StorageObjectRequest{Key: "base/base-amd64.ext4", Op: "replace", Etag: `"e"`}); code != codes.OK {
		t.Fatalf("code = %v", code)
	}
	want := secretd.StorageGrantRecord{NodeID: "n-owner", Class: "platform", SubjectID: "00000000-0000-0000-0000-000000000000", Access: "write", Objects: 3}
	if len(st.records) != 1 || st.records[0] != want {
		t.Fatalf("records = %+v, want [%+v]", st.records, want)
	}
}

func TestGrantStorageObjects_OffAndBounds(t *testing.T) {
	f := newFixture(t, 0)
	if _, err := f.server.GrantStorageObjects(f.ctx, &secretdpb.GrantStorageObjectsRequest{Objects: []*secretdpb.StorageObjectRequest{get("base/x")}}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("without storage grants: %v", err)
	}
	f, _, _ = storageFixture(t)
	if _, code := grant(f); code != codes.InvalidArgument {
		t.Fatalf("empty: %v", code)
	}
	many := make([]*secretdpb.StorageObjectRequest, storagegrant.MaxKeysPerRequest+1)
	for i := range many {
		many[i] = get("base/base-amd64.ext4")
	}
	if _, code := grant(f, many...); code != codes.InvalidArgument {
		t.Fatalf("too many: %v", code)
	}
}

func TestGrantStorageObjects_PinnedTemplateLayer(t *testing.T) {
	f, st, _ := storageFixture(t)
	f.caller = "peer-node"
	rootfs := "apps/sbt-0123456789ab/" + depA + ".ext4"
	delete(st.deployments, depA)
	st.pinned = map[[2]string]string{{rootfs, "n-peer"}: acctS}
	if _, code := grant(f, get(rootfs), get("sigs/"+rootfs+".sig")); code != codes.OK {
		t.Fatalf("read pinned rootfs and signature after deployment purge = %v", code)
	}
	if _, code := grant(f, create(rootfs)); code != codes.PermissionDenied {
		t.Fatalf("write pinned rootfs = %v", code)
	}
}

func TestGrantStorageObjects_PinnedRegistryLayer(t *testing.T) {
	f, st, sig := storageFixture(t)
	f.caller = "peer-node"
	rootfs := storagekey.JobLayerAttempt(jobJ, depA)
	st.pinned = map[[2]string]string{{rootfs, "n-peer"}: acctS}
	if _, code := grant(f, get(rootfs), get("sigs/"+rootfs+".sig")); code != codes.OK {
		t.Fatalf("read pinned rootfs and signature = %v", code)
	}
	for _, objects := range [][]*secretdpb.StorageObjectRequest{
		{create(rootfs)},
		{get(rootfs), get(storagekey.JobLayerAttempt(jobJ, depB))},
	} {
		if _, code := grant(f, objects...); code != codes.PermissionDenied {
			t.Fatalf("grant outside pinned read scope = %v", code)
		}
	}
	if len(sig.signed) != 2 {
		t.Fatalf("signed %d objects, want only the rootfs and signature", len(sig.signed))
	}
}

// adr: 20261117190000 amendment 3 — a node that runs a session of an account,
// or was picked to write its volumes, reads and creates the volumes' objects;
// it replaces none, and only reads uploads and fences.
func TestGrantStorageObjects_SandboxVolumes(t *testing.T) {
	chunk := volbackup.ChunkKey(acctS, strings.Repeat("ab", 32))
	manifest := volbackup.ManifestKey(acctS, depA, jobJ)
	upload := volbackup.UploadKey(acctS, jobJ)
	fence := "sandbox-volumes/" + acctS + "/gc/fence-123"
	at := map[[2]string]bool{{acctS, "n-peer"}: true}
	for name, tc := range map[string]struct {
		sandboxes, volumes map[[2]string]bool
		caller             string
		obj                *secretdpb.StorageObjectRequest
		want               codes.Code
	}{
		"session reads a chunk":           {sandboxes: at, obj: get(chunk), want: codes.OK},
		"session creates a chunk":         {sandboxes: at, obj: create(chunk), want: codes.OK},
		"session creates a manifest":      {sandboxes: at, obj: create(manifest), want: codes.OK},
		"session reads a fence":           {sandboxes: at, obj: get(fence), want: codes.OK},
		"writer reads an upload":          {volumes: at, obj: get(upload), want: codes.OK},
		"writer creates a manifest":       {volumes: at, obj: create(manifest), want: codes.OK},
		"nobody replaces a manifest":      {sandboxes: at, volumes: at, obj: &secretdpb.StorageObjectRequest{Key: manifest, Op: "replace", Generation: 2}, want: codes.PermissionDenied},
		"nobody writes an upload":         {sandboxes: at, volumes: at, obj: create(upload), want: codes.PermissionDenied},
		"nobody writes a fence":           {sandboxes: at, volumes: at, obj: create(fence), want: codes.PermissionDenied},
		"another node":                    {sandboxes: at, volumes: at, caller: "other-node", obj: get(chunk), want: codes.PermissionDenied},
		"neither a session nor a write":   {obj: get(manifest), want: codes.PermissionDenied},
		"a write reads no pause captures": {volumes: at, obj: get("snap/sandbox-session-" + acctS + "/captures/" + captureC + "/v2/mem"), want: codes.PermissionDenied},
		"a session reads its captures":    {sandboxes: at, obj: get("snap/sandbox-session-" + acctS + "/captures/" + captureC + "/v2/mem"), want: codes.OK},
	} {
		t.Run(name, func(t *testing.T) {
			f, st, _ := storageFixture(t)
			st.sandboxes, st.volumes = tc.sandboxes, tc.volumes
			if f.caller = "peer-node"; tc.caller != "" {
				f.caller = tc.caller
			}
			if _, code := grant(f, tc.obj); code != tc.want {
				t.Fatalf("code = %v, want %v", code, tc.want)
			}
			if tc.want == codes.OK && (len(st.records) != 1 || st.records[0].Class != "sandbox_account" || st.records[0].SubjectID != acctS) {
				t.Fatalf("audited as %+v", st.records)
			}
		})
	}
}

// Profiles, kept workspaces, recordings, agent files and agent contexts
// (ADR-20261117190000 amendment 4).
func TestGrantStorageObjects_AgentFiles(t *testing.T) {
	const profile, id = depA, depB
	sum := strings.Repeat("ab", 32)
	workspace := agents.SandboxSnapshotReservationKey(acctS, profile, id)
	artifact := "agent-artifacts/" + acctS + "/" + id
	segment := agents.BrowserRecordingSegmentKey(acctS, id, 1) + crashcrypt.Suffix
	save := agents.BrowserProfileSaveKey(acctS, profile, id) + crashcrypt.Suffix
	input := "agents/inputs/images/" + acctS + "/" + sum + ".img"
	image := "agent-contexts/" + acctS + "/images/src/" + sum + ".ext4"
	prepared := "agent-setups/" + acctS + "/" + sum + ".ext4"
	archive := "agent-contexts/" + acctS + "/archives/" + sum + ".tar.gz"
	replace := func(key string) *secretdpb.StorageObjectRequest {
		return &secretdpb.StorageObjectRequest{Key: key, Op: "replace", Generation: 2}
	}
	session := func(s *fakeStorageStore) { s.sandboxes[[2]string{acctS, "n-peer"}] = true }
	holds := func(saves bool) func(*fakeStorageStore) {
		return func(s *fakeStorageStore) { s.profiles = map[[3]string]bool{{acctS, profile, "n-peer"}: saves} }
	}
	runs := func(s *fakeStorageStore) { s.agentRuns = map[[2]string]bool{{acctS, "n-peer"}: true} }
	builds := func(s *fakeStorageStore) { s.contexts = map[[2]string]bool{{acctS, "peer-node"}: true} }
	prepares := func(s *fakeStorageStore) { s.setups = map[[2]string]bool{{acctS, "peer-node"}: true} }
	for name, tc := range map[string]struct {
		setup  func(*fakeStorageStore)
		caller string
		obj    *secretdpb.StorageObjectRequest
		want   codes.Code
	}{
		"run reads its setup":                 {setup: runs, obj: get(prepared), want: codes.OK},
		"run writes no setup":                 {setup: runs, obj: create(prepared), want: codes.PermissionDenied},
		"builder reads a setup's input":       {setup: prepares, obj: get(input), want: codes.OK},
		"builder writes no setup's input":     {setup: prepares, obj: create(input), want: codes.PermissionDenied},
		"builder publishes a setup":           {setup: prepares, obj: create(prepared), want: codes.OK},
		"a retried build replaces its setup":  {setup: prepares, obj: replace(prepared), want: codes.OK},
		"a context builder writes no setup":   {setup: builds, obj: create(prepared), want: codes.PermissionDenied},
		"another node builds no such setup":   {setup: prepares, caller: "other-node", obj: create(prepared), want: codes.PermissionDenied},
		"session keeps a workspace":           {setup: session, obj: create(workspace), want: codes.OK},
		"session restores a workspace":        {setup: session, obj: get(workspace), want: codes.OK},
		"nobody replaces a workspace":         {setup: session, obj: replace(workspace), want: codes.PermissionDenied},
		"workspace on another node":           {setup: session, caller: "other-node", obj: get(workspace), want: codes.PermissionDenied},
		"session saves an agent file":         {setup: session, obj: create(artifact), want: codes.OK},
		"nobody replaces an agent file":       {setup: session, obj: replace(artifact), want: codes.PermissionDenied},
		"agent file without a session":        {setup: runs, obj: get(artifact), want: codes.PermissionDenied},
		"session records":                     {setup: session, obj: create(segment), want: codes.OK},
		"a retried segment is replaced":       {setup: session, obj: replace(segment), want: codes.OK},
		"writer saves a profile":              {setup: holds(true), obj: create(save), want: codes.OK},
		"reader loads a profile":              {setup: holds(false), obj: get(save), want: codes.OK},
		"reader saves no profile":             {setup: holds(false), obj: create(save), want: codes.PermissionDenied},
		"nobody replaces a profile save":      {setup: holds(true), obj: replace(save), want: codes.PermissionDenied},
		"a session without the profile":       {setup: session, obj: get(save), want: codes.PermissionDenied},
		"profile on another node":             {setup: holds(true), caller: "other-node", obj: get(save), want: codes.PermissionDenied},
		"run reads its input":                 {setup: runs, obj: get(input), want: codes.OK},
		"no node writes a run's input":        {setup: runs, obj: create(input), want: codes.PermissionDenied},
		"input on another node":               {setup: runs, caller: "other-node", obj: get(input), want: codes.PermissionDenied},
		"a sandbox session reads no input":    {setup: session, obj: get(input), want: codes.PermissionDenied},
		"run reads its context":               {setup: runs, obj: get(image), want: codes.OK},
		"run writes no context":               {setup: runs, obj: create(image), want: codes.PermissionDenied},
		"run reads no context source":         {setup: runs, obj: get(archive), want: codes.PermissionDenied},
		"builder reads a context source":      {setup: builds, obj: get(archive), want: codes.OK},
		"no node writes a context source":     {setup: builds, obj: create(archive), want: codes.PermissionDenied},
		"builder publishes a context image":   {setup: builds, obj: create(image), want: codes.OK},
		"a retried build replaces its image":  {setup: builds, obj: replace(image), want: codes.OK},
		"another node builds no such context": {setup: builds, caller: "other-node", obj: create(image), want: codes.PermissionDenied},
	} {
		t.Run(name, func(t *testing.T) {
			f, st, _ := storageFixture(t)
			tc.setup(st)
			if f.caller = "peer-node"; tc.caller != "" {
				f.caller = tc.caller
			}
			if _, code := grant(f, tc.obj); code != tc.want {
				t.Fatalf("code = %v, want %v", code, tc.want)
			}
			if tc.want == codes.OK && (len(st.records) != 1 || st.records[0].Class != "sandbox_account" || st.records[0].SubjectID != acctS) {
				t.Fatalf("audited as %+v", st.records)
			}
		})
	}
}

// An agent run boots the image its agent's folder built.
func TestGrantStorageObjects_AgentImage(t *testing.T) {
	f, st, _ := storageFixture(t)
	st.agentImages = map[[2]string]bool{{"app-a", "n-peer"}: true}
	f.caller = "peer-node"
	key := "apps/agent/" + depA + ".ext4"
	for obj, want := range map[*secretdpb.StorageObjectRequest]codes.Code{
		get(key): codes.OK, get("sigs/" + key + ".sig"): codes.OK, create(key): codes.PermissionDenied,
	} {
		if _, code := grant(f, obj); code != want {
			t.Errorf("%s %s = %v, want %v", obj.GetOp(), obj.GetKey(), code, want)
		}
	}
	f.caller = "other-node"
	if _, code := grant(f, get(key)); code != codes.PermissionDenied {
		t.Errorf("another node = %v", code)
	}
}
