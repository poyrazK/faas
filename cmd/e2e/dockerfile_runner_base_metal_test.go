//go:build metal

// dockerfile_runner_base_metal_test.go — ADR-20261206194000 §2 acceptance: a
// Dockerfile that declares ARG GREGALE_RUNNER_NODE22 and builds
// FROM ${GREGALE_RUNNER_NODE22} deploys two-drive. The builder fills the
// argument with the node22 runner base, the deployment records node22 as its
// runtime_base, drive1 holds only what the Dockerfile added above that base,
// and the app serves when deployed and after a snapshot restore.
package e2e_test

import (
	"os"
	"testing"
	"time"
)

const dockerfileRunnerBody = "hello from faas (dockerfile on runner-node22)"

// dockerfileRunnerBaseFixture is a Node server built on the node22 runner base
// by name.
func dockerfileRunnerBaseFixture(t *testing.T) []byte {
	t.Helper()
	dockerfile := "# syntax=docker/dockerfile:1\n" +
		"ARG GREGALE_RUNNER_NODE22\n" +
		"FROM ${GREGALE_RUNNER_NODE22}\n" +
		"LABEL faas.build.token=\"" + time.Now().UTC().Format(time.RFC3339Nano) + "\"\n" +
		"WORKDIR /app\n" +
		"COPY server.js ./\n" +
		"EXPOSE 3000\n" +
		"CMD [\"node\", \"/app/server.js\"]\n"
	server := `require('http').createServer((req, res) => {
  res.writeHead(200, {'content-type': 'text/plain'});
  res.end('` + dockerfileRunnerBody + `\n');
}).listen(3000);
`
	return buildTarGz(t, map[string]string{
		"Dockerfile":       dockerfile,
		"server.js":        server,
		"faas-build-token": time.Now().UTC().Format(time.RFC3339Nano) + "\n",
	})
}

func TestDockerfileRunnerBaseMetal(t *testing.T) {
	app := newSharedRuntimeApp(t, "dfrunner", dockerfileRunnerBody)
	if app == nil {
		return
	}
	guestInit, err := os.Stat(os.Getenv("FAAS_GUEST_INIT"))
	if err != nil {
		t.Fatalf("stat FAAS_GUEST_INIT: %v", err)
	}
	// The layer is guest-init plus server.js; the runner base's Node (about
	// 100 MB) stays in drive0.
	limit := guestInit.Size() + 8<<20
	dep := app.deploy(t, dockerfileRunnerBaseFixture(t), "cccccccc-0000-4000-8000-000000000001", sharedBaseStallWindow, sharedBaseCeiling)
	if dep.RuntimeBase != "node22" {
		t.Fatalf("deployment runtime_base = %q, want node22", dep.RuntimeBase)
	}
	if dep.RootfsBytes <= 0 || dep.RootfsBytes > limit {
		t.Fatalf("app layer = %d bytes, want guest-init (%d) plus server.js, at most %d", dep.RootfsBytes, guestInit.Size(), limit)
	}
	app.park(t)
	app.wake(t, dockerfileRunnerBody, "restore")
	app.park(t)
	app.coldThenRestore(t, dep, dockerfileRunnerBody)
}
