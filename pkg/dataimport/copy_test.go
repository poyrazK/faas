package dataimport_test

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/dataimport"
)

// copyDatabase connects to a throwaway database made for this test from
// DATA_IMPORT_TEST_DATABASE_URL; the test is skipped without it.
func copyDatabase(t *testing.T) *pgx.Conn {
	t.Helper()
	admin := os.Getenv("DATA_IMPORT_TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("DATA_IMPORT_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("dataimport_%d", time.Now().UnixNano())
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(admin)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = name
	db, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Close(ctx)
		_, _ = conn.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		_ = conn.Close(ctx)
	})
	if _, err := db.Exec(ctx, `CREATE SCHEMA api;
		CREATE TABLE api.authors (id int PRIMARY KEY);
		INSERT INTO api.authors VALUES (1), (2);
		CREATE TABLE api.notes (
			id int PRIMARY KEY, body text NOT NULL, rank int NOT NULL DEFAULT 0,
			author int REFERENCES api.authors(id), meta jsonb,
			created timestamptz NOT NULL DEFAULT now(),
			shout text GENERATED ALWAYS AS (upper(body)) STORED)`); err != nil {
		t.Fatal(err)
	}
	return db
}

func csvReader(t *testing.T, input string) dataimport.Reader {
	t.Helper()
	r, err := dataimport.NewReader(strings.NewReader(input), dataimport.CSV, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func notes(t *testing.T, db *pgx.Conn) []string {
	t.Helper()
	rows, err := db.Query(context.Background(), "SELECT id || ':' || body || ':' || rank || ':' || coalesce(meta::text, '-') FROM api.notes ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCopyLoadsCommitsPerBatchAndStopsAtTheFirstRefusal(t *testing.T) {
	db := copyDatabase(t)
	ctx := context.Background()
	columns, err := dataimport.TableColumns(ctx, db, "api", "notes")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(columns, []string{"id", "body", "rank", "author", "meta", "created"}) {
		t.Fatalf("columns = %v (generated columns are not writable)", columns)
	}
	if _, err := dataimport.TableColumns(ctx, db, "api", "missing"); err == nil {
		t.Fatal("a missing table was accepted")
	}
	target := dataimport.Target{Schema: "api", Table: "notes", Columns: []string{"id", "body", "rank", "meta"}}
	if err := dataimport.CheckTarget(dataimport.Target{Schema: "api", Table: "notes", Columns: []string{"id", "nope"}}, columns); err == nil || !strings.Contains(err.Error(), "no column nope") {
		t.Fatalf("unknown column: %v", err)
	}

	var committed []int
	input := "id,body,rank,meta\n1,one,1,\n2,two,2,\"{\"\"a\"\": 1}\"\n3,three,x,\n4,four,4,\n"
	result, err := dataimport.Copy(ctx, db, csvReader(t, input), target, dataimport.CopyOptions{BatchRows: 2, BatchBytes: 1 << 20, MaxFailures: 10, Committed: func(b dataimport.Batch) error {
		committed = append(committed, b.LastLine())
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Rows != 2 || result.LastLine != 3 || len(result.Failures) != 1 || result.Failures[0].Line != 4 || result.Failures[0].Code != "22P02" {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(committed, []int{3}) || !reflect.DeepEqual(notes(t, db), []string{"1:one:1:-", `2:two:2:{"a": 1}`}) {
		t.Fatalf("committed = %v rows = %v (the first batch stays, the failing one does not)", committed, notes(t, db))
	}

	// Resume after the committed line once the file is fixed.
	fixed := strings.Replace(input, "3,three,x,", "3,three,3,", 1)
	result, err = dataimport.Copy(ctx, db, csvReader(t, fixed), target, dataimport.CopyOptions{BatchRows: 2, BatchBytes: 1 << 20, MaxFailures: 10, SkipThrough: 3})
	if err != nil || result.Rows != 2 || len(result.Failures) != 0 {
		t.Fatalf("resume = %+v, %v", result, err)
	}
	if got := notes(t, db); len(got) != 4 {
		t.Fatalf("rows after resume = %v", got)
	}

	// A duplicate fails a plain import on its line.
	result, _ = dataimport.Copy(ctx, db, csvReader(t, "id,body\n9,nine\n1,again\n"), dataimport.Target{Schema: "api", Table: "notes", Columns: []string{"id", "body"}}, dataimport.CopyOptions{BatchRows: 10, BatchBytes: 1 << 20, MaxFailures: 10})
	if len(result.Failures) != 1 || result.Failures[0].Code != "23505" || result.Failures[0].Line != 3 || result.Rows != 0 {
		t.Fatalf("duplicate = %+v", result)
	}
}

func TestCopyDryRunReportsEveryFailingRowAndCommitsNothing(t *testing.T) {
	db := copyDatabase(t)
	ctx := context.Background()
	target := dataimport.Target{Schema: "api", Table: "notes", Columns: []string{"id", "body", "rank"}}
	input := "id,body,rank\n1,one,1\n2,,2\n3,three,x\n4,four,4\n5,five,5\n"
	result, err := dataimport.Copy(ctx, db, csvReader(t, input), target, dataimport.CopyOptions{DryRun: true, BatchRows: 3, BatchBytes: 1 << 20, MaxFailures: 10})
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, f := range result.Failures {
		lines = append(lines, f.Line)
	}
	if !reflect.DeepEqual(lines, []int{3, 4}) || result.Rows != 3 || result.Failures[0].Code != "23502" {
		t.Fatalf("dry run = %+v", result)
	}
	if got := notes(t, db); len(got) != 0 {
		t.Fatalf("a dry run committed %v", got)
	}
	result, _ = dataimport.Copy(ctx, db, csvReader(t, input), target, dataimport.CopyOptions{DryRun: true, BatchRows: 3, BatchBytes: 1 << 20, MaxFailures: 1})
	if len(result.Failures) != 1 || !result.Truncated {
		t.Fatalf("capped dry run = %+v", result)
	}
}

func TestCopyUpsertMergesOnTheKey(t *testing.T) {
	db := copyDatabase(t)
	ctx := context.Background()
	target := dataimport.Target{Schema: "api", Table: "notes", Columns: []string{"id", "body", "rank"}, UpsertOn: []string{"id"}}
	if _, err := dataimport.Copy(ctx, db, csvReader(t, "id,body,rank\n1,one,1\n2,two,2\n"), target, dataimport.CopyOptions{BatchRows: 10, BatchBytes: 1 << 20, MaxFailures: 10}); err != nil {
		t.Fatal(err)
	}
	result, err := dataimport.Copy(ctx, db, csvReader(t, "id,body,rank\n2,TWO,20\n3,three,3\n"), target, dataimport.CopyOptions{BatchRows: 10, BatchBytes: 1 << 20, MaxFailures: 10})
	if err != nil || result.Rows != 2 || len(result.Failures) != 0 {
		t.Fatalf("upsert = %+v, %v", result, err)
	}
	if got := notes(t, db); !reflect.DeepEqual(got, []string{"1:one:1:-", "2:TWO:20:-", "3:three:3:-"}) {
		t.Fatalf("rows = %v", got)
	}
	// A type error still names its line; a merge error names the batch.
	result, _ = dataimport.Copy(ctx, db, csvReader(t, "id,body,rank\n4,four,4\n5,five,y\n"), target, dataimport.CopyOptions{BatchRows: 10, BatchBytes: 1 << 20, MaxFailures: 10})
	if len(result.Failures) != 1 || result.Failures[0].Line != 3 || result.Failures[0].LastLine != 0 {
		t.Fatalf("upsert type error = %+v", result)
	}
	fk := dataimport.Target{Schema: "api", Table: "notes", Columns: []string{"id", "body", "author"}, UpsertOn: []string{"id"}}
	result, _ = dataimport.Copy(ctx, db, csvReader(t, "id,body,author\n6,six,1\n7,seven,99\n"), fk, dataimport.CopyOptions{DryRun: true, BatchRows: 10, BatchBytes: 1 << 20, MaxFailures: 10})
	if len(result.Failures) != 1 || result.Failures[0].Code != "23503" || result.Failures[0].Line != 2 || result.Failures[0].LastLine != 3 {
		t.Fatalf("upsert foreign key = %+v", result)
	}
	if err := dataimport.CheckTarget(dataimport.Target{Schema: "api", Table: "notes", Columns: []string{"id"}, UpsertOn: []string{"body"}}, []string{"id", "body"}); err == nil {
		t.Fatal("an upsert key outside the file was accepted")
	}
}
