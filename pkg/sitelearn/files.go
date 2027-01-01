package sitelearn

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// manifestName records which files a run wrote, so the next one replaces
// only those and never a file somebody edited.
const manifestName = "pages.json"

type manifest struct {
	Comment string         `json:"comment"`
	Pages   []manifestPage `json:"pages"`
}

type manifestPage struct {
	File   string `json:"file"`
	URL    string `json:"url"`
	Source string `json:"source"`
	SHA256 string `json:"sha256"`
}

// Changes says what Save did, by file name.
type Changes struct {
	Added     []string `json:"added"`
	Updated   []string `json:"updated"`
	Removed   []string `json:"removed"`
	Unchanged int      `json:"unchanged"`
	// Kept files were edited or deleted by hand, and stay that way.
	Kept []string `json:"kept"`
}

// Sources lists the addresses earlier runs read into dir, and the pages each
// one gave.
func Sources(dir string) (order []string, pages map[string][]string, err error) {
	m, err := readManifest(dir)
	if err != nil {
		return nil, nil, err
	}
	pages = map[string][]string{}
	for _, p := range m.Pages {
		if pages[p.Source] == nil {
			order = append(order, p.Source)
		}
		pages[p.Source] = append(pages[p.Source], p.URL)
	}
	return order, pages, nil
}

// Save writes each page to its own file in dir. source is the address the
// developer gave, the same on every refresh.
func Save(dir, source string, site *Site) (Changes, error) {
	changes := Changes{Added: []string{}, Updated: []string{}, Removed: []string{}, Kept: []string{}}
	m, err := readManifest(dir)
	if err != nil {
		return changes, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return changes, err
	}
	for _, page := range site.Pages {
		if err := m.save(dir, source, page, &changes); err != nil {
			return changes, err
		}
	}
	if err := m.remove(dir, site, &changes); err != nil {
		return changes, err
	}
	m.Comment = "Written by gregale agent knowledge import. Edit or delete any page: a refresh keeps your change."
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return changes, err
	}
	return changes, os.WriteFile(filepath.Join(dir, manifestName), append(data, '\n'), 0o644)
}

func (m *manifest) save(dir, source string, page Page, changes *Changes) error {
	content := pageFile(page)
	i := slices.IndexFunc(m.Pages, func(p manifestPage) bool { return p.URL == page.URL })
	if i < 0 {
		name, err := m.freeName(dir, page.URL)
		if err != nil {
			return err
		}
		m.Pages = append(m.Pages, manifestPage{File: name, URL: page.URL, Source: source, SHA256: sum(content)})
		changes.Added = append(changes.Added, name)
		return os.WriteFile(filepath.Join(dir, name), content, 0o644)
	}
	entry := &m.Pages[i]
	current, err := readRegular(filepath.Join(dir, entry.File))
	if err != nil {
		return err
	}
	switch {
	case current != nil && sum(current) == sum(content):
		changes.Unchanged++
	case current == nil || sum(current) != entry.SHA256:
		changes.Kept = append(changes.Kept, entry.File)
		return nil
	default:
		changes.Updated = append(changes.Updated, entry.File)
		if err := os.WriteFile(filepath.Join(dir, entry.File), content, 0o644); err != nil {
			return err
		}
	}
	entry.SHA256 = sum(content)
	return nil
}

// remove drops the files of pages the site no longer has. A page that only
// failed to load is not one of them.
func (m *manifest) remove(dir string, site *Site, changes *Changes) error {
	var left []manifestPage
	for _, p := range m.Pages {
		if !slices.Contains(site.Gone, p.URL) || slices.ContainsFunc(site.Pages, func(page Page) bool { return page.URL == p.URL }) {
			left = append(left, p)
			continue
		}
		current, err := readRegular(filepath.Join(dir, p.File))
		if err != nil {
			return err
		}
		if current == nil {
			continue
		}
		if sum(current) != p.SHA256 {
			left = append(left, p)
			changes.Kept = append(changes.Kept, p.File)
			continue
		}
		if err := os.Remove(filepath.Join(dir, p.File)); err != nil {
			return err
		}
		changes.Removed = append(changes.Removed, p.File)
	}
	m.Pages = left
	return nil
}

// pageFile is the format the agent's search reads: title, address, text.
func pageFile(page Page) []byte {
	return fmt.Appendf(nil, "# %s\n\nURL: %s\n\n%s\n", page.Title, page.URL, page.Text)
}

func sum(content []byte) string {
	// Git may check the file out with other line ends.
	digest := sha256.Sum256([]byte(strings.ReplaceAll(string(content), "\r\n", "\n")))
	return hex.EncodeToString(digest[:])
}

func readManifest(dir string) (*manifest, error) {
	name := filepath.Join(dir, manifestName)
	data, err := readRegular(name)
	if err != nil || data == nil {
		return &manifest{}, err
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	for _, p := range m.Pages {
		if p.File != filepath.Base(p.File) || strings.ContainsAny(p.File, `/\`) || !strings.HasSuffix(p.File, ".md") {
			return nil, fmt.Errorf("%s names %q, which is not a page's file", name, p.File)
		}
	}
	return &m, nil
}

// readRegular returns nil for a file that is not there.
func readRegular(name string) ([]byte, error) {
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	data, err := os.ReadFile(name)
	if data == nil && err == nil {
		data = []byte{}
	}
	return data, err
}

// freeName turns an address into a file name nothing uses yet.
func (m *manifest) freeName(dir, address string) (string, error) {
	base := fileBase(address)
	for i := 1; ; i++ {
		name := base + ".md"
		if i > 1 {
			name = fmt.Sprintf("%s-%d.md", base, i)
		}
		if slices.ContainsFunc(m.Pages, func(p manifestPage) bool { return strings.EqualFold(p.File, name) }) {
			continue
		}
		_, err := os.Lstat(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
	}
}

func fileBase(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return "page"
	}
	var b strings.Builder
	for _, r := range strings.ToLower(strings.Trim(u.Path, "/")) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if s := b.String(); s != "" && !strings.HasSuffix(s, "-") {
			b.WriteByte('-')
		}
	}
	name := strings.Trim(cutText(b.String(), 80), "-")
	if name == "" && strings.Trim(u.Path, "/") == "" {
		return "home"
	}
	if name == "" {
		return "page"
	}
	return name
}
