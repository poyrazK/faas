package jobprefix_test

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/jobprefix"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	appID    = "11111111-1111-4111-8111-111111111111"
	bucketID = "22222222-2222-4222-8222-222222222222"
)

func TestParseURI(t *testing.T) {
	for _, tc := range []struct {
		uri, prefix string
		ok          bool
	}{
		{"obj://" + appID + "/" + bucketID + "/photos/", "photos/", true},
		{"obj://" + appID + "/" + bucketID + "/", "", true},
		{"obj://" + appID + "/" + bucketID, "", true},
		{"obj://" + appID + "/" + bucketID + "/a/../b", "", false},
		{"obj://not-a-uuid/" + bucketID + "/x", "", false},
		{"s3://" + appID + "/" + bucketID + "/x", "", false},
		{"obj://" + appID + "/" + bucketID + "/x%2Fy", "", false},
	} {
		_, _, prefix, err := jobprefix.ParseURI(tc.uri)
		if (err == nil) != tc.ok || tc.ok && prefix != tc.prefix {
			t.Errorf("%s: prefix %q err %v", tc.uri, prefix, err)
		}
	}
}

func TestResolve(t *testing.T) {
	uri := jobprefix.URI(appID, bucketID, "in/")
	neg, one, two := int64(-1), int64(1), int64(2)
	for _, tc := range []struct {
		name string
		in   api.JobPrefixInput
		job  bool
		ok   bool
	}{
		{"defaults", api.JobPrefixInput{URI: uri}, false, true},
		{"incremental on a run", api.JobPrefixInput{URI: uri, Incremental: true}, false, false},
		{"incremental on a job", api.JobPrefixInput{URI: uri, Incremental: true}, true, true},
		{"negative size", api.JobPrefixInput{URI: uri, MinSize: &neg}, false, false},
		{"min over max", api.JobPrefixInput{URI: uri, MinSize: &two, MaxSize: &one}, false, false},
		{"per task too large", api.JobPrefixInput{URI: uri, PerTask: api.JobPrefixMaxObjectsPerTask + 1}, false, false},
		{"bad glob", api.JobPrefixInput{URI: uri, Include: []string{"[abc"}}, false, false},
		{"template without literal", api.JobPrefixInput{URI: uri, SkipIfExists: "{key}"}, false, false},
		{"template unknown placeholder", api.JobPrefixInput{URI: uri, SkipIfExists: "out/{size}"}, false, false},
		{"output prefix with slash", api.JobPrefixInput{URI: uri, OutputPrefix: "/out"}, false, false},
		{"full", api.JobPrefixInput{URI: uri, Include: []string{"**/*.png"}, SkipIfExists: "thumbs/{dir}{stem}.webp", PerTask: 10, OutputPrefix: "thumbs/", Presign: true}, false, true},
	} {
		spec, err := jobprefix.Resolve(tc.in, tc.job)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err %v", tc.name, err)
			continue
		}
		if err != nil && !errors.Is(err, jobprefix.ErrInvalid) {
			t.Errorf("%s: error does not wrap ErrInvalid: %v", tc.name, err)
		}
		if tc.ok && (spec.AppID != appID || spec.BucketID != bucketID || spec.Prefix != "in/" || spec.PerTask < 1) {
			t.Errorf("%s: spec %+v", tc.name, spec)
		}
	}
}

func TestGlob(t *testing.T) {
	for _, tc := range []struct {
		glob, rel string
		want      bool
	}{
		{"*.png", "cat.png", true},
		{"*.png", "a/cat.png", false},
		{"**/*.png", "cat.png", true},
		{"**/*.png", "a/b/cat.png", true},
		{"**", "a/b", true},
		{"a/?.txt", "a/b.txt", true},
		{"a/?.txt", "a/bc.txt", false},
		{"[!a]*", "b1", true},
		{"[!a]*", "a1", false},
		{"img.(1)", "img.(1)", true},
	} {
		g, err := jobprefix.CompileGlob(tc.glob)
		if err != nil {
			t.Fatalf("%s: %v", tc.glob, err)
		}
		if got := g.Match(tc.rel); got != tc.want {
			t.Errorf("%s ~ %s = %v, want %v", tc.glob, tc.rel, got, tc.want)
		}
	}
}

func TestTemplateRender(t *testing.T) {
	tpl, err := jobprefix.ParseTemplate("thumbs/{dir}{stem}.webp")
	if err != nil {
		t.Fatal(err)
	}
	if got := tpl.Render("2024/cat.png"); got != "thumbs/2024/cat.webp" {
		t.Errorf("render = %q", got)
	}
	if tpl.LiteralPrefix() != "thumbs/" {
		t.Errorf("literal = %q", tpl.LiteralPrefix())
	}
	all, _ := jobprefix.ParseTemplate("o/{key}|{dir}|{name}|{stem}|{ext}")
	if got := all.Render("a/b.tar.gz"); got != "o/a/b.tar.gz|a/|b.tar.gz|b.tar|.gz" {
		t.Errorf("render all = %q", got)
	}
}

// fakeSource pages a fixed object set three at a time.
type fakeSource struct {
	objects []jobprefix.Object
	lists   int
}

func (f *fakeSource) List(_ context.Context, prefix, cursor string) (jobprefix.Page, error) {
	f.lists++
	var under []jobprefix.Object
	for _, o := range f.objects {
		if strings.HasPrefix(o.Key, prefix) {
			under = append(under, o)
		}
	}
	sort.Slice(under, func(i, j int) bool { return under[i].Key < under[j].Key })
	start := 0
	for start < len(under) && cursor != "" && under[start].Key <= cursor {
		start++
	}
	end := min(start+3, len(under))
	page := jobprefix.Page{Objects: under[start:end]}
	if end < len(under) {
		page.Next = under[end-1].Key
	}
	return page, nil
}

func objects(t0 time.Time, keys ...string) []jobprefix.Object {
	out := make([]jobprefix.Object, 0, len(keys))
	for i, k := range keys {
		out = append(out, jobprefix.Object{Key: k, Size: int64(10 * (i + 1)), LastModified: t0.Add(time.Duration(i) * time.Minute)})
	}
	return out
}

func TestSelectFiltersSkipsAndBatches(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	src := &fakeSource{objects: objects(t0,
		"in/", "in/a.png", "in/b.png", "in/c.txt", "in/d/e.png", "in/f.png", "in/g.png", "in/folder/",
		"thumbs/a.webp", "thumbs/d/e.webp", "other/x.png")}
	spec := state.JobPrefixSpec{Prefix: "in/", Include: []string{"**/*.png"}, SkipIfExists: "thumbs/{dir}{stem}.webp", PerTask: 2}
	sel, err := jobprefix.Select(context.Background(), src, spec, time.Time{}, jobprefix.Limits{MaxObjects: 100, MaxTasks: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, o := range sel.Objects {
		keys = append(keys, o.Key)
	}
	if strings.Join(keys, ",") != "in/b.png,in/f.png,in/g.png" || sel.SkippedExisting != 2 || sel.Tasks != 2 {
		t.Fatalf("selection %v skipped %d tasks %d", keys, sel.SkippedExisting, sel.Tasks)
	}
	if sel.Objects[0].TaskIndex != 0 || sel.Objects[1].TaskIndex != 0 || sel.Objects[2].TaskIndex != 1 || sel.Objects[2].Ordinal != 2 {
		t.Fatalf("task assignment %+v", sel.Objects)
	}
}

func TestSelectBoundsAndCheckpoint(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	src := &fakeSource{objects: objects(t0, "p/1", "p/2", "p/3", "p/4", "p/5")}
	ctx := context.Background()
	_, err := jobprefix.Select(ctx, src, state.JobPrefixSpec{Prefix: "p/", PerTask: 1}, time.Time{}, jobprefix.Limits{MaxObjects: 4, MaxTasks: 10}, nil)
	var tooLarge jobprefix.TooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Limit != 4 {
		t.Fatalf("over the object cap: %v", err)
	}
	_, err = jobprefix.Select(ctx, src, state.JobPrefixSpec{Prefix: "p/", PerTask: 1}, time.Time{}, jobprefix.Limits{MaxObjects: 10, MaxTasks: 2}, nil)
	var tooMany jobprefix.TooManyTasksError
	if !errors.As(err, &tooMany) || tooMany.PerTaskNeeded != 3 {
		t.Fatalf("over the task cap: %v", err)
	}
	sel, err := jobprefix.Select(ctx, src, state.JobPrefixSpec{Prefix: "p/", PerTask: 1}, t0.Add(3*time.Minute), jobprefix.Limits{MaxObjects: 10, MaxTasks: 10}, nil)
	if err != nil || len(sel.Objects) != 2 || sel.Objects[0].Key != "p/4" {
		t.Fatalf("checkpoint selection %+v %v", sel.Objects, err)
	}
	_, err = jobprefix.Select(ctx, src, state.JobPrefixSpec{Prefix: "p/", PerTask: 1}, time.Time{}, jobprefix.Limits{MaxObjects: 10, MaxTasks: 10},
		func(context.Context) bool { return false })
	if !errors.Is(err, jobprefix.ErrCancelled) {
		t.Fatalf("cancelled listing: %v", err)
	}
}

// A run over a prefix that contains its output prefix never takes its own
// outputs as inputs, with or without a skip_if_exists template.
func TestSelectExcludesOutputPrefix(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	src := &fakeSource{objects: objects(t0, "a.json", "out/a.json", "out/b.json", "z.json")}
	sel, err := jobprefix.Select(context.Background(), src, state.JobPrefixSpec{OutputPrefix: "out/", PerTask: 1}, time.Time{},
		jobprefix.Limits{MaxObjects: 10, MaxTasks: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Objects) != 2 || sel.Objects[0].Key != "a.json" || sel.Objects[1].Key != "z.json" {
		t.Fatalf("selection %+v", sel.Objects)
	}
}
