package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPreviewCommentTools(t *testing.T) {
	comment := api.PreviewComment{ID: "c1", App: "shop", PullRequest: 42, State: api.PreviewCommentOpen, Body: "Too red", Author: "Grace", External: true, Page: "/cart", Selector: "#pay"}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop":
			_ = enc.Encode(api.AppResponse{ID: "app-one", Slug: "shop"})
		case "GET /v1/apps/shop/preview-comments":
			list := api.PreviewCommentList{Comments: []api.PreviewComment{comment}}
			if r.URL.Query().Get("state") == "" {
				list.Comments = append(list.Comments, comment)
			}
			_ = enc.Encode(list)
		case "PATCH /v1/apps/shop/preview-comments/c1":
			var req api.UpdatePreviewCommentRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			out := comment
			out.State = req.State
			_ = enc.Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Toolsets: []string{ToolsetRelease}, AllowWrites: true, AllowedApps: map[string]string{"shop": "app-one"}}
	cs, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	for args, want := range map[listPreviewCommentsArgs]int{{App: "shop", PullRequest: 42}: 1, {App: "shop", All: true}: 2} {
		if got := callTool(t, ctx, cs, listPreviewCommentsTool, args, false); strings.Count(string(got["comments"]), "Too red") != want {
			t.Errorf("%+v: comments = %s", args, got["comments"])
		}
	}
	for args, want := range map[updatePreviewCommentArgs]string{{App: "shop", CommentID: "c1"}: `"resolved"`, {App: "shop", CommentID: "c1", Reopen: true}: `"open"`} {
		if got := callTool(t, ctx, cs, updatePreviewCommentsTool, args, false); string(got["state"]) != want {
			t.Errorf("%+v: state = %s", args, got["state"])
		}
	}
	for _, tc := range []struct {
		tool, code string
		args       any
	}{
		{listPreviewCommentsTool, "invalid_argument", listPreviewCommentsArgs{App: "shop", PullRequest: -1}},
		{listPreviewCommentsTool, "invalid_response", listPreviewCommentsArgs{App: "shop", PullRequest: 7}},
		{updatePreviewCommentsTool, "invalid_argument", updatePreviewCommentArgs{App: "shop"}},
	} {
		if view := callTool(t, ctx, cs, tc.tool, tc.args, true); string(view["code"]) != `"`+tc.code+`"` {
			t.Errorf("%s %+v: code %s", tc.tool, tc.args, view["code"])
		}
	}
}
