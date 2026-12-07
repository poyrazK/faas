package postgresrehearsal

import (
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// MaxPlanSQLBytes bounds the SQL payload of a managed rehearsal.
	MaxPlanSQLBytes   = 256 << 10
	maxPlanMigrations = 32
)

var (
	errPlanMigrationCount = errors.New("provide base migrations and at most 32 total SQL migrations")
	errPlanSQLSize        = errors.New("the rehearsal SQL exceeds 256 KiB")
)

type invalidPlanSQL struct {
	group int
	index int
}

func (*invalidPlanSQL) Error() string {
	return "each migration, fixture and smoke query must contain SQL"
}

func ValidRunID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

func ValidatePlan(p api.PostgresMigrationRehearsalRequest) error {
	if !ValidRunID(p.AttemptID) || !ValidRunID(p.SourceDatabaseID) ||
		!commitSHA.MatchString(p.BaseSHA) || !commitSHA.MatchString(p.HeadSHA) {
		return errors.New("use canonical attempt and database UUIDs and full base and candidate commit SHAs")
	}
	if len(p.BaseMigrations) == 0 || len(p.BaseMigrations)+len(p.HeadMigrations) > maxPlanMigrations {
		return errPlanMigrationCount
	}
	size := 0
	for group, statements := range [][]string{p.BaseMigrations, p.HeadMigrations, {p.FixtureSQL, p.BaseSmokeSQL, p.HeadSmokeSQL}} {
		for index, statement := range statements {
			if strings.TrimSpace(statement) == "" || strings.ContainsRune(statement, 0) {
				return &invalidPlanSQL{group: group, index: index}
			}
			size += len(statement)
		}
	}
	if size > MaxPlanSQLBytes {
		return errPlanSQLSize
	}
	return nil
}
