package secretd

// ADR-20261204214006 amendment 2: a database task's VM receives the task's
// console login as its only secret, DATABASE_URL. A database task has no
// app, so OpenAppSecrets cannot authorize it. The node whose schedd claimed
// the task holds its start lease and runs its VM; secretd opens the login,
// read from the task row itself, only for that node, only with the lease's
// token, and only while the task is starting.

import (
	"context"
	"crypto/subtle"
	"errors"
	"time"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"google.golang.org/grpc/codes"
)

// ErrUnknownPostgresDatabaseTask is returned for a task id no row has.
var ErrUnknownPostgresDatabaseTask = errors.New("no such database task")

// PostgresDatabaseTaskLogin is what secretd checks before opening a
// database task's login.
type PostgresDatabaseTaskLogin struct {
	// AccountID is the task's account; the envelope must be bound to it.
	AccountID string
	Status    string
	// LeaseToken and LeaseOwner are empty when the task holds no lease.
	// LeaseOwner is the node id of the schedd that claimed the task.
	LeaseToken      string
	LeaseOwner      string
	LeaseExpiresAt  time.Time
	CancelRequested bool
	// LoginDisabled reports that apid turned the login off.
	LoginDisabled bool
	// Ciphertext is the sealed login; nil once it is gone.
	Ciphertext []byte
}

// PostgresDatabaseTaskLoginStore is the optional Store extension
// OpenPostgresDatabaseTaskLogin reads and records through.
type PostgresDatabaseTaskLoginStore interface {
	// PostgresDatabaseTaskLogin returns taskID's login state, or
	// ErrUnknownPostgresDatabaseTask.
	PostgresDatabaseTaskLogin(ctx context.Context, taskID string) (PostgresDatabaseTaskLogin, error)
	// RecordPostgresDatabaseTaskLoginOpen appends the open to
	// secret_open_audit under the task.
	RecordPostgresDatabaseTaskLoginOpen(ctx context.Context, nodeID, taskID string) error
}

// OpenPostgresDatabaseTaskLogin implements secretdpb.SecretdServer.
func (s *Server) OpenPostgresDatabaseTaskLogin(ctx context.Context, req *secretdpb.OpenPostgresDatabaseTaskLoginRequest) (*secretdpb.OpenPostgresDatabaseTaskLoginResponse, error) {
	taskID, token := req.GetTaskId(), req.GetLeaseToken()
	if taskID == "" || token == "" {
		return nil, rpcErr(codes.InvalidArgument, "secretd needs a database task id and its lease token")
	}
	store, ok := s.store.(PostgresDatabaseTaskLoginStore)
	if !ok {
		return nil, rpcErr(codes.Unimplemented, "this secretd does not open database task logins")
	}
	name, nodeID, err := s.caller(ctx, rpcOpenPostgresDatabaseTaskLogin)
	if err != nil {
		return nil, err
	}
	login, err := s.postgresDatabaseTaskLogin(ctx, store, name, nodeID, taskID, token)
	if err != nil {
		return nil, err
	}
	value, err := s.openPostgresDatabaseTaskLogin(login)
	if err != nil {
		s.log.Warn("secretd: refused database task login envelope", "node", logsanitize.Field(name), "task_id", logsanitize.Field(taskID), "err", err)
		s.metrics.refuse(rpcOpenPostgresDatabaseTaskLogin, envelopeReason(err))
		return nil, rpcErr(codes.FailedPrecondition, "secretd refused the database task login envelope")
	}
	// The record precedes the plaintext: an open that cannot be recorded
	// does not happen.
	if err := store.RecordPostgresDatabaseTaskLoginOpen(ctx, nodeID, taskID); err != nil {
		s.log.Error("secretd: record database task login open", "node", logsanitize.Field(name), "task_id", logsanitize.Field(taskID), "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not record the open")
	}
	s.metrics.open(rpcOpenPostgresDatabaseTaskLogin, "grant")
	return &secretdpb.OpenPostgresDatabaseTaskLoginResponse{Value: value}, nil
}

// postgresDatabaseTaskLogin admits nodeID only while it owns taskID's
// unexpired start lease named by token, and the task still waits for its
// login.
func (s *Server) postgresDatabaseTaskLogin(ctx context.Context, store PostgresDatabaseTaskLoginStore, name, nodeID, taskID, token string) (PostgresDatabaseTaskLogin, error) {
	refuse := func(reason, msg string) (PostgresDatabaseTaskLogin, error) {
		s.log.Warn("secretd: refused database task login", "node", logsanitize.Field(name), "task_id", logsanitize.Field(taskID), "reason", reason)
		s.metrics.refuse(rpcOpenPostgresDatabaseTaskLogin, ReasonNotAuthorized)
		return PostgresDatabaseTaskLogin{}, rpcErr(codes.PermissionDenied, "secretd refused: "+msg)
	}
	login, err := store.PostgresDatabaseTaskLogin(ctx, taskID)
	if errors.Is(err, ErrUnknownPostgresDatabaseTask) {
		return refuse("no task", "the caller does not start that database task")
	}
	if err != nil {
		s.log.Error("secretd: database task lookup", "task_id", logsanitize.Field(taskID), "err", err)
		return PostgresDatabaseTaskLogin{}, rpcErr(codes.Unavailable, "secretd could not look up the database task")
	}
	if login.LeaseOwner == "" || login.LeaseOwner != nodeID || login.LeaseToken == "" ||
		subtle.ConstantTimeCompare([]byte(login.LeaseToken), []byte(token)) != 1 || !s.now().Before(login.LeaseExpiresAt) {
		return refuse("lease mismatch", "the caller does not start that database task")
	}
	if login.Status != "starting" || login.CancelRequested {
		return refuse("not starting", "the database task is not starting")
	}
	if login.LoginDisabled || len(login.Ciphertext) == 0 {
		return refuse("no login", "the database task has no login")
	}
	return login, nil
}

// openPostgresDatabaseTaskLogin opens the sealed login, which must be bound
// to the task's account and hold DATABASE_URL alone.
func (s *Server) openPostgresDatabaseTaskLogin(login PostgresDatabaseTaskLogin) (string, error) {
	if len(s.identities) == 0 {
		return "", errors.New("secretd holds no runtime identity")
	}
	inner, binding, err := secretbox.OpenMultiBound(s.identities, login.Ciphertext)
	if err != nil {
		return "", err
	}
	defer clear(inner)
	if err := binding.Require(login.AccountID); err != nil {
		if errors.Is(err, secretbox.ErrUnbound) {
			return "", err
		}
		return "", errors.Join(errWrongAccount, err)
	}
	value, ok := inner[api.PostgresDatabaseTaskEnvKey]
	if !ok || len(inner) != 1 || value == "" {
		return "", errors.New("envelope does not hold exactly the database task login")
	}
	return value, nil
}
