// adr: 20261205140000
package secretd_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/secretd"
)

// ProjectRegistryCredential implements secretd.RegistryCheckStore; project
// credentials sit in registries under "project:<id>".
func (f *fakeStore) ProjectRegistryCredential(_ context.Context, _, projectID, registry string) (string, []byte, error) {
	c, ok := f.registries[[2]string{"project:" + projectID, registry}]
	if !ok {
		return "", nil, secretd.ErrUnknownRegistryCredential
	}
	return c.username, c.sealed, nil
}

// newCheckRegistry serves team/app:v1 to robot:s3cret over Basic auth, with
// a well-formed digest, and 404 for any other tag.
func newCheckRegistry(t *testing.T) *httptest.Server {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if user, pass, ok := req.BasicAuth(); !ok || user != "robot" || pass != "s3cret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if req.URL.Path != "/v2/team/app/manifests/v1" {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Docker-Content-Digest", "sha256:"+strings.Repeat("a", 64))
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		_, _ = w.Write([]byte(`{"schemaVersion":2}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A deploy's check resolves each image with the credential its pull would
// use (the deploy's own, the app's, the project's, none) and reports only the
// registry's answer; only apid's registry-check leaf may ask.
func TestCheckRegistryImages(t *testing.T) {
	srv := newCheckRegistry(t)
	host := strings.TrimPrefix(srv.URL, "https://")
	f := newFixture(t, 0)
	build, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secretbox.SealBytes(build.Recipient(), secretd.RegistryCredentialNamespace, []byte("s3cret"), 0)
	if err != nil {
		t.Fatal(err)
	}
	f.server.WithRegistryHTTPClient(srv.Client()).WithBuildIdentities([]*agekey.Identity{build})
	image := host + "/team/app:v1"
	check := func(req *secretdpb.CheckRegistryImagesRequest) (secretdpb.RegistryImageStatus, codes.Code) {
		resp, err := f.server.CheckRegistryImages(f.ctx, req)
		if err != nil {
			return 0, status.Code(err)
		}
		if len(resp.GetResults()) != 1 || resp.GetResults()[0].GetService() != "web" {
			t.Fatalf("results = %v", resp.GetResults())
		}
		return resp.GetResults()[0].GetStatus(), codes.OK
	}
	req := func(app string, creds ...*secretdpb.RegistryCheckCredential) *secretdpb.CheckRegistryImagesRequest {
		return &secretdpb.CheckRegistryImagesRequest{AccountId: "acct-a", ProjectId: "p1",
			Images: []*secretdpb.RegistryImageCheck{{Service: "web", Image: image, AppId: app}}, Credentials: creds}
	}

	if _, code := check(req("")); code != codes.PermissionDenied {
		t.Fatalf("a compute node's check = %v, want PermissionDenied", code)
	}
	f.caller = pki.ApidRegistryCheckClient
	if got, _ := check(req("")); got != secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_REFUSED {
		t.Fatalf("anonymous pull of a private image = %v, want REFUSED", got)
	}
	inline := &secretdpb.RegistryCheckCredential{Registry: host, Username: "robot", Password: "s3cret"}
	if got, _ := check(req("", inline)); got != secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_PULLABLE {
		t.Fatalf("with the deploy's credential = %v, want PULLABLE", got)
	}
	wrong := &secretdpb.RegistryCheckCredential{Registry: host, Username: "robot", Password: "nope"}
	if got, _ := check(req("", wrong)); got != secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_REFUSED {
		t.Fatalf("with a wrong credential = %v, want REFUSED", got)
	}
	f.store.registries = map[[2]string]fakeRegistryCredential{{"project:p1", host}: {username: "robot", sealed: sealed}}
	if got, _ := check(req("")); got != secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_PULLABLE {
		t.Fatalf("with the project's credential = %v, want PULLABLE", got)
	}
	f.store.registries = map[[2]string]fakeRegistryCredential{{"app-a", host}: {username: "robot", sealed: sealed}}
	if got, _ := check(req("app-a")); got != secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_PULLABLE {
		t.Fatalf("with the app's credential = %v, want PULLABLE", got)
	}
	missing := req("app-a")
	missing.Images[0].Image = host + "/team/app:v2"
	if got, _ := check(missing); got != secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_NOT_FOUND {
		t.Fatalf("a tag the registry does not serve = %v, want NOT_FOUND", got)
	}
	unreachable := req("")
	unreachable.Images[0].Image = "127.0.0.1:1/team/app:v1"
	if got, _ := check(unreachable); got != secretdpb.RegistryImageStatus_REGISTRY_IMAGE_STATUS_UNKNOWN {
		t.Fatalf("an unreachable registry = %v, want UNKNOWN", got)
	}
	if _, code := check(&secretdpb.CheckRegistryImagesRequest{}); code != codes.InvalidArgument {
		t.Fatalf("no account = %v", code)
	}
}
