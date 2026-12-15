package promotion

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPromotionWriterTokenBindsSelectionAndRun(t *testing.T) {
	base := TokenWire{
		Version: 1, AccountID: "owner", ProjectID: "project", ProjectSlug: "shop",
		FromEnvironment: "staging", ToEnvironment: "production", PromotionHash: "original",
	}
	raw, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	original := base64.RawURLEncoding.EncodeToString(raw)
	binding := WriterBinding{RunID: uuid.NewString(), Evidence: api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: "orders", PR: 42, Migration: "migrations/002.sql",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
	}}
	written, err := TokenWithPostgresWriter(original, binding)
	if err != nil {
		t.Fatal(err)
	}
	token, err := DecodeToken(written)
	if err != nil || token.PostgresWriter == nil || *token.PostgresWriter != binding ||
		token.PromotionHash != WriterHash(base.PromotionHash, &binding) || token.PromotionHash == base.PromotionHash {
		t.Fatalf("writer binding did not round trip: %+v, %v", token, err)
	}
	changed := binding
	changed.RunID = uuid.NewString()
	if WriterHash(base.PromotionHash, &changed) == token.PromotionHash {
		t.Fatal("writer run changed without changing the approval identity")
	}
	changed = binding
	changed.Evidence.Migration = "migrations/003.sql"
	if WriterHash(base.PromotionHash, &changed) == token.PromotionHash {
		t.Fatal("migration changed without changing the approval identity")
	}
}
