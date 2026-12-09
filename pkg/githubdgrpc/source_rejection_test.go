package githubdgrpc

import (
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestSourceRejection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		reason string
		ok     bool
	}{
		{name: "secret scan", err: status.Error(codes.InvalidArgument, "EnqueueBuild: secret scan: Secret-shaped values found in uploaded source: a.rs:1 (private_key_block)"),
			reason: "secret scan: Secret-shaped values found in uploaded source: a.rs:1 (private_key_block)", ok: true},
		{name: "wrapped", err: fmt.Errorf("apid enqueuer: EnqueueBuild: %w", status.Error(codes.InvalidArgument, "EnqueueBuild: build: no Dockerfile")),
			reason: "build: no Dockerfile", ok: true},
		{name: "manifest", err: status.Error(codes.InvalidArgument, "EnqueueBuild: source manifest: bad"), reason: "source manifest: bad", ok: true},
		{name: "release command", err: status.Error(codes.InvalidArgument, "EnqueueBuild: release command: bad"), reason: "release command: bad", ok: true},
		{name: "settings", err: status.Error(codes.InvalidArgument, "EnqueueBuild: gregale.yaml settings: bad"), reason: "gregale.yaml settings: bad", ok: true},
		{name: "stateless contract", err: status.Error(codes.InvalidArgument, "EnqueueBuild: stateless contract: bad"), reason: "stateless contract: bad", ok: true},
		{name: "githubd staging", err: status.Error(codes.InvalidArgument, "EnqueueBuild: source_path must end in .tar.gz (got \"x\")")},
		{name: "scanner unavailable", err: status.Error(codes.Unavailable, "EnqueueBuild: secret scan: down")},
		{name: "account hold", err: status.Error(codes.FailedPrecondition, "EnqueueBuild: account a is suspended")},
		{name: "not grpc", err: errors.New("secret scan: x")},
		{name: "nil", err: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reason, ok := SourceRejection(tc.err)
			if ok != tc.ok || reason != tc.reason {
				t.Fatalf("SourceRejection() = %q, %v; want %q, %v", reason, ok, tc.reason, tc.ok)
			}
		})
	}
}
