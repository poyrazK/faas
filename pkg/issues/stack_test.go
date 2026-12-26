package issues

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const asyncNodeStack = `Error: boom
    at async file:///app/report.mjs:9:3
    at async run (file:///app/run.mjs:4:1)
    at async node:internal/modules/esm/loader:650:26
    at async /app/node_modules/lib/index.js:2:7
    at async Promise.all (index 0)`

func TestParseStackReadsAnonymousAsyncNodeFrames(t *testing.T) {
	want := []api.IssueFrame{
		{File: "file:///app/report.mjs", Line: 9, InApp: true},
		{File: "file:///app/run.mjs", Function: "async run", Line: 4, InApp: true},
		{File: "node:internal/modules/esm/loader", Line: 650},
		{File: "/app/node_modules/lib/index.js", Line: 2},
	}
	if got := ParseStack(asyncNodeStack); !slices.Equal(got, want) {
		t.Errorf("frames = %+v, want %+v", got, want)
	}
}

func TestInferFrameOrderAcceptsFramesStoredWithAsyncInTheFile(t *testing.T) {
	stored := ParseStack(asyncNodeStack)
	stored[0].File = "async " + stored[0].File
	stored[3].File = "async " + stored[3].File
	if _, order := inferFrameOrder(stored, asyncNodeStack); order != "newest-first" {
		t.Errorf("order = %q, want newest-first", order)
	}
}
