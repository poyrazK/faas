package state

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentGraphRequiresRestoredObjectReceiptForEveryCandidate(t *testing.T) {
	store := NewMemStore()
	now := time.Now().UTC()
	expires := now.Add(2 * time.Minute).Truncate(time.Second)
	lease := now.Add(4 * time.Minute)
	source := EnvironmentGitSource{ID: uuid.NewString(), AccountID: uuid.NewString(), ProjectID: uuid.NewString(),
		EnvironmentID: uuid.NewString(), EnvironmentSlug: "production"}
	graph := EnvironmentWorkloadGraph{ID: uuid.NewString(), SourceID: source.ID, EnvironmentID: source.EnvironmentID,
		RevisionID: uuid.NewString(), Generation: 1, Phase: "prepared", PlanHash: strings.Repeat("a", 64)}
	memory := &environmentGitOpsMemory{source: source, qualifications: map[string]EnvironmentWorkloadQualificationRequest{}}
	store.environmentGitOps = map[string]*environmentGitOpsMemory{source.ID: memory}
	store.qualificationSnapshots = map[string]EnvironmentQualificationSnapshotReceipt{}
	store.qualificationRestoreReceipts = map[string]EnvironmentQualificationRestoreReceipt{}
	store.qualificationSmokeReceipts = map[string]EnvironmentQualificationSmokeReceipt{}
	activeID := uuid.NewString()
	store.activeProjectReleaseSets[releaseKey(source.ProjectID, source.EnvironmentSlug)] = activeID
	var priorMembers []ProjectReleaseMember
	digest := "registry.example.test/app@sha256:" + strings.Repeat("b", 64)
	for _, slug := range []string{"api", "worker"} {
		appID, candidateID, priorID := uuid.NewString(), uuid.NewString(), uuid.NewString()
		store.apps[appID] = App{ID: appID, Slug: slug, AccountID: source.AccountID, ProjectID: source.ProjectID, Status: AppActive}
		store.deployments[priorID] = Deployment{ID: priorID, AppID: appID, Scope: source.EnvironmentSlug, Status: DeployLive, TrafficPercent: 100}
		priorMembers = append(priorMembers, ProjectReleaseMember{AppID: appID, DeploymentID: priorID})
		frozen := EnvironmentWorkloadRuntime{SourceID: source.ID, EnvironmentID: source.EnvironmentID, RevisionID: graph.RevisionID,
			Generation: 1, IntentVersion: 1, Resource: "workload/" + slug, PlanHash: graph.PlanHash, AppID: appID, Scope: source.EnvironmentSlug,
			AppType: AppTypeApp, WorkloadClass: WorkloadClassHTTP, Source: &api.EnvironmentWorkloadSource{Kind: "image", Image: digest},
			Runtime: map[string]json.RawMessage{"port": json.RawMessage(`8080`), "healthz": json.RawMessage(`"/ready"`)}}
		data, err := json.Marshal(frozen)
		if err != nil {
			t.Fatal(err)
		}
		store.deployments[candidateID] = Deployment{ID: candidateID, AppID: appID, Scope: source.EnvironmentSlug, RootfsKey: "rootfs",
			Kind: DeploymentKindImage, Status: DeploySnapshotting, ImageDigest: digest,
			EnvironmentWorkloadHeldValue: environmentWorkloadHeldFlag(true), EnvironmentWorkloadRuntime: string(data)}
		graph.Members = append(graph.Members, EnvironmentWorkloadGraphMember{AppID: appID, CandidateDeploymentID: candidateID, Resource: frozen.Resource})
	}
	store.projectReleaseSets[activeID] = ProjectReleaseSet{ID: activeID, ProjectID: source.ProjectID, EnvironmentSlug: source.EnvironmentSlug, Active: true, Members: priorMembers}
	revision, err := store.serviceBindingRevisionLocked(source.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range graph.Members {
		const prefix = "ASSETS"
		probe := api.RestoredObjectProbe{Endpoint: "https://s3.example.test", Bucket: "assets", Region: "eu",
			Key:    "restored/" + store.apps[member.AppID].Slug + ".json",
			SHA256: base64.StdEncoding.EncodeToString(make([]byte, 32)), ExpiresAt: expires}
		spec, _ := probe.Spec(prefix)
		requirements := map[string]string{prefix: api.RestoredObjectPolicy(spec, expires)}
		review := api.SetBindingReleasePolicyRequest{Mode: "enforce", ExpectedRevision: new(int64), ObjectStorageRequirements: requirements}
		policy, err := store.SetBindingReleasePolicy(t.Context(), source.AccountID, member.AppID, source.EnvironmentSlug, review)
		if err != nil {
			t.Fatal(err)
		}
		candidate := store.deployments[member.CandidateDeploymentID]
		binding, err := candidateBindingContext(candidate, policy, revision)
		if err != nil {
			t.Fatal(err)
		}
		if err := freezeEnvironmentObjectStorageProbes(binding, nil, now); !errors.Is(err, ErrBindingReleaseRequired) {
			t.Fatalf("candidate froze an approval without the file: %v", err)
		}
		review.ExpectedRevision = &policy.Revision
		review.EnvironmentObjectStorageProbes = map[string]api.RestoredObjectProbe{prefix: probe}
		policy, err = store.SetBindingReleasePolicy(t.Context(), source.AccountID, member.AppID, source.EnvironmentSlug, review)
		if err != nil {
			t.Fatal(err)
		}
		binding.Policy = policy
		if err := freezeEnvironmentObjectStorageProbes(binding, store.bindingReleaseEnvironmentProbes[bindingReleasePolicyKey{member.AppID, policy.Scope}], now); err != nil {
			t.Fatal(err)
		}
		frozen, err := candidate.ScopedWorkloadRuntime()
		if err != nil {
			t.Fatal(err)
		}
		request := EnvironmentWorkloadQualificationRequest{ID: uuid.NewString(), GraphID: graph.ID, AppID: member.AppID, Resource: member.Resource,
			DeploymentID: member.CandidateDeploymentID, Attempt: 1, LeaseUntil: &lease, ExecutionMode: api.ExecutionModeRequest,
			FrozenInputs: *frozen, BindingContext: binding, ReservedInstanceID: uuid.NewString()}
		memory.qualifications[request.ID] = request
		credentialID := uuid.NewString()
		store.objectS3Credentials[credentialID] = ObjectS3Credential{ID: credentialID, ManagedAppID: member.AppID,
			ManagedScope: source.EnvironmentSlug, ManagedPrefix: prefix, Permission: "read", Status: ObjectS3CredentialStatusActive}
		versions := map[string]int64{}
		for _, suffix := range []string{"_ENDPOINT", "_REGION", "_BUCKET", "_ACCESS_KEY_ID", "_SECRET_ACCESS_KEY", "_ADDRESSING_STYLE"} {
			key := prefix + suffix
			store.secrets[secretKey{member.AppID, source.EnvironmentSlug, key}] = AppSecret{AppID: member.AppID,
				Scope: source.EnvironmentSlug, Key: key, DeliveryVersion: 1, ManagedObjectStorageCredentialID: credentialID}
			versions[source.EnvironmentSlug+"/"+key] = 1
		}
		inputs := RuntimeConfigInputs{SecretVersions: versions}
		store.qualificationSnapshots[request.ReservedInstanceID] = EnvironmentQualificationSnapshotReceipt{Inputs: inputs}
		store.qualificationRestoreReceipts[qualificationRestoreReceiptKey(request.ID, 1)] = EnvironmentQualificationRestoreReceipt{Inputs: inputs}
		store.qualificationSmokeReceipts[qualificationSmokeReceiptKey(request.ID, 1)] = EnvironmentQualificationSmokeReceipt{RequestID: request.ID,
			Attempt: 1, RecordedAt: now}
	}
	checks, err := store.PendingEnvironmentQualificationObjectStorageChecks(t.Context(), graph.ID)
	if err != nil || len(checks) != 2 {
		t.Fatalf("expected one check per candidate: %d %v", len(checks), err)
	}
	if err := store.RecordEnvironmentQualificationObjectStorageReceipt(t.Context(), checks[0]); err != nil {
		t.Fatal(err)
	}
	listing := checks[1]
	listing.RestoredObjectProbe, listing.RestoredObjectRequirement = nil, ""
	if err := store.RecordEnvironmentQualificationObjectStorageReceipt(t.Context(), listing); !errors.Is(err, ErrBindingPromotionChanged) {
		t.Fatalf("listing qualified a restored object: %v", err)
	}
	if err := store.checkEnvironmentBindingGraphLocked(memory, graph, candidateBindingGraphMembers(graph)); !errors.Is(err, ErrBindingReleaseRequired) {
		t.Fatalf("graph could activate without the second restored read: %v", err)
	}
	if store.activeProjectReleaseSets[releaseKey(source.ProjectID, source.EnvironmentSlug)] != activeID {
		t.Fatal("blocked graph displaced the serving release")
	}
	if err := store.RecordEnvironmentQualificationObjectStorageReceipt(t.Context(), checks[1]); err != nil {
		t.Fatal(err)
	}
	until, err := store.environmentBindingGraphDeadlineLocked(memory, graph, candidateBindingGraphMembers(graph))
	if err != nil || !until.Equal(expires) {
		t.Fatalf("both reads did not qualify the graph until the approved deadline: %v %v", until, err)
	}
	rotationID := uuid.NewString()
	store.objectS3Credentials[rotationID] = ObjectS3Credential{ID: rotationID, RotationParentID: checks[1].CredentialID, Status: ObjectS3CredentialStatusActive}
	if err := store.checkEnvironmentBindingGraphLocked(memory, graph, candidateBindingGraphMembers(graph)); !errors.Is(err, ErrBindingReleaseRequired) {
		t.Fatalf("rotating credential still qualified the graph: %v", err)
	}
}
