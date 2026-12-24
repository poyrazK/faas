package main

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"time"
)

// sessionResults follows which finished tool calls a harness has written to
// its session files, for one that appends them only after it has sent the
// next model call (Claude Code, about 100 ms later). Without the wait a
// checkpoint would hold a step's files and not its result
// (ADR-20261224190000).
type sessionResults struct {
	home    string
	paths   []string
	id      *regexp.Regexp
	written map[string]bool
	missing map[string]bool
	read    map[string]int64 // how much of each file has been searched
}

func newSessionResults(key, home string, paths []string) *sessionResults {
	return &sessionResults{home: home, paths: paths, id: regexp.MustCompile(`"` + regexp.QuoteMeta(key) + `"\s*:\s*"([^"]{1,256})"`),
		written: map[string]bool{}, missing: map[string]bool{}, read: map[string]int64{}}
}

// expect notes the results a model call carries, and leaves its body whole.
func (s *sessionResults) expect(r *http.Request) {
	body, err := io.ReadAll(r.Body)
	rest := io.Reader(bytes.NewReader(body))
	if err != nil { // the relay meets the same end
		rest = io.MultiReader(rest, failedReader{err})
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{rest, r.Body}
	for _, m := range s.id.FindAllSubmatch(body, -1) {
		if id := string(m[1]); !s.written[id] {
			s.missing[id] = true
		}
	}
}

// wait returns once the session holds every expected result, or false after
// limit. What was missing then is not waited for again.
func (s *sessionResults) wait(limit time.Duration) bool {
	for deadline := time.Now().Add(limit); ; time.Sleep(5 * time.Millisecond) {
		if len(s.missing) == 0 {
			return true
		}
		s.search()
		if len(s.missing) > 0 && !time.Now().Before(deadline) {
			clear(s.missing)
			return false
		}
	}
}

// search reads what the session files gained since the last time.
func (s *sessionResults) search() {
	root, err := os.OpenRoot(s.home)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	for _, p := range s.paths {
		_ = fs.WalkDir(root.FS(), p, func(name string, entry fs.DirEntry, err error) error {
			if err == nil && entry.Type().IsRegular() {
				s.file(root, name)
			}
			return nil
		})
	}
}

func (s *sessionResults) file(root *os.Root, name string) {
	info, err := root.Lstat(name)
	if err != nil || info.Size() <= s.read[name] {
		return
	}
	f, err := root.Open(name)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	from := s.read[name]
	added, err := io.ReadAll(io.NewSectionReader(f, from, info.Size()-from))
	if err != nil {
		return
	}
	end := bytes.LastIndexByte(added, '\n') + 1 // the rest of a line may still come
	for _, m := range s.id.FindAllSubmatch(added, -1) {
		s.written[string(m[1])] = true
		delete(s.missing, string(m[1]))
	}
	s.read[name] = from + int64(end)
}

type failedReader struct{ err error }

func (r failedReader) Read([]byte) (int, error) { return 0, r.err }
