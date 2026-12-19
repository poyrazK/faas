package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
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

// DeploymentResponseSHA256Evidence compares the exact complete response body.
type DeploymentResponseSHA256Evidence struct {
	DeploymentResponseEvidence
	Code string `json:"code"`
}

// EvaluateDeploymentResponseSHA256 compares the raw UTF-8 body carried by the
// response check. The caller validates the expected lowercase SHA-256.
func EvaluateDeploymentResponseSHA256(result DeploymentResponseCheckResult, expected string) DeploymentResponseSHA256Evidence {
	out := DeploymentResponseSHA256Evidence{
		DeploymentResponseEvidence: DeploymentResponseEvidence{HTTP2xx: result.HTTPStatus >= 200 && result.HTTPStatus < 300},
	}
	switch {
	case !out.HTTP2xx:
		out.ContentCheck, out.Code = "not_checked", "http_status"
	case result.BodyTruncated:
		out.ContentCheck, out.Code = "unavailable", "body_truncated"
	case fmt.Sprintf("%x", sha256.Sum256([]byte(result.Body))) != expected:
		out.ContentCheck, out.Code = "failed", "body_mismatch"
	default:
		out.ContentCheck, out.Code, out.Verified = "passed", "matched", true
	}
	return out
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
