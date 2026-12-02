package apidserver_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/ociarchive"
	"github.com/onebox-faas/faas/pkg/ociarchive/ociarchivetest"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261130140000

// localImagesProject has a built service, a local-only image service and a
// datastore that stays managed.
var localImagesProject = map[string]string{
	"compose.yaml": `services:
  api:
    build: ./api
    ports: ["8080:8080"]
  web:
    image: local/web:dev
    ports: ["3000:3000"]
  cache:
    image: redis:7
`,
	"api/Dockerfile": "FROM scratch\n",
}

func filesTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range names {
		body := files[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func setupProjectLocalImages(t *testing.T, flag bool) apidserver.TestEnv {
	t.Helper()
	spool := t.TempDir()
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", spool)
	t.Setenv("FAAS_SPOOL_ROOT", spool)
	e := apidserver.Setup(t, api.PlanPro)
	if flag {
		(*e.S()).EnablePlatformFlagForAll(platformflags.LocalImageDeploys)
	}
	return e
}

func serveAs(e apidserver.TestEnv, req *http.Request) *httptest.ResponseRecorder {
	req.Header.Set("Authorization", "Bearer "+(*e.Key()))
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	return rec
}

// stageProjectImage opens a staged upload for workload and sends body.
func stageProjectImage(t *testing.T, e apidserver.TestEnv, project, workload string, body []byte) string {
	t.Helper()
	return stageProjectImageWith(t, e, api.ProjectImageUploadRequest{ProjectSlug: project, Workload: workload}, body)
}

func stageProjectImageWith(t *testing.T, e apidserver.TestEnv, start api.ProjectImageUploadRequest, body []byte) string {
	t.Helper()
	workload := start.Workload
	start.TotalSize, start.ImageName = int64(len(body)), "local/"+workload+":dev"
	rec := e.Do(t, "POST", "/v1/projects/_image-uploads", start, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("stage %s: %d %s", workload, rec.Code, rec.Body.String())
	}
	var started apidserver.StartUploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPatch, "/v1/projects/_image-uploads?upload_id="+started.UploadID, bytes.NewReader(body))
	req.Header.Set("Upload-Offset", strconv.Itoa(0))
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	if rec := serveAs(e, req); rec.Code != http.StatusOK {
		t.Fatalf("append %s: %d %s", workload, rec.Code, rec.Body.String())
	}
	return started.UploadID
}

func localImagesRequest(t *testing.T, e apidserver.TestEnv, path string, source []byte, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	// The apply reads plan_token from the query string, as the client sends it.
	token := fields["plan_token"]
	delete(fields, "plan_token")
	req := scanAuditRegressionRequest(t, *e.Key(), source, fields)
	req.URL.Path = path
	if token != "" {
		req.URL.RawQuery = "plan_token=" + url.QueryEscape(token)
	}
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	return rec
}

func localImagesField(t *testing.T, uploads map[string]string) string {
	t.Helper()
	raw, err := json.Marshal(uploads)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestProjectLocalImages_ScanMarksAndApplyDeploysUploadedImages(t *testing.T) {
	e := setupProjectLocalImages(t, true)
	source := filesTarGz(t, localImagesProject)
	apiArchive, apiDigest := ociarchivetest.Canonical(t, 9000)
	webArchive, _ := ociarchivetest.Canonical(t, 0)
	apiUpload := stageProjectImage(t, e, "shop", "api", apiArchive)
	webUpload := stageProjectImage(t, e, "shop", "web", webArchive)

	scan := localImagesRequest(t, e, "/v1/projects/scan", source, map[string]string{
		"project_slug": "shop", "local_images": localImagesField(t, map[string]string{"api": "", "web": ""}),
	})
	if scan.Code != http.StatusOK {
		t.Fatalf("scan: %d %s", scan.Code, scan.Body.String())
	}
	var plan api.PlanResponse
	if err := json.Unmarshal(scan.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	for _, w := range plan.Workloads {
		if w.ImageSource != api.PlanImageSourceLocalUpload {
			t.Fatalf("workload %s image_source = %q, want local_upload", w.Name, w.ImageSource)
		}
	}

	apply := localImagesRequest(t, e, "/v1/projects", source, map[string]string{
		"project_slug": "shop", "plan_token": plan.PlanToken,
		"local_images": localImagesField(t, map[string]string{"api": apiUpload, "web": webUpload}),
	})
	if apply.Code != http.StatusOK {
		t.Fatalf("apply: %d %s", apply.Code, apply.Body.String())
	}
	var applied api.ApplyResponse
	if err := json.Unmarshal(apply.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	deployed := map[string]string{}
	for _, b := range applied.Builds {
		if b.Error != "" {
			t.Fatalf("build %s: %s", b.Slug, b.Error)
		}
		// Project apps are named <project>-<service>.
		deployed[strings.TrimPrefix(b.Slug, "shop-")] = b.DeploymentID
	}
	for slug, upload := range map[string]string{"api": apiUpload, "web": webUpload} {
		dep, err := (*e.Store()).DeploymentByID(t.Context(), deployed[slug])
		if err != nil {
			t.Fatalf("%s deployment: %v (builds %+v)", slug, err, applied.Builds)
		}
		if dep.Kind != state.DeploymentKindDockerfile || dep.SourceURL != "local-image://project-upload/"+upload {
			t.Fatalf("%s kind=%s source_url=%q", slug, dep.Kind, dep.SourceURL)
		}
		image := frameworkprofile.UploadedImageIn(dep.InferredProfile)
		if image == nil {
			t.Fatalf("%s profile has no uploaded image: %s", slug, dep.InferredProfile)
		}
		if slug == "api" && image.ManifestDigest != apiDigest {
			t.Fatalf("api digest = %s, want %s", image.ManifestDigest, apiDigest)
		}
		var profile frameworkprofile.Profile
		if err := json.Unmarshal(dep.InferredProfile, &profile); err != nil {
			t.Fatal(err)
		}
		// The Compose published port wins over the image's EXPOSE.
		if want := map[string]int{"api": 8080, "web": 3000}[slug]; profile.Port != want {
			t.Fatalf("%s port = %d, want %d", slug, profile.Port, want)
		}
		status := serveAs(e, httptest.NewRequest(http.MethodGet, "/v1/projects/_image-uploads?upload_id="+upload, nil))
		if !strings.Contains(status.Body.String(), `"status":"committed"`) {
			t.Fatalf("%s session after apply: %d %s", slug, status.Code, status.Body.String())
		}
	}
}

// A staged session is invisible on the app upload routes, so it can only be
// deployed by the project apply that names it.
func TestProjectLocalImages_StagedSessionIsNotAnAppUpload(t *testing.T) {
	e := setupProjectLocalImages(t, true)
	archive, _ := ociarchivetest.Canonical(t, 0)
	upload := stageProjectImage(t, e, "shop", "web", archive)
	if rec := commitUpload(e, upload); rec.Code != http.StatusNotFound {
		t.Fatalf("commit on app route: %d %s", rec.Code, rec.Body.String())
	}
	if rec := serveAs(e, httptest.NewRequest(http.MethodGet, "/v1/uploads/"+upload, nil)); rec.Code != http.StatusNotFound {
		t.Fatalf("get on app route: %d %s", rec.Code, rec.Body.String())
	}
	if rec := serveAs(e, httptest.NewRequest(http.MethodDelete, "/v1/projects/_image-uploads?upload_id="+upload, nil)); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body.String())
	}
}

func TestProjectLocalImages_Refusals(t *testing.T) {
	source := filesTarGz(t, localImagesProject)
	commandProject := filesTarGz(t, map[string]string{"compose.yaml": "services:\n  web:\n    image: local/web:dev\n    command: [\"serve\"]\n"})
	cases := []struct {
		name   string
		flag   bool
		source []byte
		images map[string]string
		want   string
	}{
		{"flag off", false, source, map[string]string{"web": ""}, "Local image deploys unavailable"},
		{"unknown service", true, source, map[string]string{"nope": ""}, "not a service this deploy selects"},
		{"managed datastore", true, source, map[string]string{"cache": ""}, "datastores stay managed"},
		{"image command", true, commandProject, map[string]string{"web": ""}, "sets command: or entrypoint:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := setupProjectLocalImages(t, tc.flag)
			rec := localImagesRequest(t, e, "/v1/projects/scan", tc.source, map[string]string{
				"project_slug": "shop", "local_images": localImagesField(t, tc.images),
			})
			if rec.Code < 400 || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("scan: %d %s, want %q", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}

// The plan token binds the local-image list: an apply that adds a local image
// the reviewed plan did not show is stale.
func TestProjectLocalImages_ApplyMustMatchThePlan(t *testing.T) {
	e := setupProjectLocalImages(t, true)
	source := filesTarGz(t, localImagesProject)
	archive, _ := ociarchivetest.Canonical(t, 0)
	upload := stageProjectImage(t, e, "shop", "web", archive)
	scan := localImagesRequest(t, e, "/v1/projects/scan", source, map[string]string{"project_slug": "shop"})
	var plan api.PlanResponse
	if err := json.Unmarshal(scan.Body.Bytes(), &plan); err != nil || scan.Code != http.StatusOK {
		t.Fatalf("scan: %d %s", scan.Code, scan.Body.String())
	}
	apply := localImagesRequest(t, e, "/v1/projects", source, map[string]string{
		"project_slug": "shop", "plan_token": plan.PlanToken,
		"local_images": localImagesField(t, map[string]string{"web": upload}),
	})
	if apply.Code != http.StatusConflict || !strings.Contains(apply.Body.String(), "plan_token_stale") {
		t.Fatalf("apply: %d %s", apply.Code, apply.Body.String())
	}
}

// planAndApplyLocalImages scans and applies the project with uploads.
func planAndApplyLocalImages(t *testing.T, e apidserver.TestEnv, source []byte, uploads map[string]string) map[string]api.AppliedBuild {
	t.Helper()
	names := map[string]string{}
	for service := range uploads {
		names[service] = ""
	}
	scan := localImagesRequest(t, e, "/v1/projects/scan", source, map[string]string{
		"project_slug": "shop", "local_images": localImagesField(t, names),
	})
	var plan api.PlanResponse
	if err := json.Unmarshal(scan.Body.Bytes(), &plan); err != nil || scan.Code != http.StatusOK {
		t.Fatalf("scan: %d %s", scan.Code, scan.Body.String())
	}
	apply := localImagesRequest(t, e, "/v1/projects", source, map[string]string{
		"project_slug": "shop", "plan_token": plan.PlanToken, "local_images": localImagesField(t, uploads),
	})
	var applied api.ApplyResponse
	if err := json.Unmarshal(apply.Body.Bytes(), &applied); err != nil || apply.Code != http.StatusOK {
		t.Fatalf("apply: %d %s", apply.Code, apply.Body.String())
	}
	builds := map[string]api.AppliedBuild{}
	for _, b := range applied.Builds {
		builds[strings.TrimPrefix(b.Slug, "shop-")] = b
	}
	return builds
}

// thinArchive leaves out of full the layers base holds.
func thinArchive(t *testing.T, full []byte, base api.ImageBase) []byte {
	t.Helper()
	reuse := map[string]int64{}
	for _, l := range base.Layers {
		reuse[l.Digest] = l.Size
	}
	var thin bytes.Buffer
	if omitted, _, err := ociarchive.Thin(bytes.NewReader(full), &thin, reuse); err != nil || omitted == 0 {
		t.Fatalf("thin: omitted=%d err=%v", omitted, err)
	}
	return thin.Bytes()
}

// A redeploy stages only the layers a service's previous image lacks; the
// apply rebuilds the full archive from that app's image base, and refuses a
// thin upload its own base cannot fill.
func TestProjectLocalImages_ThinUploadReusesTheServiceImageBase(t *testing.T) {
	e := setupProjectLocalImages(t, true)
	source := filesTarGz(t, localImagesProject)
	apiV1, _ := ociarchivetest.CanonicalLayers(t, "os", "runtime", "api v1")
	webV1, _ := ociarchivetest.CanonicalLayers(t, "web base", "web v1")
	first := planAndApplyLocalImages(t, e, source, map[string]string{
		"api": stageProjectImage(t, e, "shop", "api", apiV1),
		"web": stageProjectImage(t, e, "shop", "web", webV1),
	})
	for service, b := range first {
		if b.Error != "" {
			t.Fatalf("first apply %s: %s", service, b.Error)
		}
	}
	apiBase := waitImageBase(t, e, first["api"].Slug)
	waitImageBase(t, e, first["web"].Slug)

	apiV2, apiV2Digest := ociarchivetest.CanonicalLayers(t, "os", "runtime", "api v2")
	// web's own base has no "os" layer, so a thin web archive built against
	// api's base cannot be filled.
	webV2, _ := ociarchivetest.CanonicalLayers(t, "os", "web v2")
	second := planAndApplyLocalImages(t, e, source, map[string]string{
		"api": stageProjectImageWith(t, e, api.ProjectImageUploadRequest{ProjectSlug: "shop", Workload: "api", ReuseImageBase: true}, thinArchive(t, apiV2, apiBase)),
		"web": stageProjectImageWith(t, e, api.ProjectImageUploadRequest{ProjectSlug: "shop", Workload: "web", ReuseImageBase: true}, thinArchive(t, webV2, apiBase)),
	})
	if b := second["api"]; b.Error != "" {
		t.Fatalf("thin api apply: %s", b.Error)
	}
	dep, err := (*e.Store()).DeploymentByID(t.Context(), second["api"].DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	if image := frameworkprofile.UploadedImageIn(dep.InferredProfile); image == nil || image.ManifestDigest != apiV2Digest {
		t.Fatalf("api deployed image = %+v, want %s", image, apiV2Digest)
	}
	if b := second["web"]; !strings.Contains(b.Error, "previous image changed") {
		t.Fatalf("thin web apply without a matching base: %+v", b)
	}
	// The rebuilt api image becomes its next base.
	deadline := time.Now().Add(10 * time.Second)
	for waitImageBase(t, e, first["api"].Slug).ManifestDigest != apiV2Digest {
		if time.Now().After(deadline) {
			t.Fatal("the rebuilt image did not replace the base")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
