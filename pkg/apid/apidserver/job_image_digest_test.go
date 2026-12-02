package apidserver

import (
	"strings"
	"testing"
)

func TestValidateJobImageDigest(t *testing.T) {
	good := "busybox@sha256:" + strings.Repeat("a", 64)
	for _, ref := range []string{"alpine:3.20", "ghcr.io/example/worker:v1", good} {
		if prob := validateJobImageDigest(ref); prob != nil {
			t.Errorf("validateJobImageDigest(%q) = %v; want ok", ref, prob)
		}
	}
	for _, ref := range []string{"busybox@sha256:0000", "busybox@md5:abc", "busybox@"} {
		if validateJobImageDigest(ref) == nil {
			t.Errorf("validateJobImageDigest(%q) accepted a malformed digest", ref)
		}
	}
}
