package journeys

import (
	"strings"
	"testing"
)

// sandboxImage is a public image a session starts from, and what must work
// in it.
type sandboxImage struct {
	name, ref string
	install   string // installs a small package as root
	runtime   string // proves the image's own program runs
}

var sandboxImages = []sandboxImage{
	{"debian", "docker.io/library/debian:12-slim", aptInstallFile, "file --version"},
	{"ubuntu", "docker.io/library/ubuntu:22.04", aptInstallFile, "file --version"},
	{"python", "docker.io/library/python:3.10-slim-bookworm", aptInstallFile, "python3 -c 'import ssl, sqlite3; print(1)'"},
	{"node_alpine", "docker.io/library/node:20-alpine", "apk add --no-cache file", "node -e 'console.log(1)'"},
}

const aptInstallFile = "apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends file"

// Sessions started from ordinary public images behave as those images do
// under Docker (ADR-20261027090013 step 10, ADR-20261025111339). Terminal-Bench
// found both differences this looks for: files dated by the import, which
// stopped apt in older images, and a /tmp that refused hard links.
//
// An image unpacked by a release without a fix keeps the old behavior until
// it is unpacked again.
func TestSandboxImages(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbximg")}
	j.key = tg.scopedKey(t, "sandbox-images", "sandboxes:write")
	s := newStory(t)
	for _, image := range sandboxImages {
		s.check(image.name, func(t *testing.T) { j.imageBehaves(t, image) })
	}
}

func (j *sandboxJourney) imageBehaves(t *testing.T, image sandboxImage) {
	id := j.createSession(t, map[string]any{"preset": "", "image": image.ref, "network": map[string]any{"mode": "web"}})
	token := j.waitReady(t, id)
	for _, c := range []struct{ name, runAs, cmd, want string }{
		// The image's files are older than any session of this run.
		{"files keep their dates", "root", "find /usr/bin /usr/lib /lib -type f -mtime -1 2>/dev/null | wc -l | tr -d ' '", "0"},
		{"/tmp takes hard links and renames", "root",
			"cd /usr/local && echo 1 > gregale-a && ln gregale-a /tmp/gregale-b && mv gregale-a /tmp/gregale-c && [ /tmp/gregale-b -ef /tmp/gregale-c ] && echo linked", "linked"},
		{"/tmp is writable for the session user", "user", "echo 1 > /tmp/gregale-user && cat /tmp/gregale-user", "1"},
		{"a package installs", "root", "(" + image.install + ") > /tmp/install.log 2>&1 && echo installed || { tail -5 /tmp/install.log; exit 1; }", "installed"},
		{"the image's program runs", "user", "(" + image.runtime + ") > /dev/null && echo ran", "ran"},
	} {
		out := j.run(t, id, token, c.runAs, c.cmd)
		if got := strings.TrimSpace(out.Stdout); out.ExitCode != 0 || out.TimedOut || got != c.want {
			t.Errorf("%s: got %q (exit %d, timed out %t), want %q: %s", c.name, tail(got, 400), out.ExitCode, out.TimedOut, c.want, tail(out.Stderr, 300))
		}
	}
}
