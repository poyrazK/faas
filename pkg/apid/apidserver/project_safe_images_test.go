package apidserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSafeProjectImageReleaseUsesOneAttemptAndNoBuilds(t *testing.T) {
	for _, variant := range []struct {
		name        string
		bad, tagged bool
	}{
		{name: "digest baseline"},
		{name: "tag baseline", tagged: true},
		{name: "member fails", bad: true},
	} {
		t.Run(variant.name, func(t *testing.T) {
			bad := variant.bad
			s, store, account, key := projectSecretsTestServer(t, api.ScopesAdminOnly)
			ctx := t.Context()
			d1, d2 := strings.Repeat("1", 64), strings.Repeat("2", 64)
			compose := func(d string) string {
				return fmt.Sprintf("services:\n  back:\n    image: ghcr.io/acme/back@sha256:%[1]s\n    ports: ['8080:8080']\n  front:\n    image: ghcr.io/acme/front@sha256:%[1]s\n    ports: ['8081:8080']\n", d)
			}
			first := projectSecretsRequestCompose(t, s, key, "/v1/projects", "", nil, compose(d1))
			var original api.ApplyResponse
			if first.Code != 200 || json.Unmarshal(first.Body.Bytes(), &original) != nil || len(original.Builds) != 2 {
				t.Fatalf("initial apply: %d %s", first.Code, first.Body)
			}
			var members []state.ProjectReleaseMember
			configured := map[string]string{}
			baselineImage := map[string]string{}
			for _, b := range original.Builds {
				a, err := store.MemStore.AppByID(ctx, b.AppID)
				if err != nil {
					t.Fatal(err)
				}
				baselineImage[a.ID] = a.Manifest.ProjectImage
				if variant.tagged {
					a.Manifest.ProjectImage = strings.Split(a.Manifest.ProjectImage, "@")[0] + ":stable"
				}
				configured[a.ID] = a.Manifest.ProjectImage
				a.Manifest.RevisionPinTTLSeconds = 3600
				if _, err := store.MemStore.UpdateApp(ctx, a.ID, state.UpdateAppParams{Manifest: &a.Manifest}); err != nil {
					t.Fatal(err)
				}
				old, err := store.MemStore.CreateDeployment(ctx, state.Deployment{AppID: a.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: baselineImage[a.ID]})
				if err != nil {
					t.Fatal(err)
				}
				if err := store.MemStore.MarkDeploymentLive(ctx, old.ID); err != nil {
					t.Fatal(err)
				}
				members = append(members, state.ProjectReleaseMember{AppID: a.ID, DeploymentID: old.ID})
			}
			baseline, err := store.MemStore.PublishProjectReleaseSet(ctx, account.ID, original.ProjectID, "production", 1800, members)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.MemStore.UpdateProjectEnvironmentProtection(ctx, account.ID, original.ProjectID, "production", false); err != nil {
				t.Fatal(err)
			}

			attempt := strings.Repeat("b", 32)
			opts := map[string]string{"attempt_id": attempt, "no_triggers": "true"}
			if !bad {
				blocked := projectSecretsRequestCompose(t, s, key, "/v1/projects/safe-deploy", "",
					map[string]string{"attempt_id": strings.Repeat("a", 32), "no_triggers": "true"}, compose(d2), true)
				if blocked.Code != http.StatusBadRequest || !strings.Contains(blocked.Body.String(), api.AtomicImageSourceManifestMessage) {
					t.Fatalf("manifest refusal must surface before staging: %d %s", blocked.Code, blocked.Body)
				}
				for _, member := range members {
					latest, err := store.MemStore.LatestDeployment(ctx, member.AppID)
					if err != nil || latest.ID != member.DeploymentID {
						t.Fatalf("blocked apply queued a candidate for %s: %s, %v", member.AppID, latest.ID, err)
					}
				}
			}
			rec := projectSecretsRequestCompose(t, s, key, "/v1/projects/safe-deploy", "", opts, compose(d2))
			var apply api.ApplyResponse
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &apply) != nil || apply.SubmissionAttemptID != attempt ||
				len(apply.Builds) != 2 || apply.SafeRelease == nil || apply.SafeRelease.PreviousReleaseID != baseline.ID {
				t.Fatalf("safe apply: %d %s", rec.Code, rec.Body)
			}

			for i, b := range apply.Builds {
				dep, err := store.MemStore.DeploymentByID(ctx, b.DeploymentID)
				if err != nil || b.Error != "" || b.BuildID != "" || dep.Kind != state.DeploymentKindImage ||
					!strings.HasSuffix(dep.ImageDigest, "@sha256:"+d2) || !dep.TrafficPercentExplicit || dep.TrafficPercent != 0 {
					t.Fatalf("expected a pinned dark image without a source build: %+v %+v %v", b, dep, err)
				}
				a, err := store.MemStore.AppByID(ctx, b.AppID)
				if err != nil || a.Manifest.ProjectImage != configured[a.ID] {
					t.Fatalf("serving image configuration changed: %+v %v", a, err)
				}
				if _, err := store.MemStore.BuildByDeployment(ctx, dep.ID); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("image unexpectedly queued a build: %v", err)
				}
				if bad && i == 1 {
					if err := store.MemStore.UpdateDeploymentStatus(ctx, dep.ID, state.DeployFailed, "image unavailable"); err != nil {
						t.Fatal(err)
					}
					continue
				}
				active, err := store.MemStore.ActiveProjectReleaseSet(ctx, account.ID, original.ProjectID, "production")
				if err != nil || active.ID != baseline.ID {
					t.Fatalf("early project switch: %+v %v", active, err)
				}
				now := time.Now()
				if _, err := store.MemStore.AppendDeploymentStage(ctx, dep.ID, state.StageSourceDownload, state.StageReadiness, now, ""); err != nil {
					t.Fatal(err)
				}
				if err := store.MemStore.MarkDeploymentLive(ctx, dep.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := store.MemStore.CloseDeploymentStage(ctx, dep.ID, state.StageReadiness, now.Add(time.Millisecond)); err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					waiting, err := store.MemStore.ReconcileSafeProjectSubmission(ctx, account.ID, attempt)
					if err != nil || waiting == nil || waiting.Status != "building" {
						t.Fatalf("released with only one ready image: %+v %v", waiting, err)
					}
				}
			}
			outcome, err := store.MemStore.ReconcileSafeProjectSubmission(ctx, account.ID, attempt)
			if err != nil || outcome == nil {
				t.Fatalf("release outcome: %+v %v", outcome, err)
			}
			active, err := store.MemStore.ActiveProjectReleaseSet(ctx, account.ID, original.ProjectID, "production")
			if err != nil || len(active.Members) != 2 {
				t.Fatalf("active graph: %+v %v", active, err)
			}
			if bad {
				if outcome.Status != "failed" || active.ID != baseline.ID || !strings.Contains(outcome.Message, apply.Builds[1].Slug) {
					t.Fatalf("failed candidate changed the active release: %+v / %+v", outcome, active)
				}
				return
			}
			if outcome.Status != "activated" || outcome.ReleaseID == "" || active.ID != outcome.ReleaseID || active.ID == baseline.ID {
				t.Fatalf("expected one atomic release: %+v / %+v", outcome, active)
			}
			w := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/v1/project-submissions/"+attempt, nil)
			request.Header.Set("Authorization", "Bearer "+key)
			s.handler().ServeHTTP(w, request)
			var recovered api.ProjectSubmissionReceipt
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &recovered) != nil || recovered.AttemptID != attempt ||
				len(recovered.Apply.Builds) != 2 || recovered.Apply.SafeRelease == nil || recovered.Apply.SafeRelease.ReleaseID != active.ID {
				t.Fatalf("same CI attempt was not recovered: %d %s", w.Code, w.Body)
			}
			for i := range apply.Builds {
				if recovered.Apply.Builds[i].DeploymentID != apply.Builds[i].DeploymentID {
					t.Fatal("receipt changed the accepted image deployment")
				}
			}

			for _, member := range active.Members {
				if member.DeploymentID != apply.Builds[0].DeploymentID && member.DeploymentID != apply.Builds[1].DeploymentID {
					t.Fatalf("active graph contains wrong deployment: %+v", member)
				}
			}

			current := apply.Builds[0]
			a, err := store.MemStore.AppByID(ctx, current.AppID)
			if err != nil || a.Manifest.ProjectImage != configured[a.ID] {
				t.Fatalf("cutover must not change the configured pin: %s, %v", a.Manifest.ProjectImage, err)
			}
			activeImage := strings.TrimSuffix(baselineImage[a.ID], d1) + d2
			for _, tc := range []struct {
				image  string
				scope  string
				status int
			}{
				{activeImage, "", http.StatusOK},
				{activeImage, "production", http.StatusOK},
				{baselineImage[a.ID], "", http.StatusConflict},
			} {
				body, err := json.Marshal(api.CreateDeploymentRequest{Image: tc.image, Scope: tc.scope})
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(http.MethodPost, "/v1/apps/"+current.Slug+"/image-published", bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+key)
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				s.handler().ServeHTTP(rec, req)
				var deployment api.DeploymentResponse
				if rec.Code != tc.status || tc.status == http.StatusOK && (json.Unmarshal(rec.Body.Bytes(), &deployment) != nil || deployment.ID != current.DeploymentID) {
					t.Fatalf("publish %s (%s): %d %s", tc.image, tc.scope, rec.Code, rec.Body)
				}
				if tc.status == http.StatusConflict && !strings.Contains(rec.Body.String(), "Use an atomic project release") {
					t.Fatalf("publication did not explain the production graph: %s", rec.Body)
				}
			}
			latest, err := store.MemStore.LatestDeployment(ctx, current.AppID)
			if err != nil || latest.ID != current.DeploymentID {
				t.Fatalf("publisher created another deployment: %s, %v", latest.ID, err)
			}
			after, err := store.MemStore.ActiveProjectReleaseSet(ctx, account.ID, original.ProjectID, "production")
			if err != nil || after.ID != active.ID {
				t.Fatalf("publisher switched the graph: %s, %v", after.ID, err)
			}
		})
	}
}
