package preflight

import (
	"errors"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"
)

type supabaseSignal struct {
	kind    string
	sources []string
}

const (
	supabaseScanMaxEntries = 5000
	supabaseScanMaxBytes   = 64 << 10
	supabaseScanMaxReads   = 300
	supabaseMaxSources     = 4
)

var supabaseChecks = []struct {
	kind string
	pat  *regexp.Regexp
}{
	{"sdk", regexp.MustCompile(`(?im)(@supabase/(supabase-js|ssr)\b|\b(?:from|import)\s+supabase\b|\bSUPABASE_URL\b)`)},
	{"auth", regexp.MustCompile(`(?im)(\.auth\s*\.\s*(?:getUser|getSession|getClaims|signIn\w*|signUp|signOut|verifyOtp)\s*\(|\bauth\.(?:uid|jwt)\s*\()`)},
	{"data_api", regexp.MustCompile(`(?im)(\b(?:supabase|supabaseClient|supabaseAdmin)\s*\.\s*(?:from|rpc|schema)\s*\(|/rest/v1/)`)},
	{"storage", regexp.MustCompile(`(?im)(\.storage\s*\.\s*(?:from|listBuckets|getBucket|createBucket)\s*\(|\bstorage\.objects\b|/storage/v1/)`)},
	{"realtime", regexp.MustCompile(`(?im)(\b(?:supabase|supabaseClient)\s*\.\s*channel\s*\(|["']postgres_changes["']|\bsupabase_realtime\b|/realtime/v1/)`)},
	{"edge_functions", regexp.MustCompile(`(?im)(\.functions\s*\.\s*invoke\s*\(|/functions/v1/)`)},
	{"direct_postgres", regexp.MustCompile(`(?im)(\bSUPABASE_(?:DB_HOST|DB_URL|DATABASE_URL|POOLER_URL)\b|(?:\.pooler\.supabase\.com|db\.[a-z0-9]+\.supabase\.co)\b)`)},
	{"privileged_credentials", regexp.MustCompile(`(?im)\b(?:SUPABASE_SERVICE_ROLE_KEY|SUPABASE_SECRET_KEY)\b`)},
}

var errSupabaseScanLimit = errors.New("supabase source inspection limit")

// scanSupabase only sees a bounded subset of checked-in source. The caller
// gets stable categories and paths, never matching strings, URLs, or values.
func scanSupabase(fsys fs.FS) []supabaseSignal {
	found := make(map[string][]string)
	add := func(kind, name string) {
		if len(found[kind]) < supabaseMaxSources {
			found[kind] = append(found[kind], name)
		}
	}
	var visits, reads int
	_ = fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		visits++
		if visits > supabaseScanMaxEntries || reads >= supabaseScanMaxReads {
			return errSupabaseScanLimit
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".next", "node_modules", "vendor", "dist", "coverage", ".venv":
				return fs.SkipDir
			}
			if d.Name() != "." && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		ext := path.Ext(name)
		switch ext {
		case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".sql", ".go":
		case ".json":
			if d.Name() != "package.json" {
				return nil
			}
		case ".toml":
			if d.Name() != "pyproject.toml" && !isSupabasePath(name, "config.toml") {
				return nil
			}
		default:
			return nil
		}
		if !supabaseSourceWithinLimit(d) {
			return nil
		}
		if isSupabasePath(name, "config.toml") {
			add("sdk", name)
		}
		if isSupabasePath(name, "functions/") {
			add("edge_functions", name)
			if len(found["sdk"]) == 0 {
				add("sdk", name)
			}
		}
		reads++
		body, readable := readSupabaseSource(fsys, name)
		if !readable {
			return nil
		}
		for _, check := range supabaseChecks {
			if check.pat.Match(body) {
				add(check.kind, name)
			}
		}
		return nil
	})
	// Generic API method names are not enough to conclude Supabase is present.
	if len(found["sdk"]) == 0 && len(found["direct_postgres"]) == 0 && len(found["privileged_credentials"]) == 0 {
		return nil
	}
	signals := make([]supabaseSignal, 0, len(found))
	for _, check := range supabaseChecks {
		if paths := found[check.kind]; len(paths) != 0 {
			signals = append(signals, supabaseSignal{check.kind, paths})
		}
	}
	return signals
}

func supabaseSourceWithinLimit(d fs.DirEntry) bool {
	info, err := d.Info()
	return err == nil && info.Size() <= supabaseScanMaxBytes
}

func readSupabaseSource(fsys fs.FS, name string) ([]byte, bool) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, supabaseScanMaxBytes+1))
	return body, err == nil && len(body) <= supabaseScanMaxBytes
}

func isSupabasePath(name, part string) bool {
	expected := "supabase/" + part
	if strings.HasSuffix(part, "/") {
		return strings.HasPrefix(name, expected) || strings.Contains(name, "/"+expected)
	}
	return name == expected || strings.HasSuffix(name, "/"+expected)
}

func supabaseRecommendation(kind string) (title, detail, remedy string) {
	switch kind {
	case "sdk":
		return "Supabase client or project setup", "Source suggests this repository already uses Supabase.", "Keep the existing Supabase project. Deploy one separate backend workload first."
	case "auth":
		return "Supabase Auth or JWT policies", "Source suggests login or policies that depend on a Supabase user identity.", "Keep Supabase Auth. In a staging project, test that two users cannot read each other's rows."
	case "data_api":
		return "Supabase Data API", "Source suggests Supabase table queries or RPC calls.", "Keep the Data API and use the caller's access token for user-scoped reads and writes."
	case "storage":
		return "Supabase Storage", "Source suggests bucket, object, or Storage policy usage.", "Keep buckets and existing object URLs; verify one upload and authorized download on the preview."
	case "realtime":
		return "Supabase Realtime", "Source suggests Realtime channels or a publication.", "Leave existing subscriptions on Supabase. Reconnect on staging and test delivery before making changes."
	case "edge_functions":
		return "Supabase Edge Functions", "Source suggests Edge Functions or callers.", "Keep existing functions in place. Move an individual function only after comparing its auth and runtime requirements."
	case "direct_postgres":
		return "Direct Supabase Postgres connection", "Source suggests a Supabase database or pooler connection.", "Check network reachability, pool mode, and connection limits from the Gregale preview."
	case "privileged_credentials":
		return "Privileged Supabase credential reference", "A credential name was detected. No credential value was collected.", "Do not copy production credentials into previews. Use a staging project; do not use privileged keys for user-scoped queries."
	default:
		return "", "", ""
	}
}
