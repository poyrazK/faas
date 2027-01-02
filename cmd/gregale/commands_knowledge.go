package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/knowledge"
)

// Documents go straight to the customer's Data API with their server key:
// Gregale's control plane never sees their text, titles or readers.

const (
	knowledgeServerKeyEnv  = "GREGALE_DATA_API_SERVER_KEY"
	knowledgeCommonUsage   = " [--name NAME] [--server-key-env ENV]"
	knowledgeAddUsage      = "usage: gregale knowledge add API FILE... (--tenant TENANT | --shared) --readers READER,... [--id ID] [--title TITLE] [--url URL] [--source-version VERSION]" + knowledgeCommonUsage
	knowledgeSearchUsage   = "usage: gregale knowledge search API QUERY [--tenant TENANT [--subject USER]] [--limit N]" + knowledgeCommonUsage
	knowledgeListUsage     = "usage: gregale knowledge list API [--after ID] [--limit N]" + knowledgeCommonUsage
	knowledgeReadersUsage  = "usage: gregale knowledge reader set API DOCUMENT_ID READER,...|none" + knowledgeCommonUsage
	knowledgeGroupUsage    = "usage: gregale knowledge group set API GROUP USER,...|none --tenant TENANT" + knowledgeCommonUsage
	knowledgeDeleteUsage   = "usage: gregale knowledge delete API DOCUMENT_ID [--yes]" + knowledgeCommonUsage
	knowledgeNobody        = "none"
	knowledgePreviewLength = 240
	knowledgeURLLength     = 2048
)

func cmdKnowledge(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "create":
			return cmdKnowledgeCreate(args[1:])
		case "add":
			return cmdKnowledgeAdd(args[1:])
		case "search":
			return cmdKnowledgeSearch(args[1:])
		case "list":
			return cmdKnowledgeList(args[1:])
		case "reader":
			if len(args) > 1 && args[1] == "set" {
				return cmdKnowledgeReaders(args[2:])
			}
		case "group":
			if len(args) > 1 && args[1] == "set" {
				return cmdKnowledgeGroup(args[2:])
			}
		case "delete":
			return cmdKnowledgeDelete(args[1:])
		}
	}
	PrintUsage(os.Stderr, strings.Join([]string{knowledgeCreateUsage, knowledgeAddUsage, knowledgeSearchUsage, knowledgeListUsage, knowledgeReadersUsage, knowledgeGroupUsage, knowledgeDeleteUsage}, "\n"), "data-api")
	return 1
}

// knowledgeFlags are the flags every command but create takes.
type knowledgeFlags struct{ name, keyEnv *string }

func addKnowledgeFlags(fs *flag.FlagSet) knowledgeFlags {
	return knowledgeFlags{
		name:   fs.String("name", knowledgeDefaultName, "knowledge base name"),
		keyEnv: fs.String("server-key-env", knowledgeServerKeyEnv, "environment variable holding a Data API server key"),
	}
}

// knowledgeClient calls one knowledge base's functions.
type knowledgeClient struct {
	baseURL, key, name string
	tenant, subject    string
	http               *http.Client
}

func (f knowledgeFlags) open(ctx context.Context, app string) (*knowledgeClient, error) {
	if !knowledgeName.MatchString(*f.name) {
		return nil, errors.New("--name is not a knowledge base name")
	}
	key := os.Getenv(*f.keyEnv)
	if !strings.HasPrefix(key, "gdsk_") {
		return nil, fmt.Errorf("set %s to a server key (create one with gregale data-api server-key create %s)", *f.keyEnv, app)
	}
	client, err := authedClient()
	if err != nil {
		return nil, err
	}
	resp, err := client.GetApp(ctx, app)
	if err != nil {
		return nil, err
	}
	baseURL := dataAPIAppURL(resp)
	if baseURL == "" {
		return nil, fmt.Errorf("%s has no URL yet; deploy it first", app)
	}
	return &knowledgeClient{baseURL: baseURL, key: key, name: *f.name, http: &http.Client{
		Timeout: api.KnowledgeRequestTimeout,
		// The server key must not follow a redirect to another place.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// call runs one function and decodes its JSON answer into out.
func (c *knowledgeClient) call(ctx context.Context, function string, args, out any) error {
	// Without HTML escaping, which would make one < six bytes of the limit.
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(args); err != nil {
		return err
	}
	body := encoded.Bytes()
	if len(body) > api.KnowledgeDocumentBodyMax {
		return fmt.Errorf("the document is %d KB as a request; the limit is %d KB. Split it into several documents", len(body)>>10, api.KnowledgeDocumentBodyMax>>10)
	}
	endpoint := strings.TrimRight(c.baseURL, "/") + "/rest/v1/rpc/" + url.PathEscape(c.name+"_"+function)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Profile", "api")
	if c.tenant != "" {
		req.Header.Set("X-Gregale-Tenant", c.tenant)
	}
	if c.subject != "" {
		req.Header.Set("X-Gregale-Subject", c.subject)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, api.KnowledgeResponseMaxBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > api.KnowledgeResponseMaxBytes {
		return errors.New("the answer is too large")
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound && dataAPIProblemCode(raw) != "P0002" {
			return fmt.Errorf("this API has no knowledge base %s; create it with gregale knowledge create, then deploy the API", c.name)
		}
		return errors.New(dataAPISearchError(api.DataAPIMCPResponse{Status: resp.StatusCode, Body: raw}))
	}
	return json.Unmarshal(raw, out)
}

// splitKnowledgeList reads a comma-separated list; none is the empty list.
func splitKnowledgeList(value, flagName string) ([]string, error) {
	if value == knowledgeNobody {
		return []string{}, nil
	}
	parts := strings.Split(value, ",")
	for i, part := range parts {
		if parts[i] = strings.TrimSpace(part); parts[i] == "" {
			return nil, fmt.Errorf("%s lists names separated by commas, or %s", flagName, knowledgeNobody)
		}
	}
	return parts, nil
}

func parseKnowledgeReaders(value, flagName string) ([]string, error) {
	readers, err := splitKnowledgeList(value, flagName)
	if err != nil {
		return nil, err
	}
	for _, r := range readers {
		kind, who, _ := strings.Cut(r, ":")
		if r != "everyone" && (who == "" || (kind != "user" && kind != "group")) {
			return nil, fmt.Errorf("%q is not a reader; use everyone, user:SUBJECT or group:NAME", r)
		}
	}
	return readers, nil
}

type knowledgePutReceipt struct {
	File         string   `json:"file"`
	ID           string   `json:"id"`
	State        string   `json:"state"`
	Chunks       int      `json:"chunks"`
	ChunksReused int      `json:"chunks_reused"`
	Readers      []string `json:"readers"`
	// Documents of other tenants with the same ID.
	SameIDElsewhere []struct {
		ID     string `json:"id"`
		Tenant string `json:"tenant"`
		Shared bool   `json:"shared"`
	} `json:"same_id_elsewhere"`
}

type knowledgeDocument struct {
	ExternalID    string   `json:"external_id"`
	Source        string   `json:"source"`
	Tenant        string   `json:"tenant,omitempty"`
	Shared        bool     `json:"shared"`
	Readers       []string `json:"readers"`
	Title         string   `json:"title"`
	URL           string   `json:"url,omitempty"`
	SourceVersion string   `json:"source_version,omitempty"`
}

func cmdKnowledgeAdd(args []string) int {
	fs := newFlagSet("knowledge add", flag.ContinueOnError)
	common := addKnowledgeFlags(fs)
	tenant := fs.String("tenant", "", "the customer the documents belong to")
	shared := fs.Bool("shared", false, "the documents belong to all customers")
	readers := fs.String("readers", "", "who may read them: everyone, user:SUBJECT, group:NAME, or none")
	id := fs.String("id", "", "your ID for the document (default: the file path)")
	title := fs.String("title", "", "title shown in citations (default: the file name)")
	link := fs.String("url", "", "link shown in citations")
	version := fs.String("source-version", "", "your version of the document, returned in citations")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	one := *id != "" || *title != "" || *link != "" || *version != ""
	if fs.NArg() < 2 || !api.ValidAppSlug(fs.Arg(0)) || (*tenant == "") != *shared || *readers == "" || (one && fs.NArg() != 2) {
		PrintUsage(os.Stderr, knowledgeAddUsage, "data-api")
		return 1
	}
	who, err := parseKnowledgeReaders(*readers, "--readers")
	if err != nil {
		return printErr("Invalid readers", err)
	}
	// Every file is read before the first is sent, so a bad one changes nothing.
	type upload struct {
		file     string
		document knowledgeDocument
		chunks   []knowledge.Chunk
	}
	var uploads []upload
	for _, file := range fs.Args()[1:] {
		chunks, err := readKnowledgeFile(file)
		if err != nil {
			return printErr("Could not read "+file, err)
		}
		doc := knowledgeDocument{ExternalID: filepath.ToSlash(filepath.Clean(file)), Source: "push", Tenant: *tenant, Shared: *shared, Readers: who, Title: filepath.Base(file), URL: *link, SourceVersion: *version}
		if *id != "" {
			doc.ExternalID = *id
		}
		if *title != "" {
			doc.Title = *title
		}
		uploads = append(uploads, upload{file, doc, chunks})
	}
	ctx := context.Background()
	kb, err := common.open(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not open the knowledge base", err)
	}
	receipts := make([]knowledgePutReceipt, 0, len(uploads))
	for _, u := range uploads {
		receipt := knowledgePutReceipt{File: u.file}
		if err := kb.call(ctx, "put_document", map[string]any{"document": u.document, "chunks": u.chunks}, &receipt); err != nil {
			return printErr(fmt.Sprintf("Could not add %s (%d of %d files added)", u.file, len(receipts), len(uploads)), err)
		}
		receipts = append(receipts, receipt)
		if !jsonOutput {
			PrintOK(osStdout, "%s: %s, %d passages (%d unchanged), id %s", u.file, receipt.State, receipt.Chunks, receipt.ChunksReused, receipt.ID)
			for _, other := range receipt.SameIDElsewhere {
				owner := "customer " + terminalSafeLine(other.Tenant, knowledgePreviewLength)
				if other.Shared {
					owner = "all customers"
				}
				_, _ = fmt.Fprintf(osStdout, "  The same ID also belongs to %s (%s). That document stays; delete it if it is there by mistake.\n", owner, other.ID)
			}
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"documents": receipts}))
	}
	if slices.ContainsFunc(receipts, func(r knowledgePutReceipt) bool { return r.State == "indexing" }) {
		_, _ = fmt.Fprintf(osStdout, "Documents are indexed while the API is awake. To wake it for that: gregale data-api search drain %s --every 1h\n", fs.Arg(0))
	}
	if len(who) == 0 {
		_, _ = fmt.Fprintln(osStdout, "Nobody can read these documents yet. Choose readers with gregale knowledge reader set.")
	}
	return 0
}

func readKnowledgeFile(path string) ([]knowledge.Chunk, error) {
	format := knowledge.Text
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown":
		format = knowledge.Markdown
	case ".txt", ".text", "":
	default:
		return nil, errors.New("only Markdown (.md) and plain text (.txt) are supported for now")
	}
	file, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, api.KnowledgeDocumentBodyMax+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > api.KnowledgeDocumentBodyMax {
		return nil, fmt.Errorf("the file is larger than %d KB; split it into several documents", api.KnowledgeDocumentBodyMax>>10)
	}
	return knowledge.Split(raw, format)
}

type knowledgePassage struct {
	DocumentID    string          `json:"document_id"`
	ExternalID    string          `json:"external_id"`
	Title         string          `json:"title"`
	URL           string          `json:"url"`
	SourceVersion string          `json:"source_version"`
	Heading       string          `json:"heading"`
	Locator       json.RawMessage `json:"locator"`
	Position      int             `json:"position"`
	Content       string          `json:"content"`
	IndexedAt     string          `json:"indexed_at"`
}

type knowledgeAnswer struct {
	Passages []knowledgePassage `json:"passages"`
	Updating bool               `json:"updating"`
}

func cmdKnowledgeSearch(args []string) int {
	fs := newFlagSet("knowledge search", flag.ContinueOnError)
	common := addKnowledgeFlags(fs)
	tenant := fs.String("tenant", "", "search as this customer; without it only shared documents are searched")
	subject := fs.String("subject", "", "search as this user of the tenant")
	limit := fs.Int("limit", 8, "passages to return")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) || strings.TrimSpace(fs.Arg(1)) == "" || *limit < 1 || *limit > api.KnowledgeSearchMatchesMax || (*subject != "" && *tenant == "") {
		PrintUsage(os.Stderr, knowledgeSearchUsage, "data-api")
		return 1
	}
	ctx := context.Background()
	kb, err := common.open(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not open the knowledge base", err)
	}
	kb.tenant, kb.subject = *tenant, *subject
	var answer knowledgeAnswer
	if err := kb.call(ctx, "search", map[string]any{"query": fs.Arg(1), "match_count": *limit}, &answer); err != nil {
		return printErr("Could not search", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(answer))
	}
	_, _ = fmt.Fprint(osStdout, knowledgeAnswerText(answer, *tenant))
	return 0
}

func knowledgeAnswerText(answer knowledgeAnswer, tenant string) string {
	var b strings.Builder
	if len(answer.Passages) == 0 {
		b.WriteString("No passages this caller can read.\n")
		if tenant == "" {
			b.WriteString("Without --tenant only shared documents are searched.\n")
		}
	}
	for i, p := range answer.Passages {
		title := p.Title
		if title == "" {
			title = p.ExternalID
		}
		fmt.Fprintf(&b, "%d. %s", i+1, terminalSafeLine(title, knowledgePreviewLength))
		if p.Heading != "" {
			fmt.Fprintf(&b, " › %s", terminalSafeLine(p.Heading, knowledgePreviewLength))
		}
		if where := knowledgeLocatorText(p.Locator); where != "" {
			fmt.Fprintf(&b, " (%s)", where)
		}
		b.WriteString("\n")
		if p.URL != "" {
			fmt.Fprintf(&b, "   %s\n", terminalSafeLine(p.URL, knowledgeURLLength))
		}
		fmt.Fprintf(&b, "   %s\n", terminalSafeLine(p.Content, knowledgePreviewLength))
	}
	if answer.Updating {
		b.WriteString("Newer versions of some documents are still being indexed.\n")
	}
	return b.String()
}

func knowledgeLocatorText(raw json.RawMessage) string {
	var lines knowledge.Lines
	if json.Unmarshal(raw, &lines) != nil || lines.Start == 0 {
		return ""
	}
	if lines.Start == lines.End {
		return fmt.Sprintf("line %d", lines.Start)
	}
	return fmt.Sprintf("lines %d–%d", lines.Start, lines.End)
}

type knowledgeListing struct {
	Totals struct {
		Documents      int64 `json:"documents"`
		Indexing       int64 `json:"indexing"`
		WithoutReaders int64 `json:"without_readers"`
	} `json:"totals"`
	ChunksFailed int64 `json:"chunks_failed"`
	Documents    []struct {
		ID            string   `json:"id"`
		Source        string   `json:"source"`
		ExternalID    string   `json:"external_id"`
		Tenant        string   `json:"tenant"`
		Shared        bool     `json:"shared"`
		Readers       []string `json:"readers"`
		Title         string   `json:"title"`
		SourceVersion string   `json:"source_version"`
		State         string   `json:"state"`
		Searchable    bool     `json:"searchable"`
		IndexedAt     string   `json:"indexed_at"`
	} `json:"documents"`
}

func cmdKnowledgeList(args []string) int {
	fs := newFlagSet("knowledge list", flag.ContinueOnError)
	common := addKnowledgeFlags(fs)
	after := fs.String("after", "", "show documents after this ID")
	limit := fs.Int("limit", 100, "documents per page")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || *limit < 1 || *limit > api.KnowledgeDocumentsPageLimit || (*after != "" && uuid.Validate(*after) != nil) {
		PrintUsage(os.Stderr, knowledgeListUsage, "data-api")
		return 1
	}
	ctx := context.Background()
	kb, err := common.open(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not open the knowledge base", err)
	}
	request := map[string]any{"page_size": *limit}
	if *after != "" {
		request["after"] = *after
	}
	var listing knowledgeListing
	if err := kb.call(ctx, "list_documents", request, &listing); err != nil {
		return printErr("Could not list documents", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(listing))
	}
	_, _ = fmt.Fprintf(osStdout, "%d documents, %d indexing, %d without readers, %d passages failed\n", listing.Totals.Documents, listing.Totals.Indexing, listing.Totals.WithoutReaders, listing.ChunksFailed)
	for _, d := range listing.Documents {
		owner, who := d.Tenant, strings.Join(d.Readers, ",")
		if d.Shared {
			owner = "shared"
		}
		if who == "" {
			who = "nobody"
		}
		_, _ = fmt.Fprintf(osStdout, "%s  %-8s  %s  readers: %s  %s\n", d.ID, d.State, terminalSafeLine(owner, knowledgePreviewLength), terminalSafeLine(who, knowledgePreviewLength), terminalSafeLine(d.ExternalID, knowledgePreviewLength))
	}
	if len(listing.Documents) == *limit {
		_, _ = fmt.Fprintf(osStdout, "More: --after %s\n", listing.Documents[len(listing.Documents)-1].ID)
	}
	return 0
}

func cmdKnowledgeReaders(args []string) int {
	fs := newFlagSet("knowledge reader set", flag.ContinueOnError)
	common := addKnowledgeFlags(fs)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 3 || !api.ValidAppSlug(fs.Arg(0)) || uuid.Validate(fs.Arg(1)) != nil || fs.Arg(2) == "" {
		PrintUsage(os.Stderr, knowledgeReadersUsage, "data-api")
		return 1
	}
	who, err := parseKnowledgeReaders(fs.Arg(2), "the reader list")
	if err != nil {
		return printErr("Invalid readers", err)
	}
	ctx := context.Background()
	kb, err := common.open(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not open the knowledge base", err)
	}
	var out struct {
		ID      string   `json:"id"`
		Readers []string `json:"readers"`
	}
	if err := kb.call(ctx, "set_readers", map[string]any{"document_id": fs.Arg(1), "readers": who}, &out); err != nil {
		return printErr("Could not change the readers", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Readers) == 0 {
		PrintOK(osStdout, "Nobody can read %s", out.ID)
		return 0
	}
	PrintOK(osStdout, "%s is read by %s", out.ID, terminalSafeLine(strings.Join(out.Readers, ", "), knowledgePreviewLength))
	return 0
}

func cmdKnowledgeGroup(args []string) int {
	fs := newFlagSet("knowledge group set", flag.ContinueOnError)
	common := addKnowledgeFlags(fs)
	tenant := fs.String("tenant", "", "the customer the group belongs to")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 3 || !api.ValidAppSlug(fs.Arg(0)) || fs.Arg(1) == "" || *tenant == "" || fs.Arg(2) == "" {
		PrintUsage(os.Stderr, knowledgeGroupUsage, "data-api")
		return 1
	}
	subjects, err := splitKnowledgeList(fs.Arg(2), "the member list")
	if err != nil {
		return printErr("Invalid members", err)
	}
	ctx := context.Background()
	kb, err := common.open(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not open the knowledge base", err)
	}
	var out struct {
		Tenant  string `json:"tenant"`
		Group   string `json:"group"`
		Members int    `json:"members"`
	}
	if err := kb.call(ctx, "set_group", map[string]any{"tenant": *tenant, "group_name": fs.Arg(1), "subjects": subjects}, &out); err != nil {
		return printErr("Could not change the group", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Group %s of %s has %d members", out.Group, out.Tenant, out.Members)
	return 0
}

func cmdKnowledgeDelete(args []string) int {
	fs := newFlagSet("knowledge delete", flag.ContinueOnError)
	common := addKnowledgeFlags(fs)
	yes := fs.Bool("yes", false, "do not ask")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) || uuid.Validate(fs.Arg(1)) != nil {
		PrintUsage(os.Stderr, knowledgeDeleteUsage, "data-api")
		return 1
	}
	if !*yes {
		if code := confirmYesNo("Delete document "+fs.Arg(1)+" from the knowledge base?", "--yes", "knowledge delete"); code != 0 {
			return code
		}
	}
	ctx := context.Background()
	kb, err := common.open(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not open the knowledge base", err)
	}
	var out struct {
		Deleted bool `json:"deleted"`
	}
	if err := kb.call(ctx, "delete_document", map[string]any{"document_id": fs.Arg(1)}, &out); err != nil {
		return printErr("Could not delete the document", err)
	}
	if !out.Deleted {
		return printErr("Could not delete the document", errors.New("no such document"))
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Deleted %s", fs.Arg(1))
	return 0
}
