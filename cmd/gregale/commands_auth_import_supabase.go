package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Importing Supabase Auth users (ADR-20261208120000 §3). The export is a JSON
// array or JSON Lines of auth.users rows with their identities, as
// `gregale data-api move supabase` writes it (or a SQL query does). Users
// keep their IDs: application rows that store auth.uid() still match after
// a move. Supabase's GoTrue stores bcrypt hashes, which the Auth app checks
// as they are.

type supabaseExportUser struct {
	ID                string          `json:"id"`
	Email             string          `json:"email"`
	EncryptedPassword string          `json:"encrypted_password"`
	EmailConfirmedAt  *string         `json:"email_confirmed_at"`
	Phone             string          `json:"phone"`
	PhoneConfirmedAt  *string         `json:"phone_confirmed_at"`
	UserMetadata      json.RawMessage `json:"raw_user_meta_data"`
	AppMetadata       json.RawMessage `json:"raw_app_meta_data"`
	IsAnonymous       bool            `json:"is_anonymous"`
	DeletedAt         *string         `json:"deleted_at"`
	BannedUntil       *string         `json:"banned_until"`
	Identities        []struct {
		Provider   string `json:"provider"`
		ProviderID string `json:"provider_id"`
		Email      string `json:"email"`
	} `json:"identities"`
}

// supabaseAppMetadataManaged are app_metadata keys GoTrue maintains itself.
var supabaseAppMetadataManaged = []string{"provider", "providers"}

func convertSupabaseImport(path string) ([]authImportConverted, error) {
	rows, err := readAuthImportFile(path)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("the file holds no users")
	}
	out := make([]authImportConverted, len(rows))
	for i, raw := range rows {
		var user supabaseExportUser
		if err := json.Unmarshal(raw, &user); err != nil {
			return nil, fmt.Errorf("record %d is not a Supabase user: %w", i+1, err)
		}
		out[i] = convertSupabaseUser(i+1, user)
	}
	return out, nil
}

func convertSupabaseUser(record int, user supabaseExportUser) authImportConverted {
	u := newAuthImportUser("supabase", record, user.ID)
	switch {
	case u.skip != "":
	case !authImportUUID.MatchString(user.ID):
		u.skip = "invalid_id"
	case user.DeletedAt != nil:
		u.skip = "deleted_user"
	case user.IsAnonymous:
		u.skip = "anonymous_user"
	case supabaseBanned(user.BannedUntil):
		// The Auth app has no ban to carry; importing would let them sign in.
		u.skip = "banned_user"
	}
	u.id = strings.ToLower(user.ID)
	u.email, u.emailOK = strings.TrimSpace(user.Email), user.EmailConfirmedAt != nil
	phone := strings.TrimSpace(user.Phone)
	if phone != "" && !strings.HasPrefix(phone, "+") {
		phone = "+" + phone // GoTrue stores E.164 numbers without the plus
	}
	u.setPhone(phone, user.PhoneConfirmedAt != nil)
	u.setHash(user.EncryptedPassword, "supabase")
	if len(user.UserMetadata) > 0 && json.Unmarshal(user.UserMetadata, &u.userMeta) != nil {
		u.drop("user_metadata", "invalid_metadata")
	}
	app := map[string]any{}
	if len(user.AppMetadata) > 0 && json.Unmarshal(user.AppMetadata, &app) != nil {
		u.drop("app_metadata", "invalid_metadata")
	}
	for key, value := range app {
		if !slices.Contains(supabaseAppMetadataManaged, key) {
			u.appMeta[key] = value
		}
	}
	for _, identity := range user.Identities {
		switch identity.Provider {
		case "email", "phone", "anonymous":
			// The address or number itself is the sign-in.
		default:
			u.addIdentity(identity.Provider, identity.ProviderID, identity.Email)
		}
	}
	return u.convert()
}

// supabaseBanned reports a ban still in force (or one it cannot read).
func supabaseBanned(until *string) bool {
	if until == nil {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, strings.Replace(*until, " ", "T", 1))
	return err != nil || at.After(time.Now())
}
