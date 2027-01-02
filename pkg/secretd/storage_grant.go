package secretd

// adr: 20261117190000 — compute reaches the shared store only through
// per-object signed grants.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc/codes"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/storagegrant"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// ErrUnknownDeployment is returned by StorageGrantStore.DeploymentApp.
var ErrUnknownDeployment = errors.New("secretd: no such deployment")

// StorageGrantStore is what GrantStorageObjects reads besides Store: where a
// key's owner is placed, and the audit it appends to.
type StorageGrantStore interface {
	// DeploymentApp returns the deployment's app, or ErrUnknownDeployment.
	DeploymentApp(ctx context.Context, deploymentID string) (string, error)
	// NodeRunsApp reports whether nodeID holds an instance of appID that is
	// not over.
	NodeRunsApp(ctx context.Context, appID, nodeID string) (bool, error)
	// NodeBuildsDeployment reports whether nodeName claimed a running build
	// of deploymentID started since since.
	NodeBuildsDeployment(ctx context.Context, deploymentID, nodeName string, since time.Time) (bool, error)
	// NodeRunsSandboxOf reports whether nodeID runs a live sandbox session
	// of accountID, or paused one within a day.
	NodeRunsSandboxOf(ctx context.Context, accountID, nodeID string) (bool, error)
	// NodeWritesSandboxVolumeOf reports whether nodeID may be writing files
	// into one of accountID's named volumes now, for no session.
	NodeWritesSandboxVolumeOf(ctx context.Context, accountID, nodeID string) (bool, error)
	// NodeHoldsBrowserProfile reports whether nodeID runs a live sandbox
	// session holding accountID's profile, and for a write whether that
	// session may save it.
	NodeHoldsBrowserProfile(ctx context.Context, accountID, profileID, nodeID string, write bool) (bool, error)
	// NodeRunsAgentRunOf reports whether nodeID runs a hosted agent run of
	// accountID.
	NodeRunsAgentRunOf(ctx context.Context, accountID, nodeID string) (bool, error)
	// NodeRunsAgentImageOf reports whether nodeID runs a hosted agent run on
	// the image appID builds.
	NodeRunsAgentImageOf(ctx context.Context, appID, nodeID string) (bool, error)
	// NodeBuildsAgentContextOf reports whether nodeName leases the image
	// build of one of accountID's agent context versions.
	NodeBuildsAgentContextOf(ctx context.Context, accountID, nodeName string) (bool, error)
	// NodeBuildsAgentSetupOf reports whether nodeName leases the build of one
	// of the account's agent setups.
	NodeBuildsAgentSetupOf(ctx context.Context, accountID, nodeName string) (bool, error)
	// NodeRunsSandboxTemplateOf reports whether nodeID runs a live sandbox
	// session using an unpinned template the app builds.
	NodeRunsSandboxTemplateOf(ctx context.Context, appID, nodeID string) (bool, error)
	// NodePreparesAccountImage reports whether nodeName holds an unfinished
	// image preparation, updated since since, of a deployment of any app in
	// appID's account.
	NodePreparesAccountImage(ctx context.Context, appID, nodeName string, since time.Time) (bool, error)
	// SandboxTemplateBootOwner returns the placed sandbox's account for a pinned rootfs.
	SandboxTemplateBootOwner(ctx context.Context, key, nodeID string) (string, error)
	// NodeRunsJob checks the job's task placement. A nonempty sandboxBootKey
	// also permits a read if the node has placement for that sandbox image.
	NodeRunsJob(ctx context.Context, jobID, nodeID, sandboxBootKey string) (bool, error)
	// NodeBuildsSharedImage reports whether nodeName reserved the shared
	// image and has not published it (ADR-20261225133000).
	NodeBuildsSharedImage(ctx context.Context, layerID, nodeName string) (bool, error)
	// RecordStorageGrant appends one audit row.
	RecordStorageGrant(ctx context.Context, r StorageGrantRecord) error
}

// StorageGrantRecord is one storage_grant_audit row: the objects of one
// subject one call granted for one access.
type StorageGrantRecord struct {
	NodeID    string
	Class     string
	SubjectID string
	AppID     string
	Access    string
	Objects   int
}

const (
	accessRead  = "read"
	accessWrite = "write"
)

// storageGrants is GrantStorageObjects' configuration; nil refuses it.
type storageGrants struct {
	store  StorageGrantStore
	signer storagegrant.Signer
}

// WithStorageGrants turns on GrantStorageObjects (ADR-20261117190000 slice
// 2): placements come from store, URLs are signed by signer with the
// control plane's store credentials.
func (s *Server) WithStorageGrants(store StorageGrantStore, signer storagegrant.Signer) *Server {
	if store != nil && signer != nil {
		s.storage = &storageGrants{store: store, signer: signer}
	}
	return s
}

// storageSubject groups a request's keys by owner and access.
type storageSubject struct {
	subject        storagegrant.Subject
	access         string
	sandboxBootKey string
}

// GrantStorageObjects implements secretdpb.SecretdServer.
func (s *Server) GrantStorageObjects(ctx context.Context, req *secretdpb.GrantStorageObjectsRequest) (*secretdpb.GrantStorageObjectsResponse, error) {
	if s.storage == nil {
		return nil, rpcErr(codes.FailedPrecondition, "secretd does not grant storage objects")
	}
	name, nodeID, err := s.caller(ctx, rpcGrantStorageObjects)
	if err != nil {
		return nil, err
	}
	objects := req.GetObjects()
	if len(objects) == 0 || len(objects) > storagegrant.MaxKeysPerRequest {
		return nil, rpcErr(codes.InvalidArgument, fmt.Sprintf("secretd needs 1 to %d objects", storagegrant.MaxKeysPerRequest))
	}
	requests := make([]storagegrant.Request, len(objects))
	counts := map[storageSubject]int{}
	var order []storageSubject
	for i, o := range objects {
		r := storagegrant.Request{Key: o.GetKey(), Op: storagegrant.Op(o.GetOp()), Generation: o.GetGeneration(),
			ETag: o.GetEtag(), UploadID: o.GetUploadId(), PartNumber: o.GetPartNumber(),
			ContentType: o.GetContentType(), Metadata: o.GetMetadata()}
		if err := r.Validate(); err != nil {
			s.metrics.refuse(rpcGrantStorageObjects, ReasonNotAuthorized)
			return nil, rpcErr(codes.InvalidArgument, "secretd refused object "+fmt.Sprint(i)+": "+err.Error())
		}
		requests[i] = r
		access := accessRead
		if r.Op.Writes() {
			access = accessWrite
		}
		key := storageSubject{subject: storagegrant.Resolve(r.Key), access: access}
		if access == accessRead && (key.subject.Class == storagegrant.ClassDeployment || key.subject.Class == storagegrant.ClassJob) {
			bootKey := r.Key
			if signature, ok := strings.CutPrefix(bootKey, "sigs/"); ok {
				bootKey = strings.TrimSuffix(signature, ".sig")
			}
			if key.subject.Class == storagegrant.ClassJob || storagekey.IsSandboxTemplateLayer(bootKey) {
				key.sandboxBootKey = bootKey
			}
		}
		// Build outputs are created by nodes, never replaced. Platform
		// objects may be replaced, but only conditioned on the current
		// object (Validate requires it), so no update is lost
		// (ADR-20261117190000 amendment 1).
		if access == accessWrite && createOnlyClass(key.subject.Class) && replaces(r) {
			s.log.Warn("secretd: refused storage grant", "node", logsanitize.Field(name), "class", string(key.subject.Class),
				"key", logsanitize.Field(r.Key), "why", "replace of a create-only object")
			s.metrics.refuse(rpcGrantStorageObjects, ReasonNotAuthorized)
			return nil, rpcErr(codes.PermissionDenied, "secretd refused: nodes create "+string(key.subject.Class)+" objects but never replace them")
		}
		if access == accessWrite && key.subject.Class == storagegrant.ClassPlatform {
			// Shared objects every node reads: name each one a node writes.
			s.log.Info("secretd: platform object write requested", "node", logsanitize.Field(name), "op", string(r.Op), "key", logsanitize.Field(r.Key))
		}
		if counts[key] == 0 {
			order = append(order, key)
		}
		counts[key]++
	}
	records := make([]StorageGrantRecord, 0, len(order))
	for _, sub := range order {
		appID, err := s.admitStorage(ctx, name, nodeID, sub)
		if err != nil {
			for _, refused := range order {
				s.metrics.storageGrant(string(refused.subject.Class), refused.access, "refused", counts[refused])
			}
			return nil, err
		}
		// Platform reads are only counted; platform writes are recorded
		// like tenant grants, under the nil subject (amendment 1).
		// Shared images follow the same rule and are recorded as platform
		// objects under their own ID (ADR-20261225133000).
		open := sub.subject.Class == storagegrant.ClassPlatform || sub.subject.Class == storagegrant.ClassSharedImage
		if !open || sub.access == accessWrite {
			class, subjectID := sub.subject.Class, sub.subject.ID
			switch class {
			case storagegrant.ClassSharedImage:
				class = storagegrant.ClassPlatform
			case storagegrant.ClassSandboxVolume, storagegrant.ClassSandboxVolumeInput, storagegrant.ClassSandboxArchive,
				storagegrant.ClassBrowserProfile, storagegrant.ClassAgentRunInput, storagegrant.ClassAgentContextImage,
				storagegrant.ClassAgentContextArchive, storagegrant.ClassAgentSetupImage:
				class = storagegrant.ClassSandboxAccount
			}
			if sub.subject.Class == storagegrant.ClassPlatform {
				subjectID = platformSubjectID
			}
			records = append(records, StorageGrantRecord{NodeID: nodeID, Class: string(class),
				SubjectID: subjectID, AppID: appID, Access: sub.access, Objects: counts[sub]})
		}
	}
	// The record precedes the grant: a grant that cannot be recorded is
	// not signed.
	for _, r := range records {
		if err := s.storage.store.RecordStorageGrant(ctx, r); err != nil {
			s.log.Error("secretd: record storage grant", "node", logsanitize.Field(name), "subject", logsanitize.Field(r.SubjectID), "err", err)
			return nil, rpcErr(codes.Unavailable, "secretd could not record the grant")
		}
	}
	expires := s.now().Add(storagegrant.TTL)
	resp := &secretdpb.GrantStorageObjectsResponse{Grants: make([]*secretdpb.StorageObjectGrant, len(requests))}
	for i, r := range requests {
		g, err := s.storage.signer.Sign(ctx, r, expires)
		if errors.Is(err, storagegrant.ErrUnsupported) {
			return nil, rpcErr(codes.FailedPrecondition, "secretd cannot sign that operation for this store")
		}
		if err != nil {
			s.log.Error("secretd: sign storage grant", "node", logsanitize.Field(name), "key", logsanitize.Field(r.Key), "err", err)
			return nil, rpcErr(codes.Unavailable, "secretd could not sign the grant")
		}
		resp.Grants[i] = &secretdpb.StorageObjectGrant{Key: r.Key, Method: g.Method, Url: g.URL, Headers: g.Headers,
			ExpiresAt: g.Expires.UTC().Format(time.RFC3339)}
	}
	for _, sub := range order {
		s.metrics.storageGrant(string(sub.subject.Class), sub.access, "granted", counts[sub])
	}
	return resp, nil
}

// platformSubjectID is the audit subject of platform objects, which belong
// to no tenant.
const platformSubjectID = "00000000-0000-0000-0000-000000000000"

// admitStorage decides one subject for the caller and returns the app it
// belongs to, if any. Every refusal is PermissionDenied and logged.
func (s *Server) admitStorage(ctx context.Context, name, nodeID string, sub storageSubject) (string, error) {
	refuse := func(why string) (string, error) {
		s.log.Warn("secretd: refused storage grant", "node", logsanitize.Field(name), "class", string(sub.subject.Class),
			"subject", logsanitize.Field(sub.subject.ID), "access", sub.access, "why", why)
		s.metrics.refuse(rpcGrantStorageObjects, ReasonNotAuthorized)
		return "", rpcErr(codes.PermissionDenied, "secretd refused: "+why)
	}
	lookupFailed := func(what string, err error) (string, error) {
		s.log.Error("secretd: storage grant lookup", "what", what, "subject", logsanitize.Field(sub.subject.ID), "err", err)
		return "", rpcErr(codes.Unavailable, "secretd could not look up the "+what)
	}
	var appID, budgetKey string
	switch sub.subject.Class {
	case storagegrant.ClassPlatform:
		// Any node may write a platform object: create, or replace the
		// object it read. Readers verify bases and kernels against signd.
		return "", nil
	case storagegrant.ClassSharedImage:
		// The bytes are a public image's, so any node may boot one. Every
		// account can boot what is written, so only its builder writes it.
		if sub.access == accessRead {
			return "", nil
		}
		ok, err := s.storage.store.NodeBuildsSharedImage(ctx, sub.subject.ID, name)
		if err != nil {
			return lookupFailed("shared image", err)
		}
		if !ok {
			return refuse("the caller is not building the shared image")
		}
		return "", nil
	case storagegrant.ClassBuildOutput:
		run, err := s.store.BuildRunner(ctx, sub.subject.ID)
		if errors.Is(err, ErrUnknownBuild) {
			return refuse("the object's build does not exist")
		}
		if err != nil {
			return lookupFailed("build", err)
		}
		if run.Node == "" || run.Node != name || !s.now().Before(run.StartedAt.Add(buildRunWindow)) {
			ok, err := s.buildOutputForImage(ctx, name, run.AppID, sub.access)
			if err != nil {
				return lookupFailed("image preparation", err)
			}
			if !ok {
				return refuse("the caller neither ran the object's build nor prepares an image that uses it")
			}
		}
		appID, budgetKey = run.AppID, run.AppID
	case storagegrant.ClassDeployment:
		if sub.sandboxBootKey != "" {
			account, err := s.storage.store.SandboxTemplateBootOwner(ctx, sub.sandboxBootKey, nodeID)
			if err != nil {
				return lookupFailed("sandbox template placement", err)
			}
			if account != "" {
				budgetKey = "sandbox:" + account
				break
			}
		}
		var err error
		appID, err = s.storage.store.DeploymentApp(ctx, sub.subject.ID)
		if errors.Is(err, ErrUnknownDeployment) {
			return refuse("the object's deployment does not exist")
		}
		if err != nil {
			return lookupFailed("deployment", err)
		}
		ok, err := s.deploymentPlaced(ctx, name, nodeID, appID, sub.subject.ID, sub.access)
		if err != nil {
			return lookupFailed("placement", err)
		}
		if !ok {
			return refuse("the object's app is not placed on the caller")
		}
		budgetKey = appID
	case storagegrant.ClassBrowserProfile, storagegrant.ClassAgentRunInput, storagegrant.ClassAgentContextImage,
		storagegrant.ClassAgentContextArchive, storagegrant.ClassAgentSetupImage:
		why, err := s.agentFilePlaced(ctx, name, nodeID, sub)
		if err != nil {
			return lookupFailed(string(sub.subject.Class), err)
		}
		if why != "" {
			return refuse(why)
		}
		budgetKey = "sandbox:" + sub.subject.ID
	case storagegrant.ClassSandboxAccount, storagegrant.ClassSandboxArchive:
		ok, err := s.storage.store.NodeRunsSandboxOf(ctx, sub.subject.ID, nodeID)
		if err != nil {
			return lookupFailed("sandbox session", err)
		}
		if !ok {
			return refuse("the caller runs no sandbox session of the object's account")
		}
		budgetKey = "sandbox:" + sub.subject.ID
	case storagegrant.ClassSandboxVolume, storagegrant.ClassSandboxVolumeInput:
		if sub.access == accessWrite && sub.subject.Class == storagegrant.ClassSandboxVolumeInput {
			return refuse("no node writes a volume's uploads or fences")
		}
		ok, err := s.storage.store.NodeRunsSandboxOf(ctx, sub.subject.ID, nodeID)
		if err == nil && !ok {
			ok, err = s.storage.store.NodeWritesSandboxVolumeOf(ctx, sub.subject.ID, nodeID)
		}
		if err != nil {
			return lookupFailed("sandbox volume", err)
		}
		if !ok {
			return refuse("the caller neither runs a sandbox session of the object's account nor writes its volumes")
		}
		budgetKey = "sandbox:" + sub.subject.ID
	case storagegrant.ClassBuild:
		if sub.access == accessWrite {
			return refuse("no node writes build sources")
		}
		run, err := s.store.BuildRunner(ctx, sub.subject.ID)
		if errors.Is(err, ErrUnknownBuild) {
			return refuse("the object's build does not exist")
		}
		if err != nil {
			return lookupFailed("build", err)
		}
		if !run.Running || run.Node == "" || run.Node != name || !s.now().Before(run.StartedAt.Add(buildRunWindow)) {
			return refuse("the caller is not running the object's build")
		}
		appID, budgetKey = run.AppID, run.AppID
	case storagegrant.ClassJob:
		ok, err := s.jobPlaced(ctx, name, nodeID, sub.subject.ID, sub.sandboxBootKey)
		if err != nil {
			return lookupFailed("job", err)
		}
		if !ok {
			return refuse("the caller neither materializes nor runs the object's job")
		}
		budgetKey = "job:" + sub.subject.ID
	default:
		return refuse("the key is outside the granted keyspace")
	}
	if !s.budget.allow(nodeID, budgetKey, s.now()) {
		s.log.Error("secretd: node over its distinct-app budget", "node", logsanitize.Field(name), "subject", logsanitize.Field(budgetKey))
		s.metrics.refuse(rpcGrantStorageObjects, ReasonBudgetExhausted)
		return "", rpcErr(codes.ResourceExhausted, "secretd refused: the caller opened too many distinct apps this hour")
	}
	return appID, nil
}

// deploymentPlaced: the node owns the app or holds a grant for it, runs an
// instance of it, prepares one of its images, runs a build of this
// deployment, or (reads only) runs a sandbox session of a template the app
// builds or an agent run on the image it builds.
func (s *Server) deploymentPlaced(ctx context.Context, name, nodeID, appID, deploymentID, access string) (bool, error) {
	if target, err := s.store.AppTarget(ctx, appID); err == nil {
		if _, err := s.authorize(ctx, appID, nodeID, target); err == nil {
			return true, nil
		}
	}
	if ok, err := s.storage.store.NodeRunsApp(ctx, appID, nodeID); err != nil || ok {
		return ok, err
	}
	if ok, err := s.store.PreparesImage(ctx, appID, name, s.now().Add(-imagePreparationWindow)); err != nil || ok {
		return ok, err
	}
	if access == accessRead {
		// A sandbox session boots its template app's layer, and an agent run
		// its agent image's.
		if ok, err := s.storage.store.NodeRunsSandboxTemplateOf(ctx, appID, nodeID); err != nil || ok {
			return ok, err
		}
		if ok, err := s.storage.store.NodeRunsAgentImageOf(ctx, appID, nodeID); err != nil || ok {
			return ok, err
		}
	}
	return s.storage.store.NodeBuildsDeployment(ctx, deploymentID, name, s.now().Add(-buildRunWindow))
}

// agentFilePlaced decides the profile, agent run and agent context keys
// (amendment 4). It returns why the caller is refused, or "".
func (s *Server) agentFilePlaced(ctx context.Context, name, nodeID string, sub storageSubject) (string, error) {
	st, account, write := s.storage.store, sub.subject.ID, sub.access == accessWrite
	var ok bool
	var err error
	why := ""
	switch sub.subject.Class {
	case storagegrant.ClassBrowserProfile:
		why = "the caller runs no sandbox session that may use the object's profile"
		ok, err = st.NodeHoldsBrowserProfile(ctx, account, sub.subject.Object, nodeID, write)
	case storagegrant.ClassAgentRunInput:
		if write {
			return "no node writes an agent run's input", nil
		}
		why = "the caller runs no agent run of the object's account"
		if ok, err = st.NodeRunsAgentRunOf(ctx, account, nodeID); err == nil && !ok {
			// A setup is built from the run's input.
			ok, err = st.NodeBuildsAgentSetupOf(ctx, account, name)
		}
	case storagegrant.ClassAgentSetupImage:
		why = "the caller neither builds an agent setup of the object's account nor runs its agents"
		if ok, err = st.NodeBuildsAgentSetupOf(ctx, account, name); err == nil && !ok && !write {
			ok, err = st.NodeRunsAgentRunOf(ctx, account, nodeID)
		}
	case storagegrant.ClassAgentContextArchive, storagegrant.ClassAgentContextImage:
		archive := sub.subject.Class == storagegrant.ClassAgentContextArchive
		if archive && write {
			return "no node writes an agent context's source archive", nil
		}
		why = "the caller neither builds an agent context of the object's account nor runs its agents"
		if ok, err = st.NodeBuildsAgentContextOf(ctx, account, name); err == nil && !ok && !archive && !write {
			ok, err = st.NodeRunsAgentRunOf(ctx, account, nodeID)
		}
	}
	if ok || err != nil {
		return "", err
	}
	return why, nil
}

// buildOutputForImage admits the node preparing an image to a build output
// it did not make (amendment 2). Reusing a layer, imaged writes the SBOM of
// the deployment it prepares (the build's app) and reads the SBOM of the
// reused layer's build, which may be another app of the same account.
func (s *Server) buildOutputForImage(ctx context.Context, name, appID, access string) (bool, error) {
	since := s.now().Add(-imagePreparationWindow)
	if access == accessWrite {
		return s.store.PreparesImage(ctx, appID, name, since)
	}
	return s.storage.store.NodePreparesAccountImage(ctx, appID, name, since)
}

// jobPlaced checks the job's materialization lease and runtime placement.
func (s *Server) jobPlaced(ctx context.Context, name, nodeID, jobID, sandboxBootKey string) (bool, error) {
	owner, until, err := s.store.JobMaterializationLease(ctx, jobID)
	switch {
	case errors.Is(err, ErrUnknownJob):
		// Check runtime placement, including pins that outlive the job row.
	case err != nil:
		return false, err
	case strings.HasPrefix(owner, name+"/") && s.now().Before(until):
		return true, nil
	}
	return s.storage.store.NodeRunsJob(ctx, jobID, nodeID, sandboxBootKey)
}

// createOnlyClass: nodes may create these objects but never replace them
// (build outputs, shared images, sandbox volumes, kept workspaces, saved agent
// files and profile saves; platform objects allow conditioned replaces).
func createOnlyClass(c storagegrant.Class) bool {
	switch c {
	case storagegrant.ClassBuildOutput, storagegrant.ClassSharedImage, storagegrant.ClassSandboxVolume,
		storagegrant.ClassSandboxArchive, storagegrant.ClassBrowserProfile:
		return true
	}
	return false
}

// replaces reports whether r overwrites an existing object: a replace, or
// a multipart completion conditioned on the current object.
func replaces(r storagegrant.Request) bool {
	return r.Op == storagegrant.OpReplace || (r.Op == storagegrant.OpCompleteMultipart && (r.ETag != "" || r.Generation != 0))
}
