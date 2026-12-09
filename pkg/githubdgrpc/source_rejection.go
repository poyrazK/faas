package githubdgrpc

import (
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// sourceRejectionPrefixes start every EnqueueBuild refusal of the commit's
// own files. apid writes them; githubd and apid both classify on them.
var sourceRejectionPrefixes = []string{
	"source manifest: ", "release command: ", "gregale.yaml settings: ",
	"build: ", "secret scan: ", "stateless contract: ",
}

// SourceRejection reports whether err is apid's EnqueueBuild refusal of the
// repository's own files and returns its reason without the "EnqueueBuild: "
// prefix. The same commit always gets the same answer, so a caller reports
// the reason instead of retrying. A secret scan reason names files, lines
// and providers, never the values.
func SourceRejection(err error) (string, bool) {
	var rejected interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &rejected) || rejected.GRPCStatus() == nil {
		return "", false
	}
	st := rejected.GRPCStatus()
	if st.Code() != codes.InvalidArgument {
		return "", false
	}
	reason := strings.TrimPrefix(st.Message(), "EnqueueBuild: ")
	for _, prefix := range sourceRejectionPrefixes {
		if strings.HasPrefix(reason, prefix) {
			return reason, true
		}
	}
	return "", false
}
