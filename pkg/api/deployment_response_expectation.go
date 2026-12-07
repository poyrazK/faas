package api

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
)

// DeploymentResponseEvidence separates HTTP success from an optional content
// assertion. Neither field proves that this deployment serves public traffic.
type DeploymentResponseEvidence struct {
	HTTP2xx      bool   `json:"http_2xx"`
	ContentCheck string `json:"content_check"`
	Verified     bool   `json:"verified"`
}

// DeploymentResponseExpectation checks a whole JSON value. An omitted option
// preserves status-only verification; the JSON literal null is a real check.
type DeploymentResponseExpectation struct {
	value any
	set   bool
}

func ParseDeploymentResponseExpectation(expected string, supplied bool) (DeploymentResponseExpectation, error) {
	if !supplied {
		return DeploymentResponseExpectation{}, nil
	}
	if len(expected) > DeploymentResponseCheckMaxBodyBytes || !json.Valid([]byte(expected)) {
		return DeploymentResponseExpectation{}, errors.New("expected JSON must be one valid JSON value of at most 4096 bytes")
	}
	var value any
	d := json.NewDecoder(strings.NewReader(expected))
	d.UseNumber()
	if err := d.Decode(&value); err != nil {
		return DeploymentResponseExpectation{}, errors.New("could not parse expected JSON")
	}
	return DeploymentResponseExpectation{value: value, set: true}, nil
}

func (e DeploymentResponseExpectation) Evaluate(result DeploymentResponseCheckResult) DeploymentResponseEvidence {
	out := DeploymentResponseEvidence{
		HTTP2xx: result.HTTPStatus >= 200 && result.HTTPStatus < 300, ContentCheck: "not_requested",
	}
	if !e.set {
		out.Verified = out.HTTP2xx
		return out
	}
	out.ContentCheck = "not_checked"
	if !out.HTTP2xx {
		return out
	}
	out.ContentCheck = "unavailable"
	if result.BodyTruncated {
		return out
	}
	out.ContentCheck = "failed"
	if !json.Valid([]byte(result.Body)) {
		return out
	}
	var actual any
	d := json.NewDecoder(strings.NewReader(result.Body))
	d.UseNumber()
	if d.Decode(&actual) == nil && reflect.DeepEqual(e.value, actual) {
		out.ContentCheck, out.Verified = "passed", true
	}
	return out
}
