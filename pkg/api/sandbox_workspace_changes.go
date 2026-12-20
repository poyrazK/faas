package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// SandboxWorkspaceFileChange selects one operation. Create and rename
// destinations always require absence, even for a planned write.
type SandboxWorkspaceFileChange struct {
	Operation       string  `json:"operation" jsonschema:"One of create, edit, rename, delete."`
	Path            string  `json:"path" jsonschema:"Workspace-relative file path. For rename this is the source."`
	To              string  `json:"to,omitempty" jsonschema:"Rename only. New workspace-relative path that must be absent."`
	Content         *string `json:"content,omitempty" jsonschema:"Create only. Required UTF-8 contents, including an explicit empty string for an empty file."`
	OldText         string  `json:"old_text,omitempty" jsonschema:"Edit only. Nonempty literal text."`
	NewText         *string `json:"new_text,omitempty" jsonschema:"Edit only. Literal replacement, including an explicit empty string to remove a match."`
	ExpectedMatches int     `json:"expected_matches,omitempty" jsonschema:"Edit only. Expected match count, default one."`
	ExpectedSHA256  string  `json:"expected_sha256,omitempty" jsonschema:"Existing source hash for unplanned writes. Omit for create."`
}

func (c SandboxWorkspaceFileChange) EditRequest() SandboxFileEditRequest {
	return SandboxFileEditRequest{Path: c.Path, OldText: c.OldText, NewText: c.NewText, ExpectedMatches: c.ExpectedMatches, ExpectedSHA256: c.ExpectedSHA256}
}

// Operations keeps the original edits wire format and receipt digest intact.
// The empty operation name represents a legacy literal edit.
func (r SandboxWorkspaceApplyRequest) Operations() []SandboxWorkspaceFileChange {
	if r.Changes != nil {
		return r.Changes
	}
	ops := make([]SandboxWorkspaceFileChange, len(r.Edits))
	for i, e := range r.Edits {
		ops[i] = SandboxWorkspaceFileChange{Path: e.Path, OldText: e.OldText, NewText: e.NewText, ExpectedMatches: e.ExpectedMatches, ExpectedSHA256: e.ExpectedSHA256}
	}
	return ops
}

func (c SandboxWorkspaceFileChange) validate() *Problem {
	if c.Operation != "edit" && (c.OldText != "" || c.NewText != nil || c.ExpectedMatches != 0) {
		return ErrValidation("old_text, new_text and expected_matches are for edit only")
	}
	if c.Operation != "rename" && c.To != "" {
		return ErrValidation("to is for rename only")
	}
	if c.Operation != "create" && c.Content != nil {
		return ErrValidation("content is for create only")
	}
	if c.ExpectedSHA256 != "" && !validFileEditHash(c.ExpectedSHA256) {
		return ErrValidation("expected_sha256 must be 64 hexadecimal digits")
	}
	switch c.Operation {
	case "create":
		if c.ExpectedSHA256 != "" || c.Content == nil || len(*c.Content) > SandboxFileEditMaxBytes || !utf8.ValidString(*c.Content) || strings.ContainsRune(*c.Content, 0) {
			return ErrValidation("create requires explicit UTF-8 content without NUL and no expected_sha256")
		}
	case "edit":
		return c.EditRequest().Validate()
	case "rename":
		if c.To == "" {
			return ErrValidation("rename requires to")
		}
	case "delete":
	default:
		return ErrValidation("operation must be create, edit, rename or delete")
	}
	return nil
}

// ChangesSHA256 binds operation types, destinations, content and ordering.
// Existing edit-only plans keep their original digest.
func (r SandboxWorkspaceApplyRequest) ChangesSHA256() string {
	if r.Changes == nil {
		return SandboxWorkspaceEditsSHA256(r.Edits)
	}
	raw, _ := json.Marshal(r.Changes)
	return workspaceSHA256(raw)
}

func workspaceSHA256(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

type workspaceBatchPaths struct {
	seen  map[string]bool
	bytes int
}

func (p *workspaceBatchPaths) add(name string) bool {
	if p.seen == nil {
		p.seen = make(map[string]bool)
	}
	if !validWorkspaceChangePath(name) || p.seen[name] || len(p.seen) >= SandboxWorkspaceApplyMaxFiles {
		return false
	}
	p.seen[name] = true
	raw, _ := json.Marshal(name)
	p.bytes += len(raw)
	return p.bytes <= 32<<10
}

func validWorkspaceHashes(op, before, after string) bool {
	switch op {
	case "create":
		return before == "" && validFileEditHash(after)
	case "delete":
		return validFileEditHash(before) && after == ""
	case "rename":
		return validFileEditHash(before) && before == after
	case "", "edit":
		return validFileEditHash(before) && validFileEditHash(after) && !strings.EqualFold(before, after)
	}
	return false
}

func (item SandboxWorkspaceApplyItem) validChange() bool {
	if !validWorkspaceHashes(item.Operation, item.BeforeSHA256, item.AfterSHA256) ||
		(item.To != "") != (item.Operation == "rename") || item.BeforeBytes < 0 || item.BeforeBytes > SandboxFileEditMaxBytes ||
		item.AfterBytes < 0 || item.AfterBytes > SandboxFileEditMaxBytes {
		return false
	}
	switch item.Operation {
	case "create":
		return item.Matches == 0 && item.BeforeBytes == 0
	case "delete":
		return item.Matches == 0 && item.AfterBytes == 0
	case "rename":
		return item.Matches == 0 && item.BeforeBytes == item.AfterBytes
	}
	return item.Matches > 0 && item.Matches <= SandboxFileEditMaxMatches && item.BeforeBytes >= item.Matches
}

func (item SandboxWorkspaceApplyItem) matchesChange(c SandboxWorkspaceFileChange) bool {
	if !item.validChange() || (c.ExpectedSHA256 != "" && !strings.EqualFold(c.ExpectedSHA256, item.BeforeSHA256)) {
		return false
	}
	switch c.Operation {
	case "create":
		return c.Content != nil && item.AfterBytes == len(*c.Content) && item.AfterSHA256 == workspaceSHA256([]byte(*c.Content))
	case "rename", "delete":
		return true
	}
	return item.matchesEdit(c.EditRequest())
}
