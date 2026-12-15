package postgresrehearsal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal/lockrisk"
)

const (
	MaxStagedWriterConfigBytes = 16 << 10
	stagedWriterCaseTimeout    = 5 * time.Second
)

type StagedWriterCase struct {
	Name     string `json:"name"`
	WriteSQL string `json:"write_sql"`
	ReadSQL  string `json:"read_sql"`
	table    pgx.Identifier
}

type StagedWriterResult = api.PostgresMigrationWriterCaseResult

// ParseStagedWriterCases checks a candidate fixture for one staged migration.
func ParseStagedWriterCases(data []byte, target lockrisk.ColumnWidening) ([]StagedWriterCase, error) {
	var config struct {
		Cases []StagedWriterCase `json:"cases"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if len(data) > MaxStagedWriterConfigBytes || decoder.Decode(&config) != nil ||
		!errors.Is(decoder.Decode(new(any)), io.EOF) || len(config.Cases) == 0 || len(config.Cases) > api.MaxPostgresMigrationWriterCases {
		return nil, ErrPRSourceInvalid
	}
	seen := make(map[string]bool, len(config.Cases))
	for i := range config.Cases {
		item := &config.Cases[i]
		read := trafficStatement(item.ReadSQL).GetSelectStmt()
		write := trafficStatement(item.WriteSQL)
		relation := write.GetInsertStmt().GetRelation()
		if write.GetUpdateStmt() != nil {
			relation = write.GetUpdateStmt().GetRelation()
		}
		if !api.ValidPostgresMigrationWorkloadName(item.Name) || seen[item.Name] ||
			read == nil || read.GetIntoClause() != nil || read.GetWithClause() != nil || len(read.GetLockingClause()) != 0 ||
			relation == nil || relation.GetCatalogname() != "" || relation.GetRelname() != target.Table ||
			(relation.GetSchemaname() != "" && relation.GetSchemaname() != target.Schema) {
			return nil, ErrPRSourceInvalid
		}
		item.table = pgx.Identifier{relation.GetRelname()}
		if schema := relation.GetSchemaname(); schema != "" {
			item.table = pgx.Identifier{schema, relation.GetRelname()}
		}
		seen[item.Name] = true
	}
	return config.Cases, nil
}

// RunStagedWriterCase runs one synthetic writer and reads its results in an
// isolated transaction on the disposable runtime connection.
func RunStagedWriterCase(ctx context.Context, conn *pgx.Conn, plan StagedColumnChange, paritySQL string, item StagedWriterCase) (result StagedWriterResult) {
	result = StagedWriterResult{Name: item.Name, Status: "unavailable", Code: "writer_session_unavailable"}
	deadline, cancel := context.WithTimeout(ctx, stagedWriterCaseTimeout)
	defer cancel()
	tx, err := conn.BeginTx(deadline, pgx.TxOptions{})
	if err != nil {
		result.SQLState = SQLState(err)
		return result
	}
	result.Status = "failed"
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		if err := tx.Rollback(cleanup); err != nil && result.Status == "passed" {
			result.Status, result.Code, result.Check, result.SQLState = "unavailable", "writer_rollback_failed", "", SQLState(err)
		}
	}()
	fail := func(check, code string, err error) StagedWriterResult {
		result.Check, result.Code, result.SQLState = check, code, SQLState(err)
		if errors.Is(deadline.Err(), context.DeadlineExceeded) {
			result.Code = "writer_case_timed_out"
		}
		return result
	}
	var matches bool
	table := pgx.Identifier{plan.Schema, plan.Table}.Sanitize()
	const targetQuery = `SELECT EXISTS (
		SELECT FROM pg_catalog.pg_class
		WHERE oid = pg_catalog.to_regclass($1) AND oid = pg_catalog.to_regclass($2)
		  AND relkind = 'r' AND NOT relispartition AND NOT relrowsecurity
	)`
	if err := tx.QueryRow(deadline, targetQuery, table, item.table.Sanitize()).Scan(&matches); err != nil || !matches {
		return fail("write", "writer_target_unavailable", err)
	}
	tag, err := tx.Exec(deadline, item.WriteSQL, pgx.QueryExecModeExec)
	if err != nil {
		return fail("write", "writer_sql_failed", err)
	}
	result.RowsAffected = tag.RowsAffected()
	if result.RowsAffected == 0 {
		return fail("write", "writer_no_rows_affected", nil)
	}
	var parity bool
	if err := tx.QueryRow(deadline, paritySQL).Scan(&parity); err != nil {
		return fail("parity", "writer_parity_check_failed", err)
	}
	if !parity {
		return fail("parity", "writer_parity_mismatch", nil)
	}
	read := runSQLAssertion(deadline, tx, item.ReadSQL)
	if read.Status != "passed" {
		result.Check, result.Code, result.SQLState = "legacy_read", "writer_legacy_read_"+read.Code, read.SQLState
		if errors.Is(deadline.Err(), context.DeadlineExceeded) {
			result.Code = "writer_case_timed_out"
		}
		return result
	}
	result.Status, result.Code = "passed", "writer_case_passed"
	return result
}
