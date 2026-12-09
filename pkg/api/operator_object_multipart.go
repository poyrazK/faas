package api

import (
	"math"
	"regexp"
)

const (
	OperatorMultipartRecoveryDefaultLimit = 50
	OperatorMultipartRecoveryMaxLimit     = 100
	OperatorMultipartRecoveryMaxOffset    = math.MaxInt32 - OperatorMultipartRecoveryMaxLimit
)

var operatorMultipartBackendID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

func ValidOperatorMultipartBackendID(id string) bool {
	return operatorMultipartBackendID.MatchString(id)
}

func ValidOperatorMultipartRetryOperation(operation string) bool {
	switch operation {
	case "initiating", "completing", "completing_conditional", "aborting":
		return true
	default:
		return false
	}
}

// MultipartRecoveryErrorCode maps stored retry reasons to a bounded set.
func MultipartRecoveryErrorCode(code string) string {
	switch code {
	case "temporary", "configuration", "invalid", "conflict", "protected", "cleanup_pending":
		return code
	default:
		return "other"
	}
}
