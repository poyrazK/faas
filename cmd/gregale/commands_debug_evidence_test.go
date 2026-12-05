package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDebugEvidencePointer(t *testing.T) {
	raw := []byte(`{"schema_version":"gregale.debug.verification-investigation/v1","a/b":{"~1":[null,9007199254740993]},"":true}`)
	source := debugVerificationEvidenceSource{Kind: "investigation"}
	for _, tc := range []struct {
		pointer, want string
	}{
		{"/a~1b/~01/0", "null"},
		{"/a~1b/~01/1", "9007199254740993"},
		{"/", "true"},
		{"/a~1b/~01/01", ""},
		{"/a~1b/~01/-", ""},
		{"/a~1b/~01/2", ""},
		{"/a~1b/~01/0/field", ""},
		{"/missing", ""},
		{"/a~2b", ""},
		{"a", ""},
	} {
		source.JSONPointer = tc.pointer
		tokens, err := debugEvidencePointerTokens(tc.pointer)
		if err != nil {
			if tc.want != "" {
				t.Errorf("%q: %v", tc.pointer, err)
			}
			continue
		}
		value, err := selectDebugEvidenceValue(raw, source, tokens)
		if tc.want == "" {
			if err == nil {
				t.Errorf("%q selected %+v", tc.pointer, value)
			}
			continue
		}
		selected, _ := json.Marshal(value)
		if err != nil || string(selected) != tc.want {
			t.Errorf("%q selected %s, want %s: %v", tc.pointer, selected, tc.want, err)
		}
	}
}

func TestDebugEvidenceRejectsUnsafeSource(t *testing.T) {
	source := debugVerificationEvidenceSource{
		debugVerificationArtifact: debugVerificationArtifact{Artifact: "../verification-source.json", SHA256: strings.Repeat("1", 64)},
		Kind:                      "verification_report", JSONPointer: "/summary",
	}
	raw, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseDebugEvidenceSource(string(raw)); err == nil {
		t.Fatal("accepted an artifact outside the incident directory")
	}
}

func TestDebugEvidenceSummaryKeepsValuesWhenASourceIsMissing(t *testing.T) {
	raw := []byte(`{"schema_version":"gregale.debug.verification-investigation/v1","request":{"summary":null}}`)
	available := debugVerificationArtifact{Artifact: "investigation-present.json", SHA256: debugVerificationIncidentDigest(raw)}
	missing := debugVerificationArtifact{Artifact: "investigation-missing.json", SHA256: strings.Repeat("1", 64)}
	summary := &debugVerificationEvidenceSummary{Findings: []debugVerificationEvidenceFinding{
		{Kind: "release_diff", Source: investigationEvidenceSource(missing, "/release_diff/summary")},
		{Kind: "retained_request", Source: investigationEvidenceSource(available, "/request/summary")},
	}}
	entries := resolveDebugEvidenceSummary(summary, map[string]debugIncidentArtifact{
		available.Artifact: {debugVerificationArtifact: available, data: raw},
	})
	if len(entries) != 2 || entries[0].Source.Artifact != missing.Artifact || entries[0].Error == "" || len(entries[0].Value) != 0 ||
		entries[1].Source.Artifact != available.Artifact || entries[1].Error != "" || string(entries[1].Value) != "null" {
		t.Fatalf("missing source hid a verified value: %+v", entries)
	}
}
