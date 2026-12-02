package api

import "testing"

func TestDeploymentResponseExpectation(t *testing.T) {
	cases := []struct {
		name, expected, body, check string
		http                        int
		truncated, verified         bool
	}{
		{"legacy", "", "text", "not_requested", 204, false, true},
		{"keys reordered", `{"a":1,"b":[2]}`, `{ "b":[2], "a":1 }`, "passed", 200, false, true},
		{"wrong 200", `{"result":"expected"}`, `{"result":"wrong"}`, "failed", 200, false, false},
		{"large distinct integers", "9007199254740992", "9007199254740993", "failed", 200, false, false},
		{"additional field", `{"ok":true}`, `{"ok":true,"other":1}`, "failed", 200, false, false},
		{"truncated", "null", "null", "unavailable", 200, true, false},
		{"server failure", "null", "null", "not_checked", 503, false, false},
		{"multiple values", "null", "null null", "failed", 200, false, false},
		{"null", "null", "null", "passed", 200, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, err := ParseDeploymentResponseExpectation(c.expected, c.expected != "")
			if err != nil {
				t.Fatal(err)
			}
			got := e.Evaluate(DeploymentResponseCheckResult{HTTPStatus: c.http, Body: c.body, BodyTruncated: c.truncated})
			if got.Verified != c.verified || got.ContentCheck != c.check || got.HTTP2xx != (c.http/100 == 2) {
				t.Fatalf("got %+v", got)
			}
		})
	}
	for _, invalid := range []string{"", " ", "{} {}"} {
		if _, err := ParseDeploymentResponseExpectation(invalid, true); err == nil {
			t.Fatalf("accepted invalid JSON %q", invalid)
		}
	}
}
