package main

// `gregale knowledge create API` (ADR-20270101112429) writes the migration of
// a knowledge base: documents and chunks with per-document row-level
// security, vector and keyword search over the chunks, and the functions that
// add, share and search documents. The Data API embeds the chunks.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	knowledgeDefaultName  = "knowledge"
	knowledgeDefaultModel = "text-embedding-3-small"
	knowledgeCreateUsage  = "usage: gregale knowledge create API [--name NAME] [--embed-with MODEL [--dimensions N]] [--language CONFIG] [--tenant-claim CLAIM] [--migrations DIR] [--print] [--setup --database DB [--auth APP | --issuer URL --jwks-url URL --audience AUD] [--yes]]"
)

var (
	// knowledgeName leaves room in PostgreSQL's 63 bytes for the longest name
	// derived from it, gregale_kb_<name>_chunks_embedding_hnsw.
	knowledgeName        = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)
	knowledgeTenantClaim = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)
)

type knowledgeSpec struct {
	name, tenantClaim string
	search            dataAPISearchSpec
}

func newKnowledgeSpec(name, model string, dimensions int, language, tenantClaim string) (knowledgeSpec, error) {
	if !knowledgeName.MatchString(name) || strings.HasPrefix(name, "gregale_") {
		return knowledgeSpec{}, errors.New("--name is 1 to 24 lower-case letters, digits or underscores, starting with a letter")
	}
	if !knowledgeTenantClaim.MatchString(tenantClaim) || strings.HasPrefix(tenantClaim, "gregale_") {
		return knowledgeSpec{}, errors.New("--tenant-claim must be a claim name such as org_id")
	}
	search, err := parseDataAPISearchSpec([]string{"api." + knowledgeTable(name, "chunks")}, "embedding", dimensions, "cosine", "")
	if err == nil {
		err = search.withEmbedder(model, "heading,content", dimensions, true)
	}
	if err == nil {
		err = search.withText("heading,content", language, "search_text", false)
	}
	return knowledgeSpec{name: name, tenantClaim: tenantClaim, search: search}, err
}

func knowledgeTable(name, table string) string { return "gregale_kb_" + name + "_" + table }

// renderKnowledge writes the migration: tables and policies, the search
// generator's part for the chunks, then the functions.
func renderKnowledge(s knowledgeSpec) (string, error) {
	search, err := renderDataAPISearch(s.search)
	if err != nil {
		return "", err
	}
	fill := strings.NewReplacer("{{schema}}", s.search.schema, "{{kb}}", s.name, "{{tenant_claim}}", s.tenantClaim,
		"{{model}}", s.search.model, "{{dimensions}}", strconv.Itoa(s.search.dimensions),
		"{{max_chunks}}", strconv.Itoa(api.KnowledgeChunksMax), "{{max_chunk_bytes}}", strconv.Itoa(api.KnowledgeChunkMaxBytes),
		"{{max_heading_chars}}", strconv.Itoa(api.KnowledgeHeadingMaxChars), "{{max_readers}}", strconv.Itoa(api.KnowledgeReadersMax),
		"{{max_members}}", strconv.Itoa(api.KnowledgeGroupMembersMax), "{{max_matches}}", strconv.Itoa(api.KnowledgeSearchMatchesMax),
		"{{exact_chunks}}", strconv.Itoa(api.KnowledgeExactSearchChunks), "{{language}}", s.search.language)
	var b strings.Builder
	for _, part := range []string{"data-api/knowledge-tables.sql", "", "data-api/knowledge.sql"} {
		if part == "" {
			b.WriteString(search)
			continue
		}
		raw, err := templates.FS.ReadFile(part)
		if err != nil {
			return "", err
		}
		b.WriteString(fill.Replace(string(raw)))
	}
	return b.String(), nil
}

func cmdKnowledgeCreate(args []string) int {
	fs := newFlagSet("knowledge create", flag.ContinueOnError)
	name := fs.String("name", knowledgeDefaultName, "knowledge base name, the prefix of its functions")
	model := fs.String("embed-with", knowledgeDefaultModel, "embedding model of your AI integration")
	dimensions := fs.Int("dimensions", 0, "embedding length, for a model the CLI does not know")
	language := fs.String("language", "english", "text search configuration, such as english, simple or german")
	tenantClaim := fs.String("tenant-claim", "org_id", "claim of your users' tokens that names their tenant")
	migrations := fs.String("migrations", dataAPIDefaultMigrationsDir, "migration directory whose sql/ receives the file")
	printOnly := fs.Bool("print", false, "print the migration instead of writing it")
	setup := fs.Bool("setup", false, "create the Data API too when it does not exist")
	database := fs.String("database", "", "managed PostgreSQL database for --setup")
	yes := fs.Bool("yes", false, "do not ask before --setup creates the Data API")
	ctx := context.Background()
	verifier := knowledgeVerifier{
		auth:     unreleasedStringFlagContext(ctx, fs, "auth", "Auth app whose tokens the new Data API verifies"),
		issuer:   fs.String("issuer", "", "HTTPS application JWT issuer, for --setup"),
		jwks:     fs.String("jwks-url", "", "HTTPS application JWKS URL, for --setup"),
		audience: fs.String("audience", "", "application JWT audience, for --setup"),
	}
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || (*printOnly && *setup) || (*database != "" && !*setup) || (*setup && *database == "") || (verifier.given() && !*setup) {
		PrintUsage(os.Stderr, knowledgeCreateUsage, "data-api")
		return 1
	}
	app := fs.Arg(0)
	spec, err := newKnowledgeSpec(*name, *model, *dimensions, *language, *tenantClaim)
	if err != nil {
		return printErr("Invalid knowledge base", err)
	}
	sql, err := renderKnowledge(spec)
	if err != nil {
		return printErr("Could not render the migration", err)
	}
	if *printOnly {
		_, _ = fmt.Fprint(osStdout, sql)
		return 0
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	exists, err := knowledgeAPIExists(ctx, client, app)
	if err != nil {
		return printErr("Could not check the Data API", err)
	}
	// Ask before the file is written: a declined setup leaves nothing behind.
	create := *setup && !exists
	if create {
		if err := verifier.check(ctx); err != nil {
			return printErr("Cannot create the Data API", err)
		}
	}
	if create && !*yes {
		question := fmt.Sprintf("Create Data API %s on database %s? It runs as an app and is billed like one.", app, *database)
		if code := confirmYesNo(question, "--yes", "knowledge create --setup"); code != 0 {
			return code
		}
	}
	path, written, err := writeKnowledgeMigration(*migrations, "knowledge_"+spec.name, sql)
	if err != nil {
		return printErr("Could not write the migration", err)
	}
	next := knowledgeNextSteps(app, spec.name, exists || create, *migrations)
	if jsonOutput && !create {
		return jsonOut(writeJSON(map[string]any{"app": app, "knowledge_base": spec.name, "migration": path, "data_api_exists": exists, "next": next}))
	}
	if !jsonOutput {
		if written {
			PrintOK(osStdout, "Wrote %s", path)
		} else {
			PrintOK(osStdout, "%s is already there and current", path)
		}
	}
	if create {
		if code := cmdDataAPICreate(append([]string{app, "--database", *database, "--migrations", *migrations}, verifier.args()...)); code != 0 {
			return code
		}
		next = next[:0]
		next = append(next, knowledgeAfterDeploySteps(app, spec.name)...)
	}
	if !jsonOutput {
		_, _ = fmt.Fprintln(osStdout, "Next:")
		for i, step := range next {
			_, _ = fmt.Fprintf(osStdout, "  %d. %s\n", i+1, step)
		}
	}
	return 0
}

// knowledgeVerifier says whose users' tokens the new Data API accepts.
type knowledgeVerifier struct{ auth, issuer, jwks, audience *string }

func (v knowledgeVerifier) args() []string {
	var args []string
	for _, f := range []struct{ name, value string }{{"--auth", *v.auth}, {"--issuer", *v.issuer}, {"--jwks-url", *v.jwks}, {"--audience", *v.audience}} {
		if f.value != "" {
			args = append(args, f.name, f.value)
		}
	}
	return args
}

func (v knowledgeVerifier) given() bool { return len(v.args()) > 0 }

// check refuses what data-api create would, before anything is asked or written.
func (v knowledgeVerifier) check(ctx context.Context) error {
	external := *v.issuer != "" || *v.jwks != "" || *v.audience != ""
	switch {
	case *v.auth != "" && external:
		return errors.New("--auth replaces --issuer, --jwks-url and --audience; pass one or the other")
	case external && (!dataAPIHTTPS(*v.issuer) || !dataAPIHTTPS(*v.jwks) || strings.TrimSpace(*v.audience) == ""):
		return errors.New("pass --issuer and --jwks-url as HTTPS URLs, and --audience")
	case *v.auth == "" && !external && !applicationAuthForAccountContext(ctx):
		return errors.New("say whose users' tokens it accepts: pass --issuer, --jwks-url and --audience")
	}
	return nil
}

// writeKnowledgeMigration writes the next migration, or finds the same one
// from an earlier run, so a repeated command adds no second copy.
func writeKnowledgeMigration(migrations, suffix, sql string) (path string, written bool, err error) {
	earlier, err := filepath.Glob(filepath.Join(migrations, "sql", "*_"+suffix+".sql"))
	if err != nil {
		return "", false, err
	}
	for _, path := range earlier {
		if raw, err := os.ReadFile(path); err == nil && string(raw) == sql {
			return path, false, nil
		}
	}
	path, err = writeDataAPIMigration(migrations, suffix, sql)
	return path, err == nil, err
}

func knowledgeAPIExists(ctx context.Context, client *api.Client, app string) (bool, error) {
	_, err := client.GetApp(ctx, app)
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Status == 404 {
		return false, nil
	}
	return err == nil, err
}

func knowledgeNextSteps(app, name string, exists bool, migrations string) []string {
	var steps []string
	if !exists {
		steps = append(steps,
			"gregale postgres create DB  (skip it if you have a managed database)",
			fmt.Sprintf("gregale data-api create %s --database DB --migrations %s  (or run this command again with --setup --database DB)", app, migrations))
	} else {
		steps = append(steps, fmt.Sprintf("gregale data-api deploy %s --migrations %s", app, migrations))
	}
	return append(steps, knowledgeAfterDeploySteps(app, name)...)
}

func knowledgeAfterDeploySteps(app, name string) []string {
	suffix := ""
	if name != knowledgeDefaultName {
		suffix = " --name " + name
	}
	return []string{
		fmt.Sprintf("gregale add ai --app %s  (skip it if the API has an AI integration)", app),
		fmt.Sprintf("gregale data-api search drain %s --every 1h  (so a sleeping API wakes to finish indexing)", app),
		fmt.Sprintf("gregale data-api server-key create %s  (save the key as %s)", app, knowledgeServerKeyEnv),
		fmt.Sprintf("gregale knowledge add %s FILE --tenant CUSTOMER --readers everyone%s", app, suffix),
	}
}
