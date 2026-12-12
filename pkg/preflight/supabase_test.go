package preflight

import (
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestScanSupabaseSplitDeployment(t *testing.T) {
	store := fstest.MapFS{
		"frontend/package.json":         {Data: []byte(`{"dependencies":{"@supabase/supabase-js":"2.0.0"}}`)},
		"frontend/src/client.ts":        {Data: []byte(`supabase.auth.signInWithPassword(); supabase.from("notes"); supabase.storage.from("assets"); supabase.channel("changes").on("postgres_changes"); supabase.functions.invoke("sum");`)},
		"backend/worker.py":             {Data: []byte(`dsn = os.getenv("SUPABASE_DB_URL"); key = os.getenv("SUPABASE_SERVICE_ROLE_KEY")`)},
		"supabase/functions/a/index.ts": {Data: []byte(`export {}`)},
		".env.local":                    {Data: []byte(`SUPABASE_SECRET_KEY=must-not-return`)},
	}
	var got []string
	for _, signal := range scanSupabase(store) {
		got = append(got, signal.kind)
		for _, source := range signal.sources {
			if strings.HasPrefix(source, ".") || strings.Contains(source, "must-not-return") {
				t.Fatalf("sensitive source was collected: %q", source)
			}
		}
		title, detail, remedy := supabaseRecommendation(signal.kind)
		if title == "" || detail == "" || remedy == "" {
			t.Fatalf("signal was missing guidance: %q", signal.kind)
		}
	}
	want := []string{"sdk", "auth", "data_api", "storage", "realtime", "edge_functions", "direct_postgres", "privileged_credentials"}
	if !slices.Equal(got, want) {
		t.Fatalf("signals = %v; want %v", got, want)
	}
}

func TestScanSupabaseDoesNotInferFromGenericAPI(t *testing.T) {
	got := scanSupabase(fstest.MapFS{
		"app.ts":                        {Data: []byte(`other.auth.getUser(); other.storage.from("images");`)},
		"node_modules/example/index.js": {Data: []byte(`import { createClient } from "@supabase/supabase-js";`)},
		"symlink.ts":                    {Data: []byte(`SUPABASE_URL`), Mode: fs.ModeSymlink},
		"app.env":                       {Data: []byte(`SUPABASE_URL=https://fixture.supabase.co`)},
	})
	if len(got) != 0 {
		t.Fatalf("false positive: %+v", got)
	}
}

func TestScanSupabaseDBOnlyAndLimits(t *testing.T) {
	store := fstest.MapFS{
		"db.ts":        {Data: []byte(`connect("db.fixture.supabase.co")`)},
		"oversized.js": {Data: []byte("SUPABASE_URL" + strings.Repeat("x", supabaseScanMaxBytes))},
	}
	got := scanSupabase(store)
	if len(got) != 1 || got[0].kind != "direct_postgres" || !slices.Equal(got[0].sources, []string{"db.ts"}) {
		t.Fatalf("got %+v", got)
	}
}

func TestScanSupabaseCapsSources(t *testing.T) {
	got := scanSupabase(fstest.MapFS{
		"a.ts": {Data: []byte("SUPABASE_URL")}, "b.ts": {Data: []byte("SUPABASE_URL")},
		"c.ts": {Data: []byte("SUPABASE_URL")}, "d.ts": {Data: []byte("SUPABASE_URL")},
		"e.ts": {Data: []byte("SUPABASE_URL")},
	})
	if len(got) != 1 || len(got[0].sources) != supabaseMaxSources {
		t.Fatalf("got %+v", got)
	}
}
