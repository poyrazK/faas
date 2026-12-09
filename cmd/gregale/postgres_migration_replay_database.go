package main

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

const (
	replayDatabaseName  = "gregale_replay"
	replayOwnerRole     = "gregale_replay_owner"
	replayMigrationRole = "gregale_replay_migration"
	replayRuntimeRole   = "gregale_replay_runtime"
)

type postgresReplayDatabase struct {
	name, endpoint, port, migrationPassword, runtimePassword string
}

func startPostgresReplayDatabase(ctx context.Context, major int) (postgresReplayDatabase, *postgresReplayProblem) {
	var db postgresReplayDatabase
	// A replay owns a database on the developer's machine. Reject Docker
	// contexts that point to a remote engine before creating anything.
	if host := os.Getenv("DOCKER_HOST"); host != "" && !localReplayDockerHost(host) {
		return db, &postgresReplayProblem{"docker_local_required", "Use a local Docker context for migration replay."}
	}
	endpoint, err := docker(ctx, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if err != nil {
		return db, &postgresReplayProblem{"docker_unavailable", "Start Docker and make sure its local context is available."}
	}
	endpoint = strings.TrimSpace(endpoint)
	if !localReplayDockerHost(endpoint) {
		return db, &postgresReplayProblem{"docker_local_required", "Use a local Docker context for migration replay."}
	}
	if _, err := dockerWithTimeout(ctx, 5*time.Second, "--host", endpoint, "version", "--format", "{{.Server.Version}}"); err != nil {
		return db, &postgresReplayProblem{"docker_unavailable", "Start the local Docker daemon and rerun replay."}
	}
	image := "docker.io/library/postgres:" + strconv.Itoa(major)
	if err := ensureDockerImage(ctx, []string{"--host", endpoint}, image, osStderr); err != nil {
		return db, &postgresReplayProblem{"postgres_image_unavailable", "Make the selected PostgreSQL image available to Docker and rerun replay."}
	}
	db = postgresReplayDatabase{name: "gregale-postgres-replay-" + uuid.NewString(), endpoint: endpoint,
		migrationPassword: uuid.NewString(), runtimePassword: uuid.NewString()}
	adminPassword := uuid.NewString()
	_, err = docker(ctx, "--host", endpoint, "run", "--detach", "--rm", "--name", db.name, "--publish", "127.0.0.1::5432",
		"--env", "POSTGRES_DB="+replayDatabaseName, "--env", "POSTGRES_PASSWORD="+adminPassword, image)
	if err != nil {
		return db, &postgresReplayProblem{"postgres_container_unavailable", "Check that Docker can start a local PostgreSQL container and rerun replay."}
	}
	out, err := docker(ctx, "--host", endpoint, "port", db.name, "5432/tcp")
	host, port, portErr := net.SplitHostPort(strings.TrimSpace(out))
	if err != nil || portErr != nil || host != "127.0.0.1" {
		return db, &postgresReplayProblem{"postgres_container_unavailable", "Check Docker's loopback port publishing and rerun replay."}
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		return db, &postgresReplayProblem{"postgres_container_unavailable", "Check Docker's loopback port publishing and rerun replay."}
	}
	db.port = port
	admin, err := db.config("postgres", adminPassword)
	if err != nil {
		return db, &postgresReplayProblem{"postgres_client_config_invalid", "Check local PostgreSQL client settings such as PGSERVICE, then rerun replay."}
	}
	ready, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var conn *pgx.Conn
	for ready.Err() == nil {
		conn, err = pgx.ConnectConfig(ready, admin)
		if err == nil {
			break
		}
		if sleepContext(ready, 250*time.Millisecond) != nil {
			break
		}
	}
	if conn == nil {
		return db, &postgresReplayProblem{"postgres_not_ready", "Check the local PostgreSQL image and Docker logs, then rerun replay."}
	}
	defer closeReplayConnection(ctx, conn)
	var version int
	if err := conn.QueryRow(ready, "SELECT current_setting('server_version_num')::integer").Scan(&version); err != nil || version/10000 != major {
		return db, &postgresReplayProblem{"postgres_major_unverified", "Check that the Docker image serves the requested PostgreSQL major version."}
	}
	if _, err := conn.Exec(ready, db.roleSetupSQL()); err != nil {
		return db, &postgresReplayProblem{"postgres_roles_unavailable", "Check that the local PostgreSQL image supports replay role setup."}
	}
	return db, nil
}

func localReplayDockerHost(host string) bool {
	return strings.HasPrefix(host, "unix:///") || strings.HasPrefix(host, "npipe:////./pipe/")
}

func (db postgresReplayDatabase) roleSetupSQL() string {
	// Passwords are generated UUIDs. Only the launcher uses the admin
	// session; the plan runs as non-superuser logins.
	return fmt.Sprintf(`
CREATE ROLE %[1]s NOLOGIN NOINHERIT;
CREATE ROLE %[2]s LOGIN NOINHERIT PASSWORD '%[4]s';
CREATE ROLE %[3]s LOGIN NOINHERIT PASSWORD '%[5]s';
ALTER DATABASE gregale_replay OWNER TO %[1]s;
REVOKE CONNECT, CREATE, TEMPORARY ON DATABASE gregale_replay FROM PUBLIC;
REVOKE CONNECT ON DATABASE postgres, template1 FROM PUBLIC;
ALTER SCHEMA public OWNER TO %[1]s;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT %[1]s TO %[2]s;
ALTER ROLE %[2]s SET role TO %[1]s;
GRANT CONNECT ON DATABASE gregale_replay TO %[2]s, %[3]s;
GRANT USAGE ON SCHEMA public TO %[3]s;
ALTER DEFAULT PRIVILEGES FOR ROLE %[1]s REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;
ALTER DEFAULT PRIVILEGES FOR ROLE %[1]s IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %[3]s;
ALTER DEFAULT PRIVILEGES FOR ROLE %[1]s IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO %[3]s;
ALTER DEFAULT PRIVILEGES FOR ROLE %[1]s IN SCHEMA public GRANT EXECUTE ON FUNCTIONS TO %[3]s;
`, replayOwnerRole, replayMigrationRole, replayRuntimeRole, db.migrationPassword, db.runtimePassword)
}

func (db postgresReplayDatabase) config(user, password string) (*pgx.ConnConfig, error) {
	dsn := url.URL{Scheme: "postgresql", User: url.UserPassword(user, password), Host: "127.0.0.1:" + db.port,
		Path: "/" + replayDatabaseName, RawQuery: "sslmode=disable&connect_timeout=2&target_session_attrs=any"}
	config, err := pgx.ParseConfig(dsn.String())
	if err != nil {
		return nil, err
	}
	config.RuntimeParams = nil
	config.Fallbacks = nil
	return config, nil
}

func (db postgresReplayDatabase) session(user, password string, migration bool) postgresrehearsal.SQLSession {
	return func(ctx context.Context, run func(*pgx.Conn, string) error) error {
		config, err := db.config(user, password)
		if err != nil {
			return err
		}
		conn, err := pgx.ConnectConfig(ctx, config)
		if err != nil {
			return err
		}
		defer closeReplayConnection(ctx, conn)
		if migration {
			if err := postgresrehearsal.ConfigureMigrationSession(ctx, conn); err != nil {
				return err
			}
		}
		return run(conn, "")
	}
}

func closeReplayConnection(ctx context.Context, conn *pgx.Conn) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_ = conn.Close(cleanup)
}

func (db postgresReplayDatabase) close(ctx context.Context) *postgresReplayProblem {
	_, err := dockerWithTimeout(context.WithoutCancel(ctx), 15*time.Second, "--host", db.endpoint, "rm", "-fv", db.name)
	if err == nil || strings.Contains(err.Error(), "No such container") {
		return nil
	}
	return &postgresReplayProblem{"postgres_cleanup_failed", "Remove the replay container with docker rm -fv " + db.name + "."}
}
