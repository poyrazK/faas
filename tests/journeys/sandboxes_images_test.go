package journeys

import (
	"strings"
	"testing"
)

// sandboxImage is a public image a session starts from, and what must work
// in it. The reference is a digest, so the image's build date is known and no
// file in it may be newer than the day after.
type sandboxImage struct {
	name, ref string
	dayAfter  string
	install   string // installs a small package as root
	runtime   string // proves the image's own program runs
}

// debian:12-slim, ubuntu:22.04, python:3.10-slim-bookworm and node:20-alpine.
var sandboxImages = []sandboxImage{
	{"debian", "docker.io/library/debian@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c", "2026-12-19", aptInstallFile, "file --version"},
	{"ubuntu", "docker.io/library/ubuntu@sha256:f8094bc50f643efc04935a4bc01e4050c7e117cfaefc6653c8215aa876f7762f", "2026-12-15", aptInstallFile, "file --version"},
	{"python", "docker.io/library/python@sha256:5be5aaecb962a41567bc8041f1e9e3432cb085b037fe057f9a562630b2e4b370", "2026-10-07", aptInstallFile, "python3 -c 'import ssl, sqlite3; print(1)'"},
	{"node_alpine", "docker.io/library/node@sha256:fb4cd12c85ee03686f6af5362a0b0d56d50c58a04632e6c0fb8363f609372293", "2026-04-16", "apk add --no-cache file", "node -e 'console.log(1)'"},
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
		// An import that dates files by itself shows however long ago it ran.
		{"files keep their dates", "root", "touch -d '" + image.dayAfter + " 00:00' /tmp/gregale-day && find /usr/bin /usr/lib /lib -type f -newer /tmp/gregale-day 2>/dev/null | wc -l | tr -d ' '", "0"},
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
