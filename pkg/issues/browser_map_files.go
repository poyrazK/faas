// adr: 20261230093736
package issues

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// PackedBrowserMap is one script's map as it is stored.
type PackedBrowserMap struct {
	Path, BundleSHA256, MapSHA256 string
	Content                       []byte
}

// ErrBrowserMapTooLarge is a map over the size limit without its source text.
var ErrBrowserMapTooLarge = fmt.Errorf("larger than %d MiB without its source text", api.IssueBrowserSourceMapMaxBytes>>20)

// PackBrowserMap checks a map and compresses what mapping needs.
func PackBrowserMap(script, bundleSHA256 string, raw []byte) (PackedBrowserMap, error) {
	parsed, err := ParseBrowserSourceMap(raw)
	if err != nil {
		return PackedBrowserMap{}, err
	}
	stored, err := parsed.Encode()
	if err != nil {
		return PackedBrowserMap{}, err
	}
	if len(stored) > api.IssueBrowserSourceMapMaxBytes {
		return PackedBrowserMap{}, ErrBrowserMapTooLarge
	}
	var packed bytes.Buffer
	w := gzip.NewWriter(&packed)
	if _, err = w.Write(stored); err == nil {
		err = w.Close()
	}
	sum := sha256.Sum256(stored)
	return PackedBrowserMap{Path: script, BundleSHA256: bundleSHA256, MapSHA256: hex.EncodeToString(sum[:]), Content: packed.Bytes()}, err
}

// ValidBrowserMapPrefix reports whether prefix is a path a site can serve a
// directory at, such as /_next/static.
func ValidBrowserMapPrefix(prefix string) bool {
	return strings.HasPrefix(prefix, "/") && !strings.ContainsAny(prefix, "?#\\\x00") && len(prefix) <= api.IssueMaxTypeBytes
}

// WalkBrowserMaps visits each script of a build output with its map. A script
// without a map has an error that is fs.ErrNotExist. No source text is read
// into the result.
func WalkBrowserMaps(root fs.FS, prefix string, visit func(name string, m api.IssueBrowserSourceMapUpload, err error) error) error {
	return fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") {
			return fs.SkipDir
		}
		if ext := path.Ext(name); !d.Type().IsRegular() || ext != ".js" && ext != ".mjs" {
			return nil
		}
		m, err := readBrowserMap(root, name)
		m.Path = path.Join(prefix, name)
		return visit(name, m, err)
	})
}

func readBrowserMap(root fs.FS, name string) (api.IssueBrowserSourceMapUpload, error) {
	var out api.IssueBrowserSourceMapUpload
	script, err := readBrowserFile(root, name)
	if err != nil {
		return out, err
	}
	file, err := BrowserMapFile(script, name)
	if err != nil {
		return out, err
	}
	raw, err := readBrowserFile(root, file)
	if err != nil {
		return out, err
	}
	if raw, err = WithoutSourceText(raw); err != nil {
		return out, err
	}
	if len(raw) > api.IssueBrowserSourceMapMaxBytes {
		return out, ErrBrowserMapTooLarge
	}
	sum := sha256.Sum256(script)
	out.BundleSHA256, out.Map = hex.EncodeToString(sum[:]), raw
	return out, nil
}

func readBrowserFile(root fs.FS, name string) ([]byte, error) {
	const limit = api.IssueSourceMapBundlesMaxBytes
	// A pipe would block, so look before opening.
	if info, err := fs.Stat(root, name); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && len(raw) > limit {
		err = fmt.Errorf("%s is larger than %d MiB", name, limit>>20)
	}
	return raw, err
}

// BrowserMapBuild names the build whose maps a handoff carries.
type BrowserMapBuild struct {
	BuildID      string `json:"build_id"`
	DeploymentID string `json:"deployment_id"`
	SourceSHA256 string `json:"source_sha256"`
}

// BrowserMapSummary says what a build could not collect.
type BrowserMapSummary struct {
	Without  int      `json:"without,omitempty"` // scripts without a map
	Problems []string `json:"problems,omitempty"`
}

func (s *BrowserMapSummary) problem(format string, args ...any) {
	if len(s.Problems) < api.IssueBrowserSourceMapProblemsMax {
		s.Problems = append(s.Problems, safetext.Truncate(fmt.Sprintf(format, args...), api.IssueMaxTypeBytes))
	}
}

// The handoff is a gzip tar: the build, each map under its served path, and
// the summary. Tar gives every size before the content.
const (
	browserMapBuildEntry   = "build.json"
	browserMapSummaryEntry = "summary.json"
	browserMapEntryPrefix  = "maps"
	browserMapDigestRecord = "GREGALE.bundle_sha256"
)

var (
	errBrowserMapHandoff = errors.New("the builder's browser source maps are damaged")
	errStopBrowserMaps   = errors.New("stop")
)

// WriteBrowserMapHandoff collects the maps of a build's final filesystem. What
// it cannot read goes in the summary; only a failed write is an error.
func WriteBrowserMapHandoff(w io.Writer, build BrowserMapBuild, rootfs fs.FS, dirs []api.IssueBrowserSourceMapDirectory) error {
	written := &countingWriter{w: w}
	gz := gzip.NewWriter(written)
	tw := tar.NewWriter(gz)
	if err := writeTarJSON(tw, browserMapBuildEntry, build); err != nil {
		return err
	}
	var summary BrowserMapSummary
	count := 0
	for _, dir := range dirs {
		root, err := fs.Sub(rootfs, strings.TrimPrefix(dir.Directory, "/"))
		if err == nil {
			err = WalkBrowserMaps(root, dir.Prefix(), func(name string, m api.IssueBrowserSourceMapUpload, err error) error {
				switch {
				case errors.Is(err, fs.ErrNotExist):
					summary.Without++
					return nil
				case err != nil:
					summary.problem("%s: %v", name, err)
					return nil
				case count == api.IssueBrowserSourceMapsPerDeployment || written.n+int64(len(m.Map)) > api.IssueBrowserSourceMapsBuildMaxBytes:
					summary.problem("%s and later scripts are over the limit of %d maps and %d MiB", name, api.IssueBrowserSourceMapsPerDeployment, api.IssueBrowserSourceMapsBuildMaxBytes>>20)
					return errStopBrowserMaps
				}
				count++
				h := &tar.Header{Name: browserMapEntryPrefix + m.Path, Mode: 0o600, Size: int64(len(m.Map)), Format: tar.FormatPAX,
					PAXRecords: map[string]string{browserMapDigestRecord: m.BundleSHA256}}
				if err := tw.WriteHeader(h); err != nil {
					return fmt.Errorf("%w: %w", errBrowserMapHandoff, err)
				}
				if _, err := tw.Write(m.Map); err != nil {
					return fmt.Errorf("%w: %w", errBrowserMapHandoff, err)
				}
				return nil
			})
		}
		if errors.Is(err, errStopBrowserMaps) {
			break
		}
		if errors.Is(err, errBrowserMapHandoff) {
			return err
		}
		if err != nil {
			summary.problem("%s: %v", dir.Directory, err)
		}
	}
	return errors.Join(writeTarJSON(tw, browserMapSummaryEntry, summary), tw.Close(), gz.Close())
}

func writeTarJSON(tw *tar.Writer, name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(raw))}); err != nil {
		return err
	}
	_, err = tw.Write(raw)
	return err
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// ReadBrowserMapHandoff checks what a builder VM wrote. The VM ran the
// customer's build, so nothing in the handoff is trusted: a bad map is left
// out and named in the summary.
func ReadBrowserMapHandoff(r io.Reader, want BrowserMapBuild) ([]PackedBrowserMap, BrowserMapSummary, error) {
	var (
		out      []PackedBrowserMap
		summary  BrowserMapSummary
		problems BrowserMapSummary
		stored   int
	)
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, summary, errBrowserMapHandoff
	}
	tr := tar.NewReader(io.LimitReader(gz, api.IssueBrowserSourceMapsBuildReadMaxBytes))
	var build BrowserMapBuild
	if h, err := tr.Next(); err != nil || h.Name != browserMapBuildEntry || readTarJSON(tr, h, &build) != nil || build != want {
		return nil, summary, errors.New("the builder's browser source maps are not from this build")
	}
	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if err != nil {
			return nil, summary, errBrowserMapHandoff // Also when the summary is missing.
		}
		if h.Name == browserMapSummaryEntry {
			if readTarJSON(tr, h, &summary) != nil {
				return nil, summary, errBrowserMapHandoff
			}
			for _, p := range summary.Problems {
				problems.problem("%s", p)
			}
			summary.Problems = problems.Problems
			return out, summary, nil
		}
		script, digest := strings.TrimPrefix(h.Name, browserMapEntryPrefix), h.PAXRecords[browserMapDigestRecord]
		if h.Typeflag != tar.TypeReg || h.Size > api.IssueBrowserSourceMapMaxBytes || len(seen) == api.IssueBrowserSourceMapsPerDeployment {
			return nil, summary, errBrowserMapHandoff
		}
		if !ValidBrowserBundle(script, digest) || seen[script] {
			problems.problem("%q is not a script path, or is there twice", script)
			continue
		}
		seen[script] = true
		raw, err := io.ReadAll(tr)
		if err != nil {
			return nil, summary, errBrowserMapHandoff
		}
		packed, err := PackBrowserMap(script, digest, raw)
		if err != nil {
			problems.problem("%s: %v", script, err)
			continue
		}
		if stored += len(packed.Content); stored > api.IssueBrowserSourceMapsBuildMaxBytes {
			return nil, summary, errBrowserMapHandoff
		}
		out = append(out, packed)
	}
}

func readTarJSON(tr *tar.Reader, h *tar.Header, out any) error {
	if h.Size > api.IssueSourceMapBuildMetadataMaxBytes {
		return errBrowserMapHandoff
	}
	return json.NewDecoder(tr).Decode(out)
}
