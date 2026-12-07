package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale auth import-orgs` (ADR-20261130090000 slice 4) imports Auth0 or
// Clerk organizations with their members and roles. Organizations get the
// same kind of stable id as users (UUIDv5 of "<provider>:org:<old id>"), and
// members are named by the ids their users were imported with, so users are
// imported first.

const authImportOrgsUsage = "usage: gregale auth import-orgs NAME --from auth0|clerk --file ORGS.json [--owner-role ROLE|none] [--map-out FILE] [--dry-run] [--admin-key-stdin]"

type authImportOrg struct {
	ID      string                `json:"id"`
	Slug    string                `json:"slug"`
	Name    string                `json:"name"`
	Members []authImportOrgMember `json:"members"`
	legacy  string
	record  int
}

type authImportOrgMember struct {
	UserID string `json:"user_id"`
	Role   string `json:"role"`
}

type authImportOrgsResult struct {
	Records       int                  `json:"records"`
	DryRun        bool                 `json:"dry_run,omitempty"`
	Created       int                  `json:"created"`
	Existing      int                  `json:"existing"`
	Skipped       []authImportSkipped  `json:"skipped"`
	MembersGiven  int                  `json:"members_given"`
	MembersAdded  int                  `json:"members_added"`
	MembersAbsent int                  `json:"members_missing"`
	RoleDefaulted int                  `json:"members_role_defaulted"`
	WithoutOwner  []int                `json:"without_owner"`
	Roles         []string             `json:"roles"`
	MapFile       string               `json:"map_file,omitempty"`
	Failed        *authImportBatchFail `json:"failed,omitempty"`
}

func cmdAuthImportOrgs(args []string) int {
	fs := newFlagSet("auth import-orgs", flag.ContinueOnError)
	from := fs.String("from", "", "the export's provider: auth0 or clerk")
	file := fs.String("file", "", "organizations with their members (JSON array or JSON Lines)")
	mapOut := fs.String("map-out", "", "write the old ID to new ID mapping CSV here (default FILE.gregale-ids.csv)")
	dryRun := fs.Bool("dry-run", false, "convert and check the file without importing")
	keyStdin := fs.Bool("admin-key-stdin", false, "read the admin key from stdin (prompted on a terminal)")
	ownerRole := fs.String("owner-role", "", "the provider role whose members become owners (default admin for clerk; none to make no owners)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || *file == "" || (*from != "auth0" && *from != "clerk") {
		PrintUsage(os.Stderr, authImportOrgsUsage, "auth")
		return 1
	}
	// Every organization needs an owner for owner-only actions. Clerk's
	// org:admin has full control of an organization, so it becomes owner;
	// Auth0 has no built-in role, so the owner role is named with the flag.
	owner := authImportRole(*ownerRole)
	// A role that does not read as one would fall back to member and make
	// every plain member an owner.
	if *ownerRole != "" && *ownerRole != "none" && (owner == "member" || !authImportOwnerRole.MatchString(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(*ownerRole)), "org:"))) {
		return printErr("Invalid --owner-role", fmt.Errorf("%q is not a role name; give the provider's admin role (for example admin), or none", *ownerRole))
	}
	switch {
	case *ownerRole == "none":
		owner = ""
	case *ownerRole == "" && *from == "clerk":
		owner = "admin"
	case *ownerRole == "":
		owner = ""
	}
	orgs, result, err := convertAuthImportOrgs(*from, *file, owner)
	if err != nil {
		return printErr("Invalid organizations file", err)
	}
	result.DryRun = *dryRun
	if !*dryRun && len(orgs) > 0 {
		origin, key, code := authAdminTarget(fs.Arg(0), *keyStdin)
		if code != 0 {
			return code
		}
		importAuthOrgBatches(origin, key, orgs, &result)
	}
	// The mapping lists the organizations Gregale holds after the import
	// (or, in a dry run, would).
	if *mapOut != "" || !*dryRun {
		if *mapOut == "" {
			*mapOut = *file + ".gregale-ids.csv"
		}
		if err := writeAuthImportOrgsMap(*mapOut, *from, authImportOrgsMapped(orgs, result)); err != nil {
			return printErr("Could not write the ID mapping", err)
		}
		result.MapFile = *mapOut
	}
	return renderAuthImportOrgs(result)
}

// authImportOrgsMapped leaves out the organizations the Auth app skipped
// and those from a batch that stopped the import onward.
func authImportOrgsMapped(orgs []authImportOrg, result authImportOrgsResult) []authImportOrg {
	skipped := map[int]bool{}
	for _, s := range result.Skipped {
		skipped[s.Record] = true
	}
	var mapped []authImportOrg
	for _, org := range orgs {
		if skipped[org.record] || (result.Failed != nil && org.record >= result.Failed.FirstRecord) {
			continue
		}
		mapped = append(mapped, org)
	}
	return mapped
}

// convertAuthImportOrgs reads the export; records it cannot use are
// reported as skipped by their place in the file.
func convertAuthImportOrgs(provider, path, owner string) ([]authImportOrg, authImportOrgsResult, error) {
	result := authImportOrgsResult{Skipped: []authImportSkipped{}, Roles: []string{}, WithoutOwner: []int{}}
	// A Clerk API page ({"data": [...]}), as printed, is read whole.
	body, err := readAuthImportBytes(path)
	if err != nil {
		return nil, result, err
	}
	var page struct {
		Data []json.RawMessage `json:"data"`
	}
	var rows []json.RawMessage
	if provider == "clerk" && json.Unmarshal(body, &page) == nil && page.Data != nil {
		rows = page.Data
	} else if rows, err = readAuthImportFile(path); err != nil {
		return nil, result, err
	}
	result.Records = len(rows)
	roles := map[string]bool{}
	var orgs []authImportOrg
	for i, raw := range rows {
		org, code := convertAuthImportOrg(provider, raw, owner)
		if code == "" && len(org.Members) > api.AuthOrgImportMembersMax {
			code = "too_many_members"
		}
		if code != "" {
			result.Skipped = append(result.Skipped, authImportSkipped{Record: i + 1, Code: code})
			continue
		}
		org.record = i + 1
		result.MembersGiven += len(org.Members)
		if !slices.ContainsFunc(org.Members, func(m authImportOrgMember) bool { return m.Role == "owner" }) {
			result.WithoutOwner = append(result.WithoutOwner, org.record)
		}
		for _, member := range org.Members {
			if !roles[member.Role] {
				roles[member.Role] = true
				result.Roles = append(result.Roles, member.Role)
			}
		}
		orgs = append(orgs, org)
	}
	return orgs, result, nil
}

// auth0ExportOrg is an Auth0 Management API organization with its members
// (GET /organizations, then /organizations/{id}/members with their roles).
type auth0ExportOrg struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Members     []struct {
		UserID string            `json:"user_id"`
		Roles  []json.RawMessage `json:"roles"`
	} `json:"members"`
}

// clerkExportOrg is a Clerk Backend API organization with its memberships
// (GET /organizations, then /organizations/{id}/memberships).
type clerkExportOrg struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Memberships []struct {
		Role           string `json:"role"`
		UserID         string `json:"user_id"`
		PublicUserData struct {
			UserID string `json:"user_id"`
		} `json:"public_user_data"`
	} `json:"memberships"`
}

func convertAuthImportOrg(provider string, raw json.RawMessage, owner string) (authImportOrg, string) {
	// A member with the owner role (or, at Auth0, any of their roles being
	// it) becomes owner.
	asOwner := func(role string) string {
		if owner != "" && role == owner {
			return "owner"
		}
		return role
	}
	var org authImportOrg
	if provider == "auth0" {
		var row auth0ExportOrg
		if json.Unmarshal(raw, &row) != nil || row.ID == "" {
			return org, "invalid_record"
		}
		org = authImportOrg{legacy: row.ID, Name: firstNonEmpty(row.DisplayName, row.Name), Slug: authImportOrgSlug(row.Name, row.DisplayName)}
		for _, member := range row.Members {
			role := "member"
			if len(member.Roles) > 0 {
				role = authImportRole(auth0RoleName(member.Roles[0]))
			}
			for _, raw := range member.Roles {
				if asOwner(authImportRole(auth0RoleName(raw))) == "owner" {
					role = "owner"
				}
			}
			org.Members = append(org.Members, authImportOrgMember{UserID: authImportUserID("auth0", member.UserID), Role: asOwner(role)})
		}
	} else {
		var row clerkExportOrg
		if json.Unmarshal(raw, &row) != nil || row.ID == "" {
			return org, "invalid_record"
		}
		org = authImportOrg{legacy: row.ID, Name: firstNonEmpty(row.Name, row.Slug), Slug: authImportOrgSlug(row.Slug, row.Name)}
		for _, member := range row.Memberships {
			org.Members = append(org.Members, authImportOrgMember{UserID: authImportUserID("clerk", firstNonEmpty(member.PublicUserData.UserID, member.UserID)), Role: asOwner(authImportRole(member.Role))})
		}
	}
	if org.Name == "" || len([]rune(org.Name)) > api.AuthOrgNameMaxChars {
		return org, "invalid_name"
	}
	if org.Slug == "" {
		return org, "invalid_slug"
	}
	org.ID = uuid.NewSHA1(authImportNamespace, []byte(provider+":org:"+org.legacy)).String()
	members := org.Members[:0]
	for _, member := range org.Members {
		if member.UserID != "" {
			members = append(members, member)
		}
	}
	org.Members = members
	return org, ""
}

// auth0RoleName reads a role given as {"name": ...} or as a string.
func auth0RoleName(raw json.RawMessage) string {
	var named struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &named) == nil && named.Name != "" {
		return named.Name
	}
	var name string
	_ = json.Unmarshal(raw, &name)
	return name
}

// authImportUserID is the id a user of the provider was imported with, or
// "" for an empty old id.
func authImportUserID(provider, legacyID string) string {
	if legacyID == "" {
		return ""
	}
	return uuid.NewSHA1(authImportNamespace, []byte(provider+":"+legacyID)).String()
}

var (
	authImportRoleUnsafe = regexp.MustCompile(`[^a-z0-9_-]+`)
	// authImportOwnerRole: a --owner-role value starts with a letter.
	authImportOwnerRole  = regexp.MustCompile(`^[a-z]`)
	authImportSlugUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)
)

// authImportRole turns a provider's role ("org:admin", "Billing Admin")
// into the Auth app's role name form; "" becomes member.
func authImportRole(role string) string {
	role = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(role)), "org:")
	role = strings.Trim(authImportRoleUnsafe.ReplaceAllString(role, "_"), "_-")
	if len(role) > api.AuthRoleNameMaxChars {
		role = role[:api.AuthRoleNameMaxChars]
	}
	if role == "" || role[0] < 'a' || role[0] > 'z' {
		return "member"
	}
	return role
}

// authImportOrgSlug makes a slug from the first candidate that has one.
func authImportOrgSlug(candidates ...string) string {
	for _, candidate := range candidates {
		slug := strings.Trim(authImportSlugUnsafe.ReplaceAllString(strings.ToLower(candidate), "-"), "-")
		if len(slug) > 63 {
			slug = strings.TrimRight(slug[:63], "-")
		}
		if len(slug) >= 2 {
			return slug
		}
	}
	return ""
}

// importAuthOrgBatches stops at the first failed request; re-running the
// same file is safe.
func importAuthOrgBatches(origin, key string, orgs []authImportOrg, result *authImportOrgsResult) {
	// The Auth app reports the organizations left without an owner after
	// the import, which replaces the file's own count.
	result.WithoutOwner = []int{}
	for _, batch := range authImportOrgBatches(orgs) {
		var response struct {
			Created  int `json:"created"`
			Existing int `json:"existing"`
			Skipped  []struct {
				Index int    `json:"index"`
				Code  string `json:"code"`
			} `json:"skipped"`
			Members struct {
				Added         int `json:"added"`
				Missing       int `json:"missing"`
				DefaultedRole int `json:"defaulted_role"`
			} `json:"members"`
			WithoutOwner []int `json:"without_owner"`
		}
		if err := authAdminRequest(origin, key, "/admin/v1/orgs/import", map[string]any{"organizations": batch}, &response); err != nil {
			result.Failed = &authImportBatchFail{FirstRecord: batch[0].record, Error: err.Error()}
			return
		}
		result.Created += response.Created
		result.Existing += response.Existing
		result.MembersAdded += response.Members.Added
		result.MembersAbsent += response.Members.Missing
		result.RoleDefaulted += response.Members.DefaultedRole
		for _, index := range response.WithoutOwner {
			if index >= 0 && index < len(batch) {
				result.WithoutOwner = append(result.WithoutOwner, batch[index].record)
			}
		}
		for _, skipped := range response.Skipped {
			if skipped.Index >= 0 && skipped.Index < len(batch) {
				result.Skipped = append(result.Skipped, authImportSkipped{Record: batch[skipped.Index].record, Code: skipped.Code})
			}
		}
	}
}

// authImportRecordList lists record numbers, the first ten of many.
func authImportRecordList(records []int) string {
	parts := make([]string, 0, min(len(records), 10))
	for _, record := range records[:min(len(records), 10)] {
		parts = append(parts, strconv.Itoa(record))
	}
	if len(records) > 10 {
		parts = append(parts, "…")
	}
	return strings.Join(parts, ", ")
}

// authImportOrgBatches splits organizations into requests of at most
// AuthImportBatch organizations that fit the Auth app's admin body limit.
func authImportOrgBatches(orgs []authImportOrg) [][]authImportOrg {
	const envelope = 4096
	var batches [][]authImportOrg
	var batch []authImportOrg
	size := 0
	for _, org := range orgs {
		raw, _ := json.Marshal(org)
		if len(batch) > 0 && (len(batch) == api.AuthImportBatch || size+len(raw) > api.AuthAdminBodyBytes-envelope) {
			batches = append(batches, batch)
			batch, size = nil, 0
		}
		batch = append(batch, org)
		size += len(raw) + 1
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}
	return batches
}

func writeAuthImportOrgsMap(path, provider string, orgs []authImportOrg) error {
	var b strings.Builder
	b.WriteString("provider,legacy_id,id,slug\n")
	for _, org := range orgs {
		fmt.Fprintf(&b, "%s,%s,%s,%s\n", provider, csvField(org.legacy), org.ID, org.Slug)
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

// csvField quotes a value that holds a comma, quote or line break.
func csvField(value string) string {
	if !strings.ContainsAny(value, ",\"\r\n") {
		return value
	}
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func renderAuthImportOrgs(result authImportOrgsResult) int {
	failed := result.Failed != nil || len(result.Skipped) > 0
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		if result.DryRun {
			PrintOK(osStdout, "Checked %d organizations: %d would be imported with %d members", result.Records, result.Records-len(result.Skipped), result.MembersGiven)
			_, _ = fmt.Fprintf(osStdout, "  roles used: %s (define any your app lacks first; they become member)\n", strings.Join(result.Roles, ", "))
		} else {
			PrintOK(osStdout, "Imported %d organizations (%d already here) with %d members", result.Created, result.Existing, result.MembersAdded)
			if result.MembersAbsent > 0 {
				_, _ = fmt.Fprintf(osStdout, "  %d members were not found: import their users first, then run this again\n", result.MembersAbsent)
			}
			if result.RoleDefaulted > 0 {
				_, _ = fmt.Fprintf(osStdout, "  %d members got the member role: their role is not defined in this app\n", result.RoleDefaulted)
			}
		}
		for _, skipped := range result.Skipped {
			_, _ = fmt.Fprintf(osStdout, "  record %d: %s\n", skipped.Record, skipped.Code)
		}
		if result.MapFile != "" {
			_, _ = fmt.Fprintf(osStdout, "  ID mapping: %s\n", result.MapFile)
		}
		if len(result.WithoutOwner) > 0 {
			_, _ = fmt.Fprintf(osStdout, "  %d organizations have no owner (records %s): give a member the owner role, or pass --owner-role ROLE\n", len(result.WithoutOwner), authImportRecordList(result.WithoutOwner))
		}
		if result.Failed != nil {
			PrintWarn(osStderr, "stopped at record %d: %s; re-run the same file to continue", result.Failed.FirstRecord, result.Failed.Error)
		}
	}
	if failed {
		return 1
	}
	return 0
}
