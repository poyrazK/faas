package githubd

import (
	"testing"
)

func TestWebhookDeliveryMetadataProjectsSafeIdentity(t *testing.T) {
	push := []byte(`{"ref":"refs/heads/main","after":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","repository":{"full_name":"acme/api"},"installation":{"id":42}}`)
	installID, repo, sha, ref := webhookDeliveryMetadata("push", push)
	if ref != "refs/heads/main" || installID != 42 || repo != "acme/api" || sha != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("metadata = (%d, %q, %q, %q)", installID, repo, sha, ref)
	}

	if installID, repo, sha, ref := webhookDeliveryMetadata("push", []byte(`not-json`)); installID != 0 || repo != "" || sha != "" || ref != "" {
		t.Fatalf("malformed metadata = (%d, %q, %q), want empty", installID, repo, sha)
	}
}
