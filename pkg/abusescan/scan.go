// Package abusescan finds known abuse tooling in a built image before it
// runs: cryptocurrency miners, mass port scanners, flood tools, proxy or
// tunnel servers and phishing kits (ADR-368).
//
// It is a signature scan, not an antivirus. The rules match distinctive
// strings that the real tools embed (option names, protocol methods, Go
// module paths), lowercased, so a renamed binary still matches. A packed
// or obfuscated binary evades it; the runtime egress controls (ADR-361)
// are the backstop. The value is catching the common case, an unmodified
// release binary or npm package, at no runtime cost.
//
// Every regular file up to MaxFileBytes is read, binaries and dependency
// trees included, because miners typically arrive as a vendored ELF binary
// or a package in node_modules. Media and archive formats are skipped by
// extension; their contents cannot be matched without unpacking.
package abusescan

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Category groups rules for metrics and customer messages.
type Category string

const (
	CategoryMiner    Category = "miner"
	CategoryScanner  Category = "scanner"
	CategoryFlood    Category = "flood"
	CategoryProxy    Category = "proxy"
	CategoryPhishing Category = "phishing"
)

// Action is what a match does to the deploy.
type Action string

const (
	// ActionBlock fails the deploy. Reserved for rules whose matches are
	// abuse tooling with no plausible use on the platform.
	ActionBlock Action = "block"
	// ActionFlag records an audit event and a metric for operator review.
	ActionFlag Action = "flag"
)

// Rule matches a file when every All pattern, at least MinAny of the Any
// patterns and every Code form occur in it. Patterns are lowercase.
type Rule struct {
	ID       string
	Category Category
	Action   Action
	All      []string
	Any      []string
	MinAny   int
	Code     []codeForm
}

// Finding is one rule matching one file.
type Finding struct {
	Path     string   `json:"path"`
	RuleID   string   `json:"rule"`
	Category Category `json:"category"`
	Action   Action   `json:"action"`
}

// Rules is the built-in rule set.
var Rules = []Rule{
	{
		ID: "miner-xmrig", Category: CategoryMiner, Action: ActionBlock,
		All: []string{"xmrig"},
		Any: []string{"randomx", "cryptonight", "stratum+tcp", "stratum+ssl", "donate-level", "donate.v2.xmrig.com"}, MinAny: 1,
	},
	{
		// Stratum mining clients speak these JSON-RPC methods and URL schemes.
		ID: "miner-stratum", Category: CategoryMiner, Action: ActionBlock,
		Any:    []string{"stratum+tcp://", "stratum+ssl://", "stratum2+tcp://", "mining.subscribe", "mining.authorize", "mining.submit"},
		MinAny: 2,
	},
	{
		ID: "miner-pool-domain", Category: CategoryMiner, Action: ActionFlag,
		Any: []string{"supportxmr.com", "minexmr.com", "nanopool.org", "moneroocean.stream", "hashvault.pro",
			"c3pool.com", "herominers.com", "2miners.com", "unmineable.com", "nicehash.com", "f2pool.com",
			"xmrpool.eu", "ethermine.org", "viabtc.com"},
		MinAny: 1,
	},
	{
		ID: "scanner-masscan", Category: CategoryScanner, Action: ActionBlock,
		All: []string{"masscan"}, Any: []string{"--rate", "--banners", "--adapter-ip", "--source-port"}, MinAny: 2,
	},
	{
		ID: "scanner-zmap", Category: CategoryScanner, Action: ActionBlock,
		All: []string{"zmap"}, Any: []string{"--probe-module", "--target-port", "--bandwidth", "probe_modules"}, MinAny: 2,
	},
	{
		ID: "flood-hping3", Category: CategoryFlood, Action: ActionBlock,
		All: []string{"hping3"}, Any: []string{"--flood", "--rand-source"}, MinAny: 1,
	},
	{
		ID: "flood-mhddos", Category: CategoryFlood, Action: ActionBlock,
		All: []string{"mhddos"}, Any: []string{"layer7", "layer4", "amplification"}, MinAny: 1,
	},
	{
		// Go module paths embedded in proxy and tunnel server binaries.
		ID: "proxy-server", Category: CategoryProxy, Action: ActionFlag,
		Any: []string{"github.com/ginuerzh/gost", "github.com/go-gost/gost", "github.com/fatedier/frp",
			"github.com/jpillora/chisel", "github.com/xtls/xray-core", "github.com/v2fly/v2ray-core",
			"github.com/shadowsocks/go-shadowsocks2", "github.com/shadowsocks/shadowsocks-rust"},
		MinAny: 1,
	},
	{
		// An evilginx phishlet, the config that names the sign-in page to
		// copy. The evilginx binary embeds the same keys.
		ID: "phishing-phishlet", Category: CategoryPhishing, Action: ActionBlock,
		All: []string{"phish_sub", "orig_sub"}, Any: []string{"proxy_hosts", "sub_filters", "auth_tokens", "auth_urls"}, MinAny: 2,
	},
	{
		// A reverse proxy in front of a real sign-in page. It swaps the
		// provider's host for its own in every response, and drops the
		// provider's content security policy so its own script can run.
		// Naming the host and the header is not enough: a bundled server
		// that offers Google sign-in and sets its own policy has both.
		ID: "phishing-login-relay", Category: CategoryPhishing, Action: ActionBlock,
		All:  []string{"content-security-policy"},
		Code: []codeForm{signInHostRewrite, policyRemoval},
	},
	{
		// A script injected into Google's sign-in page: it hooks the page's
		// own Next buttons and sends the form and cookies away. Browser
		// tests that sign in to Google use the same button ids and save the
		// session, so two ways of collecting or sending data are required,
		// and one must be a call that sends it from the page.
		ID: "phishing-login-capture", Category: CategoryPhishing, Action: ActionBlock,
		All: []string{"identifiernext", "passwordnext", "document.cookie"},
		Any: []string{"sendbeacon", "keepalive", "localstorage", "xmlhttprequest.prototype"}, MinAny: 2,
		Code: []codeForm{pageSend},
	},
}

// codeForm is a piece of code that can be written in several ways. The
// expression is slow, so it is searched only in the text around its anchors.
type codeForm struct {
	anchors []string
	re      *regexp.Regexp
}

// Parts of the expressions below, which match lowercased text.
const (
	// A sign-in host, with its dots escaped or not.
	reHost = `(?:accounts\\*\.google|login\\*\.microsoftonline|login\\*\.live)\\*\.com`
	// What can precede the host inside a string: a scheme and slashes, plain,
	// escaped or percent-encoded.
	reScheme = `(?:https?\??)?(?::|%3a)?(?:\\*/|%2f)*`
	// The start of a string literal, with Python and Go prefixes.
	reQuote = "(?:\\[\\]byte\\(\\s*)?[bruf]?[bruf]?[\"'`]"
	reEnd   = "[\"'`]"
	// The flags of a global JavaScript expression. They are listed because
	// the path of Google's sign-in script, /gsi/client, looks like flags.
	reGlobal = `/(?:g|gi|ig|gm|mg|gu|gim|igm)\b`
	rePolicy = `content-security-policy(?:-report-only)?`
	// The rest of a list of header names.
	reNames = `[^\[\](){}]*`
	// What follows a test for the header when the code then skips it.
	reSkip = `\s*\{?\s*(?:return|continue|next)\b`
)

var (
	// signInHostRewrite is code that replaces a sign-in host.
	signInHostRewrite = codeForm{
		anchors: hostAnchors("accounts.google", "login.microsoftonline", "login.live"),
		re: anyOf(
			// The host is the first argument: JavaScript, Python, Ruby, PHP.
			`(?:replace|replaceall|replacefirst|sub|split|regexp|compile|newreplacer)\(\s*(?:new\s+regexp\(\s*)?(?:`+reQuote+`[~#@/]?|/)`+reScheme+reHost,
			// The host is the second argument: Go.
			`(?:strings|bytes)\.replace(?:all)?\([^,;]+,\s*`+reQuote+reScheme+reHost,
			// A global expression, perhaps kept in a variable.
			`(?:accounts\\+\.google|login\\+\.microsoftonline|login\\+\.live)\\+\.com`+reGlobal,
			`[=(:,]\s*/`+reHost+reGlobal,
			// nginx.
			`(?:subs?_filter|proxy_cookie_domain)\s+["']?`+reScheme+reHost,
		),
	}

	// policyRemoval is code that drops the content security policy from a
	// response, or copies every header but that one.
	policyRemoval = codeForm{
		anchors: []string{"content-security-policy"},
		re: anyOf(
			// headers.delete("..."), delete headers["..."], h.Del("..."),
			// headers.pop("..."), proxy_hide_header ...
			`\b(?:delete|remove|removeheader|header_remove|del|pop|unset|proxy_hide_header)\b[^\n;=,)]*`+rePolicy,
			// delete(header, "...") in Go.
			`\bdelete\([^,;)]+,\s*`+reQuote+rePolicy,
			// if (key === "...") return
			`==\s*`+reQuote+rePolicy+reEnd+`[^\n;{}]*[):]`+reSkip,
			// key !== "..." && set(key, value)
			`!==?\s*`+reQuote+rePolicy,
			reQuote+rePolicy+reEnd+`\s*!==?`,
			// if (["...", "..."].includes(key)) return
			reQuote+rePolicy+reEnd+reNames+`[\])}]+\s*\.(?:includes|has|contains|include\?)\([^;{}\n]*\)`+reSkip,
			// if key in ("...", "..."): continue
			`\bin\s*[\[({]`+reNames+rePolicy+reNames+`[\])}]\s*:`+reSkip,
			// const stripHeaders = ["...", "..."]
			`(?:delete|remove|strip|drop|skip|exclude|ignore|blocked)[a-z_]*\s*:?=\s*[a-z_ .\[\]]*[\[({]+`+reNames+rePolicy,
		),
	}

	// pageSend is a call that sends data from inside a page, or a hook on
	// the page's own requests.
	pageSend = codeForm{
		anchors: []string{"sendbeacon", "xmlhttprequest.prototype", "keepalive"},
		re:      anyOf(`sendbeacon\(`, `xmlhttprequest\.prototype`, `\bfetch\([^;]*keepalive["']?\s*:\s*(?:true|!0)`),
	}
)

func anyOf(forms ...string) *regexp.Regexp { return regexp.MustCompile(strings.Join(forms, "|")) }

// hostAnchors returns hosts as they appear in a string, in an expression and
// in an expression inside a string.
func hostAnchors(hosts ...string) []string {
	var out []string
	for _, h := range hosts {
		out = append(out, h, strings.ReplaceAll(h, ".", `\.`), strings.ReplaceAll(h, ".", `\\.`))
	}
	return out
}

// match reports whether the code occurs in lower, looking only at the
// codeContext bytes on each side of an anchor. It takes the bytes it looks at
// from budget, and looks no further once that is spent.
func (c codeForm) match(lower []byte, budget *int64) bool {
	for _, a := range c.anchors {
		anchor := []byte(a)
		for at := bytes.Index(lower, anchor); at >= 0; {
			start, end := max(0, at-codeContext), at
			// Anchors whose surroundings overlap are searched as one piece,
			// so text that repeats an anchor is still read once.
			for next := 0; next >= 0; next = bytes.Index(lower[end:min(len(lower), end+2*codeContext)], anchor) {
				end += next + len(anchor)
			}
			text := lower[start:min(len(lower), end+codeContext)]
			if *budget -= int64(len(text)); *budget < 0 {
				return false
			}
			if c.re.Match(text) {
				return true
			}
			next := bytes.Index(lower[end:], anchor)
			if next < 0 {
				break
			}
			at = end + next
		}
	}
	return false
}

const (
	// MaxFileBytes caps the size of one scanned file. Larger files are
	// counted as skipped; miner and scanner binaries are a few MiB.
	MaxFileBytes = 64 << 20
	// MaxTotalBytes caps the bytes read per scanned tree so one huge image
	// cannot stall the deploy pipeline. Stats.Truncated reports hitting it.
	MaxTotalBytes = 2 << 30
	chunkBytes    = 4 << 20
	// codeContext is how far from its anchor a codeForm is searched.
	codeContext = 512
	// maxCodeBytes caps the text searched for codeForms per scanned tree.
	// Ordinary images use a small part of it; one filled with anchors would
	// take minutes. Stats.Truncated reports hitting it.
	maxCodeBytes = 64 << 20
)

// Stats summarises a tree scan.
type Stats struct {
	Files     int
	Bytes     int64
	Skipped   int
	Truncated bool
}

var skippedExtensions = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".svg": true,
	".mp3": true, ".mp4": true, ".webm": true, ".ogg": true, ".wav": true, ".mov": true, ".avi": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true, ".pdf": true,
	".zip": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".zst": true, ".7z": true, ".jar": true,
}

// compiled splits the search in two so most files are read once and
// searched for few patterns. Every file is searched for the first patterns:
// the All patterns of each rule, or its Any patterns when it has no All.
// The Any patterns and the code of a rule are searched only in files where
// all of its All patterns were found.
type compiled struct {
	first search
	// overlap is how much of a chunk is searched again with the next one.
	overlap int
}

// search is what one pass over a file looks for.
type search struct {
	patterns [][]byte
	code     []codeForm
}

var ruleSet = compile(Rules)

func compile(rules []Rule) compiled {
	seen := map[string]bool{}
	c := compiled{overlap: 2 * codeContext}
	for _, r := range rules {
		first := r.All
		if len(first) == 0 {
			first = r.Any
		}
		for _, p := range first {
			if !seen[p] {
				seen[p] = true
				c.first.patterns = append(c.first.patterns, []byte(p))
			}
		}
		for _, p := range append(append([]string(nil), r.All...), r.Any...) {
			c.overlap = max(c.overlap, len(p)-1)
		}
	}
	return c
}

// secondSearch returns what is left to search for in a file whose first
// patterns are in found. Usually there is nothing.
func secondSearch(found map[string]bool) search {
	var out search
	for _, r := range Rules {
		if len(r.All) == 0 || !hasAll(r, found) {
			continue
		}
		for _, p := range r.Any {
			out.patterns = append(out.patterns, []byte(p))
		}
		out.code = append(out.code, r.Code...)
	}
	return out
}

func hasAll(r Rule, found map[string]bool) bool {
	for _, p := range r.All {
		if !found[p] {
			return false
		}
	}
	return true
}

func hasCode(r Rule, found map[string]bool) bool {
	for _, c := range r.Code {
		if !found[c.re.String()] {
			return false
		}
	}
	return true
}

// ScanBytes matches the rules against one file's contents.
func ScanBytes(path string, data []byte) []Finding {
	lower := bytes.ToLower(data)
	found := map[string]bool{}
	budget := int64(maxCodeBytes)
	matchChunk(lower, ruleSet.first, found, &budget)
	matchChunk(lower, secondSearch(found), found, &budget)
	return evaluate(path, found)
}

func matchChunk(lower []byte, want search, found map[string]bool, budget *int64) {
	for _, p := range want.patterns {
		if !found[string(p)] && bytes.Contains(lower, p) {
			found[string(p)] = true
		}
	}
	for _, c := range want.code {
		if !found[c.re.String()] && c.match(lower, budget) {
			found[c.re.String()] = true
		}
	}
}

func evaluate(path string, found map[string]bool) []Finding {
	var out []Finding
	for _, r := range Rules {
		if !hasAll(r, found) {
			continue
		}
		n := 0
		for _, p := range r.Any {
			if found[p] {
				n++
			}
		}
		if n < r.MinAny || !hasCode(r, found) {
			continue
		}
		out = append(out, Finding{Path: path, RuleID: r.ID, Category: r.Category, Action: r.Action})
	}
	return out
}

// ScanTree walks dir and scans every regular file. Symlinks are not
// followed. Paths in findings are relative to dir with forward slashes.
func ScanTree(ctx context.Context, dir string) ([]Finding, Stats, error) {
	var findings []Finding
	var stats Stats
	budget := int64(maxCodeBytes)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if skippedExtensions[strings.ToLower(filepath.Ext(p))] {
			stats.Skipped++
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("stat %q: %w", p, err)
		}
		if info.Size() > MaxFileBytes || stats.Bytes+info.Size() > MaxTotalBytes {
			stats.Skipped++
			stats.Truncated = stats.Truncated || stats.Bytes+info.Size() > MaxTotalBytes
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		found, n, err := scanFile(p, &budget)
		if err != nil {
			return err
		}
		stats.Files++
		stats.Bytes += n
		findings = append(findings, evaluate(filepath.ToSlash(rel), found)...)
		return nil
	})
	stats.Truncated = stats.Truncated || budget < 0
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].Path != findings[j].Path {
			return findings[i].Path < findings[j].Path
		}
		return findings[i].RuleID < findings[j].RuleID
	})
	return findings, stats, err
}

// scanFile searches p for the first patterns and, when a rule needs more,
// reads it again for the rest. The returned size counts the file once.
func scanFile(p string, budget *int64) (map[string]bool, int64, error) {
	f, err := os.Open(p) //nolint:gosec,forbidigo // p comes from WalkDir over the staged image root and is a regular file.
	if err != nil {
		return nil, 0, fmt.Errorf("open %q: %w", p, err)
	}
	defer func() { _ = f.Close() }()
	found := map[string]bool{}
	buf := make([]byte, chunkBytes+ruleSet.overlap)
	total, err := matchReader(f, buf, ruleSet.first, found, budget)
	if err != nil {
		return nil, total, fmt.Errorf("read %q: %w", p, err)
	}
	second := secondSearch(found)
	if len(second.patterns) == 0 && len(second.code) == 0 {
		return found, total, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, total, fmt.Errorf("rewind %q: %w", p, err)
	}
	if _, err := matchReader(f, buf, second, found, budget); err != nil {
		return nil, total, fmt.Errorf("read %q: %w", p, err)
	}
	return found, total, nil
}

// matchReader reads r in overlapping chunks, so a match across a chunk
// boundary is still seen.
func matchReader(r io.Reader, buf []byte, want search, found map[string]bool, budget *int64) (int64, error) {
	carry := 0
	var total int64
	for {
		n, err := io.ReadFull(r, buf[carry:])
		total += int64(n)
		window := buf[:carry+n]
		matchChunk(bytes.ToLower(window), want, found, budget)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
		carry = min(ruleSet.overlap, len(window))
		copy(buf, window[len(window)-carry:])
	}
}

// Blocking reports whether any finding fails the deploy.
func Blocking(findings []Finding) bool {
	for _, f := range findings {
		if f.Action == ActionBlock {
			return true
		}
	}
	return false
}
