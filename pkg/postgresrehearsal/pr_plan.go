package postgresrehearsal

import (
	"errors"
	"path"

	"github.com/onebox-faas/faas/pkg/api"
)

// BuildPRPlan uses only the base revision's opt-in and synthetic fixture.
func BuildPRPlan(base, head PRSource, attemptID, baseSHA, headSHA string) (api.PostgresMigrationRehearsalRequest, error) {
	plan, err := BuildNamedPRPlan(base, head, attemptID, baseSHA, headSHA)
	return plan.Request, err
}

// NamedPRPlan retains the filenames in execution order for local diagnostics.
type NamedPRPlan struct {
	Request   api.PostgresMigrationRehearsalRequest
	BaseFiles []string
	HeadFiles []string
	Traffic   *TrafficWorkload
}

func BuildNamedPRPlan(base, head PRSource, attemptID, baseSHA, headSHA string) (NamedPRPlan, error) {
	if base.Config == nil {
		return NamedPRPlan{}, prInputError(ErrPRNotOptedIn, "repository_not_opted_in", "base", PRConfigPath,
			"To enable rehearsals, commit the rehearsal config on the app's linked production branch and refresh the base ref.")
	}
	baseNames, headNames, err := prMigrationNames(base, head)
	if err != nil {
		return NamedPRPlan{}, err
	}
	plan := api.PostgresMigrationRehearsalRequest{
		AttemptID: attemptID, SourceDatabaseID: base.Config.SourceDatabaseID, BaseSHA: baseSHA, HeadSHA: headSHA,
		BaseMigrations: migrationSQL(base, baseNames), HeadMigrations: migrationSQL(head, headNames),
		FixtureSQL: base.Fixture, BaseSmokeSQL: base.Smoke, HeadSmokeSQL: head.Smoke,
	}
	if err := ValidatePlan(plan); err != nil {
		return NamedPRPlan{}, prPlanError(err, plan.SourceDatabaseID, baseNames, headNames)
	}
	return NamedPRPlan{Request: plan, BaseFiles: baseNames, HeadFiles: headNames, Traffic: base.Traffic}, nil
}

func prPlanError(err error, database string, baseNames, headNames []string) error {
	var sql *invalidPlanSQL
	switch {
	case !ValidRunID(database):
		return prInputError(ErrPRPlanInvalid, "invalid_source_database_id", "base", PRConfigPath,
			"Set source_database_id to the canonical UUID of the managed database with the app's default migration binding.")
	case errors.Is(err, errPlanMigrationCount):
		return prInputError(ErrPRPlanInvalid, "too_many_migrations", "", "migrations",
			"Keep the base and candidate batches within 32 total SQL migrations.")
	case errors.Is(err, errPlanSQLSize):
		return prInputError(ErrPRPlanInvalid, "rehearsal_plan_too_large", "", "",
			"Keep the combined migrations, seed and smoke SQL within 256 KiB.")
	case errors.As(err, &sql):
		revision, file := prPlanSQLPath(sql, baseNames, headNames)
		return prInputError(ErrPRPlanInvalid, "invalid_rehearsal_sql", revision, file,
			"Commit SQL at this path and remove any NUL bytes.")
	default:
		return ErrPRPlanInvalid
	}
}

func prPlanSQLPath(sql *invalidPlanSQL, baseNames, headNames []string) (revision, file string) {
	switch sql.group {
	case 0:
		return "base", path.Join("migrations", baseNames[sql.index])
	case 1:
		return "head", path.Join("migrations", headNames[sql.index])
	default:
		locations := [][2]string{{"base", PRFixturePath}, {"base", PRSmokePath}, {"head", PRSmokePath}}
		return locations[sql.index][0], locations[sql.index][1]
	}
}
