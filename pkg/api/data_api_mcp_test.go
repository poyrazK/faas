package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDataAPIMCPRequestValidate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		route string
		req   DataAPIMCPRequest
		ok    bool
	}{
		{"schema", "read", DataAPIMCPRequest{Operation: DataAPIMCPSchema}, true},
		{"schema with relation", "read", DataAPIMCPRequest{Operation: DataAPIMCPSchema, Relation: "notes"}, false},
		{"select", "read", DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "notes", Query: "select=id&done=eq.false"}, true},
		{"select on the write route", "write", DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "notes"}, false},
		{"select with a body", "read", DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "notes", Body: json.RawMessage(`{}`)}, false},
		{"relation with a slash", "read", DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "notes/../x"}, false},
		{"upper-case schema", "read", DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "notes", Schema: "API"}, false},
		{"query with a fragment", "read", DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "notes", Query: "a=b#c"}, false},
		{"long query", "read", DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "notes", Query: "a=" + strings.Repeat("b", DataAPIMCPQueryMaxBytes)}, false},
		{"read rpc", "read", DataAPIMCPRequest{Operation: DataAPIMCPReadRPC, Function: "search", Query: "q=x"}, true},
		{"rpc naming a relation", "read", DataAPIMCPRequest{Operation: DataAPIMCPReadRPC, Relation: "notes"}, false},
		{"insert", "write", DataAPIMCPRequest{Operation: DataAPIMCPInsert, Relation: "notes", Body: json.RawMessage(`[{"title":"a"}]`)}, true},
		{"insert without rows", "write", DataAPIMCPRequest{Operation: DataAPIMCPInsert, Relation: "notes"}, false},
		{"insert with bad JSON", "write", DataAPIMCPRequest{Operation: DataAPIMCPInsert, Relation: "notes", Body: json.RawMessage(`{`)}, false},
		{"upsert", "write", DataAPIMCPRequest{Operation: DataAPIMCPInsert, Relation: "notes", Body: json.RawMessage(`{}`), Upsert: true}, true},
		{"upsert on update", "write", DataAPIMCPRequest{Operation: DataAPIMCPUpdate, Relation: "notes", Body: json.RawMessage(`{}`), Query: "id=eq.1", Upsert: true}, false},
		{"update", "write", DataAPIMCPRequest{Operation: DataAPIMCPUpdate, Relation: "notes", Body: json.RawMessage(`{"done":true}`), Query: "id=eq.1"}, true},
		{"update with or filter", "write", DataAPIMCPRequest{Operation: DataAPIMCPUpdate, Relation: "notes", Body: json.RawMessage(`{"done":true}`), Query: "or=(id.eq.1,id.eq.2)"}, true},
		{"update without a filter", "write", DataAPIMCPRequest{Operation: DataAPIMCPUpdate, Relation: "notes", Body: json.RawMessage(`{"done":true}`), Query: "select=id&limit=5"}, false},
		{"write rpc without arguments", "write", DataAPIMCPRequest{Operation: DataAPIMCPWriteRPC, Function: "archive"}, true},
		{"delete", "delete", DataAPIMCPRequest{Operation: DataAPIMCPDelete, Relation: "notes", Query: "id=eq.1"}, true},
		{"delete on the write route", "write", DataAPIMCPRequest{Operation: DataAPIMCPDelete, Relation: "notes", Query: "id=eq.1"}, false},
		{"delete without a filter", "delete", DataAPIMCPRequest{Operation: DataAPIMCPDelete, Relation: "notes"}, false},
		{"unknown operation", "read", DataAPIMCPRequest{Operation: "drop", Relation: "notes"}, false},
		{"sign a file", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: "alice/q4 report.pdf"}, true},
		{"sign with options", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: "a.pdf", Body: json.RawMessage(`{"expires_in":86400,"download":true}`)}, true},
		{"sign on the write route", "write", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: "a.pdf"}, false},
		{"sign without a file", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads"}, false},
		{"sign a bad bucket", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "Up/loads", File: "a.pdf"}, false},
		{"sign a dot-dot segment", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: "a/../b.pdf"}, false},
		{"sign an empty segment", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: "a//b.pdf"}, false},
		{"sign a backslash", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: `a\b.pdf`}, false},
		{"sign a control character", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: "a\nb.pdf"}, false},
		{"sign a name too long", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: strings.Repeat("a", 1025)}, false},
		{"sign with an array body", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: "a.pdf", Body: json.RawMessage(`[]`)}, false},
		{"sign with a relation", "read", DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: "a.pdf", Relation: "notes"}, false},
		{"bucket on a select", "read", DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "notes", Bucket: "uploads"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.req.Validate(tc.route); (err == nil) != tc.ok {
				t.Fatalf("Validate(%s) error = %v, want ok=%v", tc.route, err, tc.ok)
			}
		})
	}
}

func TestDataAPIMCPRequestMethodAndPath(t *testing.T) {
	for _, tc := range []struct {
		req          DataAPIMCPRequest
		method, path string
	}{
		{DataAPIMCPRequest{Operation: DataAPIMCPSchema}, "GET", "/openapi.json"},
		{DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "notes"}, "GET", "/rest/v1/notes"},
		{DataAPIMCPRequest{Operation: DataAPIMCPReadRPC, Function: "search"}, "GET", "/rest/v1/rpc/search"},
		{DataAPIMCPRequest{Operation: DataAPIMCPInsert, Relation: "notes"}, "POST", "/rest/v1/notes"},
		{DataAPIMCPRequest{Operation: DataAPIMCPUpdate, Relation: "notes"}, "PATCH", "/rest/v1/notes"},
		{DataAPIMCPRequest{Operation: DataAPIMCPWriteRPC, Function: "archive"}, "POST", "/rest/v1/rpc/archive"},
		{DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "uploads", File: "alice/q4 report#1?.pdf"}, "POST", "/storage/v1/sign/uploads/alice/q4%20report%231%3F.pdf"},
		{DataAPIMCPRequest{Operation: DataAPIMCPDelete, Relation: "notes"}, "DELETE", "/rest/v1/notes"},
	} {
		if got := tc.req.HTTPMethod(); got != tc.method {
			t.Fatalf("%s method = %s, want %s", tc.req.Operation, got, tc.method)
		}
		if got := tc.req.Path(); got != tc.path {
			t.Fatalf("%s path = %s, want %s", tc.req.Operation, got, tc.path)
		}
	}
}

func TestDataAPIMCPSettingsRequestValidate(t *testing.T) {
	key := "gdsk_" + strings.Repeat("A", 43)
	for _, tc := range []struct {
		req DataAPIMCPSettingsRequest
		ok  bool
	}{
		{DataAPIMCPSettingsRequest{Key: key}, true},
		{DataAPIMCPSettingsRequest{Key: key, Subject: "agent@example.com"}, true},
		{DataAPIMCPSettingsRequest{Key: "gdsk_short"}, false},
		{DataAPIMCPSettingsRequest{Key: key, Subject: "a\nb"}, false},
		{DataAPIMCPSettingsRequest{Key: key, Subject: strings.Repeat("s", DataAPIMCPSubjectMaxBytes+1)}, false},
	} {
		if err := tc.req.Validate(); (err == nil) != tc.ok {
			t.Fatalf("Validate(%q) error = %v, want ok=%v", tc.req.Subject, err, tc.ok)
		}
	}
}
