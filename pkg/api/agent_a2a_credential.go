package api

// ValidA2ACredentialValue is a credential Gregale can send to an outside A2A
// agent in a header: 1 to AgentA2ACredentialMaxBytes of printable ASCII.
func ValidA2ACredentialValue(v string) bool {
	if len(v) == 0 || len(v) > AgentA2ACredentialMaxBytes {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return false
		}
	}
	return true
}
