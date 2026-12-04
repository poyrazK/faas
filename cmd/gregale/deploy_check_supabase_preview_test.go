package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type supabaseFixtureTransport func(*http.Request) (*http.Response, error)

func (f supabaseFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func supabasePreviewTestInput() supabasePreviewInput {
	ref := "fixtureaaa0000000000"
	makeToken := func(other string) string {
		data := fmt.Sprintf(`{"iss":"https://%s.supabase.co/auth/v1","sub":"00000000-0000-4000-8000-00000000000%s","role":"authenticated","exp":%d}`, ref, other, time.Now().Add(time.Hour).Unix())
		return "header." + base64.RawURLEncoding.EncodeToString([]byte(data)) + ".signature"
	}
	return supabasePreviewInput{"https://pr-42-example.gregale.app", ref, makeToken("a"), makeToken("b")}
}

func TestDeployCheckSupabasePreviewTwoUsers(t *testing.T) {
	input := supabasePreviewTestInput()
	for _, leak := range []bool{false, true} {
		probes := 0
		client := &http.Client{Transport: supabaseFixtureTransport(func(r *http.Request) (*http.Response, error) {
			probes++
			if r.URL.String() != input.origin+"/my-notes" || r.Method != "GET" {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
			}
			code, body := 401, "{}"
			switch r.Header.Get("Authorization") {
			case "Bearer " + input.tokenA:
				code, body = 200, `{"notes":[{"title":"Gregale fixture A"}]}`
			case "Bearer " + input.tokenB:
				code, body = 200, `{"notes":[{"title":"Gregale fixture B"}]}`
				if leak {
					body = `{"notes":[{"title":"Gregale fixture B"},{"title":"Gregale fixture A"}]}`
				}
			}
			return &http.Response{StatusCode: code, Header: http.Header{"Cache-Control": {"private, no-store"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})}
		evidence, err := checkSupabasePreview(context.Background(), client, input)
		if leak {
			if err == nil || !strings.Contains(err.Error(), "user B") || evidence.Verification != "" {
				t.Fatalf("cross-user row not caught: %+v %v", evidence, err)
			}
		} else if err != nil || evidence.Verification != "fixture_observed" || evidence.Anonymous != "denied" {
			t.Fatalf("verification failed: %+v %v", evidence, err)
		}
		if probes != 3 {
			t.Fatalf("expected three requests, got %d", probes)
		}
	}
}

func TestDeployCheckSupabasePreviewRejectsBadTargetBeforeRequest(t *testing.T) {
	client := &http.Client{Transport: supabaseFixtureTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("bad verification config should never send HTTP requests")
		return nil, nil
	})}
	for _, edit := range []func(*supabasePreviewInput){
		func(i *supabasePreviewInput) { i.origin = "https://production.gregale.app" },
		func(i *supabasePreviewInput) { i.origin = "https://pr-42-x.gregale.app.example.org" },
		func(i *supabasePreviewInput) { i.origin = i.origin + ":443" },
		func(i *supabasePreviewInput) { i.origin = i.origin + "/?unexpected=1" },
		func(i *supabasePreviewInput) { i.stagingRef = "production0000000000" },
		func(i *supabasePreviewInput) { i.tokenB = i.tokenA },
	} {
		input := supabasePreviewTestInput()
		edit(&input)
		if _, err := checkSupabasePreview(context.Background(), client, input); err == nil {
			t.Fatal("bad target passed validation")
		}
	}
}

func TestDeployCheckSupabasePreviewDoesNotFollowRedirect(t *testing.T) {
	input := supabasePreviewTestInput()
	probes := 0
	client := &http.Client{Transport: supabaseFixtureTransport(func(r *http.Request) (*http.Response, error) {
		probes++
		if probes == 1 {
			return &http.Response{StatusCode: 401, Body: http.NoBody, Request: r}, nil
		}
		if probes > 2 {
			t.Fatal("followed redirect from the preview, risking disclosure of a user token")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {input.origin + "/unexpected"}}, Body: http.NoBody, Request: r}, nil
	})}
	if evidence, err := checkSupabasePreview(context.Background(), client, input); err == nil || evidence.Verification != "" || probes != 2 {
		t.Fatalf("redirect was not rejected: %+v %v (%d requests)", evidence, err, probes)
	}
}
