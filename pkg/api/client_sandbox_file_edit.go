package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"
)

// SandboxFileEditRequest replaces exact text in one existing workspace file.
// NewText is required. A pointer to an empty string deletes the match.
type SandboxFileEditRequest struct {
	Path            string  `json:"path" jsonschema:"Existing UTF-8 file under /workspace."`
	OldText         string  `json:"old_text" jsonschema:"Exact nonempty text to replace, including whitespace."`
	NewText         *string `json:"new_text" jsonschema:"Literal replacement. Use an empty string to delete the match."`
	ExpectedMatches int     `json:"expected_matches,omitempty" jsonschema:"Required number of occurrences, from 1 to 1000. Defaults to one."`
	ExpectedSHA256  string  `json:"expected_sha256,omitempty" jsonschema:"Only edit if the current SHA-256 matches this 64-digit hex digest."`
	DryRun          bool    `json:"dry_run,omitempty" jsonschema:"Preview hashes, sizes and match count without writing."`
}

func validFileEditHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (r SandboxFileEditRequest) Validate() *Problem {
	if r.Path == "" || len(r.Path) > SandboxFilePathMaxBytes || !utf8.ValidString(r.Path) || strings.ContainsRune(r.Path, 0) {
		return ErrValidation("path must be 1 to 4096 bytes of UTF-8 without NUL")
	}
	if r.OldText == "" || r.NewText == nil {
		return ErrValidation("provide nonempty old_text and explicit new_text")
	}
	for _, value := range []string{r.OldText, *r.NewText} {
		if len(value) > SandboxFileEditMaxTextBytes || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return ErrValidation("old_text and new_text must each be at most 65536 bytes of UTF-8 without NUL")
		}
	}
	if r.OldText == *r.NewText {
		return ErrValidation("new_text must differ from old_text")
	}
	if r.ExpectedMatches < 0 || r.ExpectedMatches > SandboxFileEditMaxMatches {
		return ErrValidation("expected_matches must be between 1 and 1000 when set")
	}
	if r.ExpectedSHA256 != "" && !validFileEditHash(r.ExpectedSHA256) {
		return ErrValidation("expected_sha256 must be 64 hexadecimal digits")
	}
	return nil
}

// SandboxFileEditResult contains no file content. For a dry run AfterSHA256
// and AfterBytes describe the proposed file and Applied is false.
type SandboxFileEditResult struct {
	Path         string `json:"path"`
	Applied      bool   `json:"applied"`
	Matches      int    `json:"matches"`
	BeforeBytes  int    `json:"before_bytes"`
	AfterBytes   int    `json:"after_bytes"`
	BeforeSHA256 string `json:"before_sha256"`
	AfterSHA256  string `json:"after_sha256"`
}

// EditSandboxFile sends the replacement to the guest once. After an
// interrupted call, check the file before deciding whether to retry.
func (c *Client) EditSandboxFile(ctx context.Context, id, token string, req SandboxFileEditRequest) (SandboxFileEditResult, error) {
	var out SandboxFileEditResult
	if prob := req.Validate(); prob != nil {
		return out, prob
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodPost, "/files:edit", nil, req)
	if err != nil {
		return out, err
	}
	if json.Unmarshal(raw, &out) != nil || out.Applied == req.DryRun || !out.matchesEdit(req) {
		return SandboxFileEditResult{}, errors.New("api: inconsistent sandbox edit result. Check the file before retrying")
	}
	return out, nil
}

func (out SandboxFileEditResult) matchesEdit(req SandboxFileEditRequest) bool {
	return req.NewText != nil && out.Path == req.Path && out.Matches == max(1, req.ExpectedMatches) &&
		validFileEditHash(out.BeforeSHA256) && validFileEditHash(out.AfterSHA256) &&
		(req.ExpectedSHA256 == "" || strings.EqualFold(out.BeforeSHA256, req.ExpectedSHA256)) &&
		out.BeforeBytes >= out.Matches*len(req.OldText) && out.BeforeBytes <= SandboxFileEditMaxBytes &&
		out.AfterBytes == out.BeforeBytes+out.Matches*(len(*req.NewText)-len(req.OldText)) && out.AfterBytes <= SandboxFileEditMaxBytes
}
