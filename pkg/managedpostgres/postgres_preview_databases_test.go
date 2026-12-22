// adr: 20261102123523 — the catalog records a database's previews setting and
// a preview environment's database by its owner, reserves one per owner
// outside the plan's database limit, and counts and lists them.
package managedpostgres

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPostgresStorePreviewDatabases(t *testing.T) {
	store, _, ctx, accountID := postgresStoreFixture(t)
	at := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	source := postgresReadyDatabase(t, store, accountID, "preview-source", at)
	environmentID := uuid.NewString()
	previewOf := func(prNumber int) Database {
		owner := PreviewOwner{SourceDatabaseID: source.ID, EnvironmentID: environmentID, PRNumber: prNumber}
		input := postgresTestDatabase(accountID, PreviewDatabaseName(source.Name, owner), at.Add(time.Minute))
		input.Spec.RestoreWindowSeconds = 0
		input.Preview = owner
		return input
	}

	if _, _, err := store.ReservePreview(ctx, previewOf(7), PreviewLimit{Kind: 10}); !errors.Is(err, ErrPreviewsOff) {
		t.Fatalf("ReservePreview with previews off = %v, want ErrPreviewsOff", err)
	}
	updated, err := store.SetPreviews(ctx, accountID, source.ID, PreviewsEmpty, at)
	if err != nil || updated.Previews != PreviewsEmpty {
		t.Fatalf("SetPreviews = %+v, %v", updated, err)
	}

	first, created, err := store.ReservePreview(ctx, previewOf(7), PreviewLimit{Kind: 2})
	if err != nil || !created || first.Preview != previewOf(7).Preview || first.Previews != "" || first.State != StateProvisioning {
		t.Fatalf("ReservePreview = %+v, created %v, %v", first, created, err)
	}
	again, created, err := store.ReservePreview(ctx, previewOf(7), PreviewLimit{Kind: 2})
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("second ReservePreview = %+v, created %v, %v; want the first", again, created, err)
	}
	if found, err := store.FindPreviewDatabase(ctx, first.Preview); err != nil || found.ID != first.ID {
		t.Fatalf("FindPreviewDatabase = %+v, %v", found, err)
	}
	if _, _, err := store.ReservePreview(ctx, previewOf(8), PreviewLimit{Kind: 2}); err != nil {
		t.Fatalf("second pull request = %v", err)
	}
	if _, _, err := store.ReservePreview(ctx, previewOf(9), PreviewLimit{Kind: 2}); !errors.Is(err, ErrPreviewDatabaseLimit) {
		t.Fatalf("past the preview limit = %v, want ErrPreviewDatabaseLimit", err)
	}

	// Two preview databases beside the source: the plan's limit counts the
	// source alone.
	if count, err := store.CountSubjectDatabases(ctx, accountID); err != nil || count != 1 {
		t.Fatalf("CountSubjectDatabases = %d, %v, want 1", count, err)
	}
	if _, created, err := store.Reserve(ctx, postgresTestDatabase(accountID, "preview-second", at), 2); err != nil || !created {
		t.Fatalf("Reserve inside the limit beside preview databases = %v", err)
	}
	if _, _, err := store.Reserve(ctx, postgresTestDatabase(accountID, first.Name, at), 10); !errors.Is(err, ErrConflict) {
		t.Fatalf("Reserve adopting a preview database's name = %v, want ErrConflict", err)
	}
	taken := previewOf(10)
	taken.Name = "preview-second"
	if _, _, err := store.ReservePreview(ctx, taken, PreviewLimit{Kind: 10}); !errors.Is(err, ErrConflict) {
		t.Fatalf("ReservePreview with a customer database's name = %v, want ErrConflict", err)
	}

	if _, err := store.SetPreviews(ctx, accountID, first.ID, PreviewsEmpty, at); !errors.Is(err, ErrConflict) {
		t.Fatalf("SetPreviews on a preview database = %v, want ErrConflict", err)
	}
	listed, err := store.ListPreviewDatabases(ctx, accountID, environmentID, 7)
	if err != nil || len(listed) != 1 || listed[0].ID != first.ID {
		t.Fatalf("ListPreviewDatabases = %+v, %v", listed, err)
	}
	var paged []Database
	for after := ""; ; {
		page, err := store.ListPreviewDatabasePage(ctx, after, 1)
		if err != nil {
			t.Fatalf("ListPreviewDatabasePage = %v", err)
		}
		if len(page) == 0 {
			break
		}
		if page[0].AccountID == accountID {
			paged = append(paged, page[0])
		}
		after = page[0].ID
	}
	if len(paged) != 2 || paged[0].ID >= paged[1].ID || paged[0].Preview.IsZero() || paged[1].Preview.IsZero() {
		t.Fatalf("ListPreviewDatabasePage = %+v, want the two preview databases in ID order", paged)
	}
	off, err := store.SetPreviews(ctx, accountID, source.ID, PreviewsOff, at)
	if err != nil || off.Previews != "" {
		t.Fatalf("SetPreviews(off) = %+v, %v", off, err)
	}
	if _, _, err := store.ReservePreview(ctx, previewOf(11), PreviewLimit{Kind: 10}); !errors.Is(err, ErrPreviewsOff) {
		t.Fatalf("ReservePreview after previews off = %v, want ErrPreviewsOff", err)
	}
	if again, created, err := store.ReservePreview(ctx, previewOf(7), PreviewLimit{Kind: 10}); err != nil || created || again.ID != first.ID {
		t.Fatalf("an existing preview database outlives previews off: %+v, created %v, %v", again, created, err)
	}

	// A copy restores its own source, and only while its previews are copy.
	copyOf := previewOf(12)
	copyOf.RestoreSourceDatabaseID, copyOf.RestoreSourceResourceID, copyOf.RestorePointInTime = source.ID, "source-resource", at
	if _, _, err := store.ReservePreview(ctx, copyOf, PreviewLimit{Kind: 10}); !errors.Is(err, ErrPreviewsOff) {
		t.Fatalf("copy with previews off = %v, want ErrPreviewsOff", err)
	}
	if _, err := store.SetPreviews(ctx, accountID, source.ID, PreviewsEmpty, at); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ReservePreview(ctx, copyOf, PreviewLimit{Kind: 10}); !errors.Is(err, ErrConflict) || errors.Is(err, ErrPreviewsOff) {
		t.Fatalf("copy with empty previews = %v, want ErrConflict", err)
	}
	if _, err := store.SetPreviews(ctx, accountID, source.ID, PreviewsCopy, at); err != nil {
		t.Fatal(err)
	}
	copied, created, err := store.ReservePreview(ctx, copyOf, PreviewLimit{Kind: 10})
	if err != nil || !created || copied.RestoreSourceDatabaseID != source.ID || !copied.RestorePointInTime.Equal(at) || copied.Preview != copyOf.Preview {
		t.Fatalf("copy reservation = %+v, created %v, %v", copied, created, err)
	}
	stranger := previewOf(13)
	stranger.RestoreSourceDatabaseID, stranger.RestoreSourceResourceID, stranger.RestorePointInTime = first.ID, "other-resource", at
	if _, _, err := store.ReservePreview(ctx, stranger, PreviewLimit{Kind: 10}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a copy of another database = %v, want ErrInvalid", err)
	}
}

// adr: 20261222125255 — a developer session's copy is its own preview
// environment (PR number 0): it needs a source that allows copies, counts
// apart from PR previews, and shares only the fleet share with them.
func TestPostgresStoreDeveloperCopies(t *testing.T) {
	store, _, ctx, accountID := postgresStoreFixture(t)
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	source := postgresReadyDatabase(t, store, accountID, "copy-source", at)
	reserve := func(name string, owner PreviewOwner) Database {
		input := postgresTestDatabase(accountID, name, at.Add(time.Minute))
		input.Preview = owner
		input.RestoreSourceDatabaseID, input.RestoreSourceResourceID, input.RestorePointInTime = source.ID, "source-resource", at
		return input
	}
	developer := func(name string) Database {
		return reserve(name, PreviewOwner{SourceDatabaseID: source.ID, EnvironmentID: uuid.NewString()})
	}
	if _, err := store.SetPreviews(ctx, accountID, source.ID, PreviewsEmpty, at); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ReservePreview(ctx, developer("dev-a"), PreviewLimit{Kind: 1}); !errors.Is(err, ErrDeveloperCopyNotAllowed) {
		t.Fatalf("copy of a source with empty previews = %v, want ErrDeveloperCopyNotAllowed", err)
	}
	if _, err := store.SetPreviews(ctx, accountID, source.ID, PreviewsCopy, at); err != nil {
		t.Fatal(err)
	}
	first := developer("dev-a")
	got, created, err := store.ReservePreview(ctx, first, PreviewLimit{Kind: 1})
	if err != nil || !created || got.Preview != first.Preview || !got.Preview.Developer() || got.Name != "dev-a" {
		t.Fatalf("ReservePreview = %+v, created %v, %v", got, created, err)
	}
	pull := reserve("pr-7-copy-source", PreviewOwner{SourceDatabaseID: source.ID, EnvironmentID: uuid.NewString(), PRNumber: 7})
	if _, _, err := store.ReservePreview(ctx, pull, PreviewLimit{Kind: 1}); err != nil {
		t.Fatalf("a PR preview beside a developer copy = %v, want them counted apart", err)
	}
	if _, _, err := store.ReservePreview(ctx, developer("dev-b"), PreviewLimit{Kind: 1}); !errors.Is(err, ErrPreviewDatabaseLimit) {
		t.Fatalf("past the developer allowance = %v, want ErrPreviewDatabaseLimit", err)
	}
	if _, _, err := store.ReservePreview(ctx, developer("dev-b"), PreviewLimit{Kind: 5, FleetShare: 2}); !errors.Is(err, ErrPreviewDatabaseLimit) {
		t.Fatalf("past the fleet share across both kinds = %v, want ErrPreviewDatabaseLimit", err)
	}
	if count, err := store.CountSubjectDatabases(ctx, accountID); err != nil || count != 1 {
		t.Fatalf("CountSubjectDatabases = %d, %v, want the source alone", count, err)
	}
	listed, err := store.ListPreviewDatabases(ctx, accountID, first.Preview.EnvironmentID, 0)
	if err != nil || len(listed) != 1 || listed[0].ID != got.ID {
		t.Fatalf("ListPreviewDatabases = %+v, %v", listed, err)
	}
}
