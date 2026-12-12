package state

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestJobArtifactCapabilityRoundTrip(t *testing.T) {
	now := time.Now()
	c := &ObjectURLCapability{
		Request:     api.ObjectSignRequest{Method: http.MethodGet, Key: "result", ExpiresIn: 60},
		ExpiresAt:   now.Add(time.Minute),
		JobArtifact: &ObjectURLJobArtifact{SizeBytes: 3, SHA256: strings.Repeat("a", 64)},
	}
	data, err := objectURLRequestJSON(c)
	if err != nil {
		t.Fatal(err)
	}
	got, err := objectURLCapabilityFromJSON(data, "", "", c.ExpiresAt)
	if err != nil || got.JobArtifact == nil || *got.JobArtifact != *c.JobArtifact {
		t.Fatalf("proof did not survive persisted capability: %v, %v", got, err)
	}
	copy := got.Clone()
	copy.JobArtifact.SizeBytes++
	if got.JobArtifact.SizeBytes != 3 {
		t.Fatal("cloning a capability shared mutable proof")
	}
	for _, edit := range []func(*ObjectURLCapability){
		func(c *ObjectURLCapability) { c.JobArtifact.SizeBytes = -1 },
		func(c *ObjectURLCapability) { c.JobArtifact.SizeBytes = api.JobArtifactVerificationMaxBytes + 1 },
		func(c *ObjectURLCapability) { c.JobArtifact.SHA256 = "invalid" },
		func(c *ObjectURLCapability) { c.Request.Method = http.MethodHead },
	} {
		next := c.Clone()
		edit(next)
		if _, err := objectURLRequestJSON(next); err == nil {
			t.Fatal("invalid job proof persisted")
		}
	}
}
