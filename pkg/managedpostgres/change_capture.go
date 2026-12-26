package managedpostgres

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// CaptureSession is a session on a customer database in which the platform
// installs or removes row-change capture (ADR-20261112140000).
type CaptureSession struct {
	Conn *pgx.Conn
	// SchemaOwner owns the customer's schema and the capture objects.
	SchemaOwner string
	// Logins manages the relay's login. It is nil when Conn itself may
	// create and drop roles.
	Logins CaptureLogins
}

// CaptureLogins creates and drops the relay's login on a backend whose SQL
// sessions cannot.
type CaptureLogins interface {
	// SetCaptureLogin creates the login, or gives it a new password. It
	// grants nothing but CONNECT.
	SetCaptureLogin(ctx context.Context, role, password string) error
	// DropCaptureLogin ends the login's sessions and drops it with every
	// grant it holds. Dropping a missing login succeeds.
	DropCaptureLogin(ctx context.Context, role string) error
}

// ChangeCaptureProvider is a provider that offers row-change capture without
// PipelineSQLProvider, which also admits data pipelines: those need logical
// replication, capture needs only triggers.
type ChangeCaptureProvider interface {
	WithChangeCapture(context.Context, Database, func(CaptureSession) error) error
}

// WithChangeCapture runs run in a capture session on the account's ready
// database.
func (s *Service) WithChangeCapture(ctx context.Context, account, id string, run func(CaptureSession) error) error {
	if run == nil {
		return ErrInvalid
	}
	d, backend, err := s.readyDataset(ctx, account, id)
	if err != nil {
		return err
	}
	if provider, ok := backend.Provider.(ChangeCaptureProvider); ok {
		return provider.WithChangeCapture(ctx, d, run)
	}
	return s.WithPipelineSQL(ctx, account, id, func(conn *pgx.Conn, owner string) error {
		return run(CaptureSession{Conn: conn, SchemaOwner: owner})
	})
}
