package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"
)

// SandboxFileSearchRequest selects regular files by basename, literal text,
// or both. Paths in the result are relative to the workspace root.
type SandboxFileSearchRequest struct {
	Path          string `json:"path,omitempty" jsonschema:"Directory inside /workspace. Defaults to the workspace root."`
	NameGlob      string `json:"name_glob,omitempty" jsonschema:"Case-sensitive filename glob such as *.go. No directory separators."`
	Text          string `json:"text,omitempty" jsonschema:"Literal text to find within lines. Give text or name_glob or both."`
	IgnoreCase    bool   `json:"ignore_case,omitempty" jsonschema:"Ignore case when matching text."`
	IncludeHidden bool   `json:"include_hidden,omitempty" jsonschema:"Include entries whose names start with a dot."`
	MaxDepth      int    `json:"max_depth,omitempty" jsonschema:"Directory levels to search. 1 reads direct children only. Defaults to 16."`
	Limit         int    `json:"limit,omitempty" jsonschema:"Maximum matches from 1 to 100. Defaults to 50."`
}

func (r SandboxFileSearchRequest) Validate() *Problem {
	if len(r.Path) > SandboxFilePathMaxBytes || !utf8.ValidString(r.Path) || strings.ContainsRune(r.Path, 0) {
		return ErrValidation("path must be at most 4096 bytes of UTF-8 without NUL")
	}
	if r.Text == "" && r.NameGlob == "" {
		return ErrValidation("provide text, name_glob or both")
	}
	if r.IgnoreCase && r.Text == "" {
		return ErrValidation("ignore_case requires text")
	}
	for _, s := range []string{r.Text, r.NameGlob} {
		if len(s) > SandboxFileSearchMaxQueryBytes || !utf8.ValidString(s) || strings.ContainsAny(s, "\r\n\x00") {
			return ErrValidation("text and name_glob must each be a single line of at most 128 UTF-8 bytes without NUL")
		}
	}
	if _, err := path.Match(r.NameGlob, ""); err != nil || strings.Contains(r.NameGlob, "/") {
		return ErrValidation("name_glob must be a valid filename glob without a slash")
	}
	if r.Limit < 0 || r.Limit > SandboxFileSearchMaxResults {
		return ErrValidation("limit must be between 1 and 100 when set")
	}
	if r.MaxDepth < 0 || r.MaxDepth > SandboxFileSearchMaxDepth {
		return ErrValidation("max_depth must be between 1 and 16 when set")
	}
	return nil
}

// SandboxFileMatch names a file, or the first match on a line of text.
// Line is one-based. Offset is the zero-based byte offset in the file.
type SandboxFileMatch struct {
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Offset  *int64 `json:"offset,omitempty"`
	Preview string `json:"preview,omitempty"`
}

type SandboxFileSearchResult struct {
	Items          []SandboxFileMatch `json:"items"`
	EntriesScanned int                `json:"entries_scanned"`
	BytesScanned   int64              `json:"bytes_scanned"`
	SkippedBinary  int                `json:"skipped_binary,omitempty"`
	SkippedLarge   int                `json:"skipped_large,omitempty"`
	SkippedErrors  int                `json:"skipped_errors,omitempty"`
	Truncated      bool               `json:"truncated"`
	Reason         string             `json:"reason,omitempty"`
}

// SearchSandboxFiles searches the live workspace using a session token.
func (c *Client) SearchSandboxFiles(ctx context.Context, id, token string, req SandboxFileSearchRequest) (SandboxFileSearchResult, error) {
	var out SandboxFileSearchResult
	if prob := req.Validate(); prob != nil {
		return out, prob
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodPost, "/files:search", nil, req)
	if err != nil {
		return out, err
	}
	limit := req.Limit
	if limit == 0 {
		limit = SandboxFileSearchDefaultLimit
	}
	if len(raw) > SandboxFileSearchMaxResponseBytes || json.Unmarshal(raw, &out) != nil || out.Items == nil || len(out.Items) > limit {
		return SandboxFileSearchResult{}, errors.New("api: invalid sandbox file search result")
	}
	return out, nil
}
