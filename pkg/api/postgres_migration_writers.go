package api

const MaxPostgresMigrationWriterCases = 8

// PostgresMigrationWriterCompatibility is advisory evidence for one staged
// migration in the current pull request. The run has its own disposable database.
type PostgresMigrationWriterCompatibility struct {
	Status        string                        `json:"status"`
	Code          string                        `json:"code"`
	Path          string                        `json:"path"`
	FixturePath   string                        `json:"fixture_path"`
	RunID         string                        `json:"run_id,omitempty"`
	PostgresMajor int16                         `json:"postgres_major,omitempty"`
	Cases         []PostgresMigrationWriterCase `json:"cases,omitempty"`
}

type PostgresMigrationWriterCaseResult struct {
	Name         string `json:"name"`
	Status       string `json:"status"`
	Code         string `json:"code"`
	Check        string `json:"check,omitempty"`
	SQLState     string `json:"sqlstate,omitempty"`
	RowsAffected int64  `json:"rows_affected,omitempty"`
}

type PostgresMigrationWriterCase struct {
	PostgresMigrationWriterCaseResult
	VerifyArgs []string `json:"verify_args,omitempty"`
}
