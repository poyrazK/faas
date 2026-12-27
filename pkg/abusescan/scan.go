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

// Rule matches a file when every All pattern and at least MinAny of the Any
// patterns occur in it. Patterns are lowercase.
type Rule struct {
	ID       string
	Category Category
	Action   Action
	All      []string
	Any      []string
	MinAny   int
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
		ID: "phishing-login-relay", Category: CategoryPhishing, Action: ActionBlock,
		All:    []string{"content-security-policy"},
		Any:    hostRewrites("accounts.google.com", "login.microsoftonline.com", "login.live.com"),
		MinAny: 1,
	},
	{
		// A script injected into Google's sign-in page: it hooks the page's
		// own Next buttons and sends the form and cookies away. Browser
		// tests that sign in to Google use the same button ids, so two ways
		// of collecting or sending data are required as well.
		ID: "phishing-login-capture", Category: CategoryPhishing, Action: ActionBlock,
		All: []string{"identifiernext", "passwordnext", "document.cookie"},
		Any: []string{"sendbeacon", "keepalive", "localstorage", "xmlhttprequest.prototype"}, MinAny: 2,
	},
}

// hostRewrites returns the string forms of code that replaces one of hosts
// with another value: replace or replaceAll on a quoted host or URL, and a
// global regular expression.
func hostRewrites(hosts ...string) []string {
	var out []string
	for _, h := range hosts {
		for _, fn := range []string{"replace(", "replaceall("} {
			for _, quote := range []string{`"`, "'", "`"} {
				out = append(out, fn+quote+h, fn+quote+"https://"+h)
			}
		}
		out = append(out, "/"+h+"/g", strings.ReplaceAll(h, ".", `\.`)+"/g")
	}
	return out
}

const (
	// MaxFileBytes caps the size of one scanned file. Larger files are
	// counted as skipped; miner and scanner binaries are a few MiB.
	MaxFileBytes = 64 << 20
	// MaxTotalBytes caps the bytes read per scanned tree so one huge image
	// cannot stall the deploy pipeline. Stats.Truncated reports hitting it.
	MaxTotalBytes = 2 << 30
	chunkBytes    = 4 << 20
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
// The Any patterns of a rule are searched only in files where all of its
// All patterns were found.
type compiled struct {
	first  [][]byte
	maxLen int
}

var ruleSet = compile(Rules)

func compile(rules []Rule) compiled {
	seen := map[string]bool{}
	var c compiled
	for _, r := range rules {
		first := r.All
		if len(first) == 0 {
			first = r.Any
		}
		for _, p := range first {
			if !seen[p] {
				seen[p] = true
				c.first = append(c.first, []byte(p))
			}
		}
		for _, p := range append(append([]string(nil), r.All...), r.Any...) {
			c.maxLen = max(c.maxLen, len(p))
		}
	}
	return c
}

// secondPatterns returns the patterns left to search for in a file whose
// first patterns are in found. Usually there are none.
func secondPatterns(found map[string]bool) [][]byte {
	var out [][]byte
	for _, r := range Rules {
		if len(r.All) == 0 || !hasAll(r, found) {
			continue
		}
		for _, p := range r.Any {
			out = append(out, []byte(p))
		}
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

// ScanBytes matches the rules against one file's contents.
func ScanBytes(path string, data []byte) []Finding {
	lower := bytes.ToLower(data)
	found := map[string]bool{}
	matchChunk(lower, ruleSet.first, found)
	matchChunk(lower, secondPatterns(found), found)
	return evaluate(path, found)
}

func matchChunk(lower []byte, patterns [][]byte, found map[string]bool) {
	for _, p := range patterns {
		if !found[string(p)] && bytes.Contains(lower, p) {
			found[string(p)] = true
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
		if n < r.MinAny {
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
		found, n, err := scanFile(p)
		if err != nil {
			return err
		}
		stats.Files++
		stats.Bytes += n
		findings = append(findings, evaluate(filepath.ToSlash(rel), found)...)
		return nil
	})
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
func scanFile(p string) (map[string]bool, int64, error) {
	f, err := os.Open(p) //nolint:gosec,forbidigo // p comes from WalkDir over the staged image root and is a regular file.
	if err != nil {
		return nil, 0, fmt.Errorf("open %q: %w", p, err)
	}
	defer func() { _ = f.Close() }()
	found := map[string]bool{}
	buf := make([]byte, chunkBytes+ruleSet.maxLen-1)
	total, err := matchReader(f, buf, ruleSet.first, found)
	if err != nil {
		return nil, total, fmt.Errorf("read %q: %w", p, err)
	}
	second := secondPatterns(found)
	if len(second) == 0 {
		return found, total, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, total, fmt.Errorf("rewind %q: %w", p, err)
	}
	if _, err := matchReader(f, buf, second, found); err != nil {
		return nil, total, fmt.Errorf("read %q: %w", p, err)
	}
	return found, total, nil
}

// matchReader reads r in chunks that overlap by the longest pattern, so a
// match across a chunk boundary is still seen.
func matchReader(r io.Reader, buf []byte, patterns [][]byte, found map[string]bool) (int64, error) {
	overlap := ruleSet.maxLen - 1
	carry := 0
	var total int64
	for {
		n, err := io.ReadFull(r, buf[carry:])
		total += int64(n)
		window := buf[:carry+n]
		matchChunk(bytes.ToLower(window), patterns, found)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
		carry = min(overlap, len(window))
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
