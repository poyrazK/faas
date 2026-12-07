// adr: 20261206120000
package imaged

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestApplyAppLifecycleCopiesConfigFiles(t *testing.T) {
	files := []api.ConfigFile{{Target: "/etc/nginx/nginx.conf", Mode: 0o440, Content: []byte("server {}")}}
	app := state.App{Manifest: state.AppManifest{ProjectConfigFiles: files}}
	manifest := applyAppLifecycle(api.AppManifest{Entrypoint: []string{"/app"}}, app)
	if !reflect.DeepEqual(manifest.ConfigFiles, files) {
		t.Fatalf("config files = %+v, want %+v", manifest.ConfigFiles, files)
	}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("manifest invalid: %v", err)
	}
	files[0].Content[0] = 'X'
	if string(manifest.ConfigFiles[0].Content) != "server {}" {
		t.Fatal("manifest shares the app's content")
	}
	// The app is the source of truth: an image cannot declare its own.
	image := api.AppManifest{Entrypoint: []string{"/app"}, ConfigFiles: []api.ConfigFile{{Target: "/x"}}}
	if got := applyAppLifecycle(image, state.App{}).ConfigFiles; got != nil {
		t.Fatalf("image-declared config files kept: %+v", got)
	}
}

func TestLayerContentKeyCoversConfigFiles(t *testing.T) {
	a := api.AppManifest{Entrypoint: []string{"/app"}, ConfigFiles: []api.ConfigFile{{Target: "/a", Content: []byte("1")}}}
	b := a
	b.ConfigFiles = []api.ConfigFile{{Target: "/a", Content: []byte("2")}}
	ka, _ := json.Marshal(layerContentManifest(a))
	kb, _ := json.Marshal(layerContentManifest(b))
	if string(ka) == string(kb) {
		t.Fatal("a changed config keeps the layer reuse key")
	}
	// Order and an explicit default mode do not change the layer.
	x, y := api.ConfigFile{Target: "/x", Content: []byte("1")}, api.ConfigFile{Target: "/y", Mode: api.ConfigFileDefaultMode}
	c, d := a, a
	c.ConfigFiles = []api.ConfigFile{x, y}
	d.ConfigFiles = []api.ConfigFile{{Target: "/y"}, x}
	kc, _ := json.Marshal(layerContentManifest(c))
	kd, _ := json.Marshal(layerContentManifest(d))
	if string(kc) != string(kd) {
		t.Fatal("reordered configs change the layer reuse key")
	}
}
