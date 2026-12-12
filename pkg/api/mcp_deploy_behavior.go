package api

import "encoding/json"

// MCPDeployBehaviorSpec is the immutable, opt-in check on one source
// deployment. It contains synthetic fixture data, never a credential.
type MCPDeployBehaviorSpec struct {
	Endpoint string          `json:"endpoint"`
	Fixtures json.RawMessage `json:"fixtures"`
	SHA256   string          `json:"sha256"`
}

const MCPDeployBehaviorSpecMaxBytes = MCPBehaviorChecksMaxBytes + 4096
