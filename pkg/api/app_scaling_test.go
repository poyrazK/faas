// adr: 20261104104521
package api

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestApplyAppScalingServingDeploymentID(t *testing.T) {
	revision, ram := int64(0), 512
	request := ApplyAppScalingRequest{
		RequestID: uuid.NewString(), ExpectedAppID: uuid.NewString(),
		ExpectedRevision: &revision, RAMMB: &ram,
	}
	if problem := request.Validate(); problem != nil {
		t.Fatalf("optional deployment ID rejected: %v", problem)
	}
	id := uuid.NewString()
	request.ExpectedCurrentDeploymentID = strings.ReplaceAll(id, "-", "")
	if problem := request.Validate(); problem != nil || request.ExpectedCurrentDeploymentID != id {
		t.Fatalf("deployment ID normalization: %q, %v", request.ExpectedCurrentDeploymentID, problem)
	}
	for _, bad := range []string{"invalid", uuid.Nil.String()} {
		request.ExpectedCurrentDeploymentID = bad
		if request.Validate() == nil {
			t.Errorf("accepted invalid deployment ID %q", bad)
		}
	}
}
