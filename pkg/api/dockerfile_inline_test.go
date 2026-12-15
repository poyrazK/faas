// adr: 20261207190000
package api

import (
	"strings"
	"testing"
)

func TestDockerfileBuildInline(t *testing.T) {
	inline := &DockerfileBuildOptions{Inline: "FROM alpine\nRUN echo hi\n"}
	if inline.IsZero() {
		t.Fatal("options with only an inline Dockerfile are not zero")
	}
	if got := inline.InlineDockerfile(); got != inline.Inline {
		t.Fatalf("InlineDockerfile = %q", got)
	}
	if got := (*DockerfileBuildOptions)(nil).InlineDockerfile(); got != "" {
		t.Fatalf("nil InlineDockerfile = %q", got)
	}
	if clone := inline.Clone(); clone.Inline != inline.Inline {
		t.Fatalf("Clone dropped Inline: %+v", clone)
	}
	if inline.SHA256() == (&DockerfileBuildOptions{Inline: "FROM busybox\n"}).SHA256() {
		t.Fatal("SHA256 ignores the inline Dockerfile")
	}
	if err := inline.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	for _, tc := range []struct{ name, inline, want string }{
		{"too large", "FROM alpine\n" + strings.Repeat("#", DockerfileInlineMaxBytes), "the limit is 65536"},
		{"NUL", "FROM alpine\x00", "must not contain NUL"},
		{"blank", " \n\t", "is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := (&DockerfileBuildOptions{Inline: tc.inline}).Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want %q", err, tc.want)
			}
		})
	}
}
