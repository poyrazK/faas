package vmmdgrpc

// adr: 20270101161500 — live moves. schedd drives one: the session's node
// takes rounds while it runs, the next node pulls each from it, and after the
// session's pause pulls the pause capture. Node to node, only the node schedd
// named for a capture may read it, known by its certificate.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// sandboxMover is the VMM surface live moves need; *fcvm.Manager has it.
type sandboxMover interface {
	CaptureSandboxMove(ctx context.Context, r fcvm.SandboxMoveRound) (fcvm.SandboxMoveCaptured, error)
	SandboxMoveObject(moves *fcvm.SandboxMoves, accountID, sandboxID, memKey, object string) (string, error)
	InstallSandboxMove(ctx context.Context, moves *fcvm.SandboxMoves, accountID, sandboxID, memKey string) error
	SettleSandboxMove(ctx context.Context, memKey string) (bool, error)
	FirecrackerVersion() string
}

var _ sandboxMover = (*fcvm.Manager)(nil)

// NodePeerDialer connects to another compute node's vmmd at target as this
// node, and only to the one whose certificate names node.
type NodePeerDialer func(ctx context.Context, target, node string) (*grpc.ClientConn, error)

// sandboxMoves is a vmmd's part in live moves.
type sandboxMoves struct {
	files *fcvm.SandboxMoves
	dial  NodePeerDialer

	mu sync.Mutex
	// readers maps a capture's memory key to the one node that may read it.
	readers map[string]moveReader
	// rounds are the captures this node keeps files of, with the timer that
	// deletes them.
	rounds map[string]*time.Timer
	// torn are pause captures whose volume could not be backed up with them,
	// with when each may be forgotten.
	torn map[string]time.Time
}

type moveReader struct {
	accountID, sandboxID, node string
	until                      time.Time
}

// WithSandboxMoves turns on live moves: rounds are kept in files, and dial
// reaches the node a session moves from.
func (s *Server) WithSandboxMoves(files *fcvm.SandboxMoves, dial NodePeerDialer) *Server {
	if files == nil || dial == nil {
		return s
	}
	s.moves = &sandboxMoves{files: files, dial: dial, readers: map[string]moveReader{}, rounds: map[string]*time.Timer{}, torn: map[string]time.Time{}}
	return s
}

const sandboxMoveRoundTTL = time.Duration(api.SandboxMoveRoundTTLSec) * time.Second

// refuse keeps the pause capture at key from moving: nothing holds its volume
// as the capture left it.
func (m *sandboxMoves) refuse(key string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for k, until := range m.torn {
		if now.After(until) {
			delete(m.torn, k)
		}
	}
	m.torn[key] = now.Add(sandboxMoveRoundTTL)
}

func (m *sandboxMoves) refused(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, torn := m.torn[key]
	return torn
}

// admit lets node read the capture at key until its round's TTL.
func (m *sandboxMoves) admit(accountID, sandboxID, key, node string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for k, r := range m.readers {
		if now.After(r.until) {
			delete(m.readers, k)
		}
	}
	m.readers[key] = moveReader{accountID: accountID, sandboxID: sandboxID, node: node, until: now.Add(sandboxMoveRoundTTL)}
}

// admits reports whether node may read the session's capture at key.
func (m *sandboxMoves) admits(accountID, sandboxID, key, node string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.readers[key]
	return ok && r.accountID == accountID && r.sandboxID == sandboxID && r.node == node && time.Now().Before(r.until)
}

// keep deletes the round at key after its TTL unless dropped before.
func (m *sandboxMoves) keep(accountID, sandboxID, key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.rounds[key]; t != nil {
		t.Stop()
	}
	m.rounds[key] = time.AfterFunc(sandboxMoveRoundTTL, func() { _ = m.drop(accountID, sandboxID, key) })
}

func (m *sandboxMoves) drop(accountID, sandboxID, key string) error {
	m.mu.Lock()
	if t := m.rounds[key]; t != nil {
		t.Stop()
		delete(m.rounds, key)
	}
	delete(m.readers, key)
	m.mu.Unlock()
	return m.files.Drop(accountID, sandboxID, key)
}

// mover is the move surface of a request's session, or why there is none.
func (s *Server) mover(accountID, sandboxID string, keys ...string) (sandboxMover, error) {
	mover, ok := s.vmm.(sandboxMover)
	if !ok || s.moves == nil {
		return nil, status.Error(codes.Unimplemented, "this vmmd moves no sandboxes live")
	}
	if uuid.Validate(accountID) != nil || uuid.Validate(sandboxID) != nil {
		return nil, status.Error(codes.InvalidArgument, "account_id and sandbox_id must be UUIDs")
	}
	for _, key := range keys {
		if !storagekey.IsSandboxSessionSnapshotKey(key, accountID) {
			return nil, status.Error(codes.InvalidArgument, "the storage key must be a session capture of account_id")
		}
	}
	return mover, nil
}

func validNodeName(node string) bool {
	return node != "" && len(node) <= 253 && !strings.ContainsAny(node, " \t\r\n/")
}

// sandboxRoundSettle is how long a resumed guest gets to drop the connections
// its snapshot closed.
const sandboxRoundSettle = 50 * time.Millisecond

// CaptureSandboxMove takes one round of a running session.
func (s *Server) CaptureSandboxMove(ctx context.Context, req *vmmdpb.CaptureSandboxMoveRequest) (resp *vmmdpb.CaptureSandboxMoveResponse, err error) {
	started := time.Now()
	defer func() { s.ops.Observe("CaptureSandboxMove", time.Since(started), err) }()
	mover, err := s.mover(req.GetAccountId(), req.GetSandboxId())
	if err != nil {
		return nil, err
	}
	if uuid.Validate(req.GetCaptureId()) != nil || !validNodeName(req.GetTargetNode()) {
		return nil, status.Error(codes.InvalidArgument, "capture_id must be a UUID and target_node a node")
	}
	act := s.sandboxActivityFor(req.GetInstance())
	if act == nil || act.sandboxID != req.GetSandboxId() || act.accountID != req.GetAccountId() {
		return nil, status.Error(codes.NotFound, "this node runs no such session")
	}
	captured, err := s.captureMoveRound(ctx, mover, req, act)
	if err != nil {
		if _, ok := status.FromError(err); ok {
			return nil, err
		}
		s.log.Warn("sandbox: move round failed", "sandbox_id", req.GetSandboxId(), "err", err)
		return nil, status.Error(codes.FailedPrecondition, "the session could not be captured for a move")
	}
	s.moves.keep(req.GetAccountId(), req.GetSandboxId(), captured.StorageKey)
	s.moves.admit(req.GetAccountId(), req.GetSandboxId(), captured.StorageKey, req.GetTargetNode())
	return &vmmdpb.CaptureSandboxMoveResponse{StorageKey: captured.StorageKey, FcVersion: captured.FCVersion,
		MemBytes: captured.MemBytes, VolumeBytes: captured.VolumeBytes, CaptureMs: time.Since(started).Milliseconds()}, nil
}

// captureMoveRound captures the session as a fork does, fenced against a
// pause, a fork and a handover the same way.
func (s *Server) captureMoveRound(ctx context.Context, mover sandboxMover, req *vmmdpb.CaptureSandboxMoveRequest, act *sandboxActivity) (out fcvm.SandboxMoveCaptured, err error) {
	refuse := func(why string) (fcvm.SandboxMoveCaptured, error) {
		return out, status.Error(codes.FailedPrecondition, "the session cannot move live: "+why)
	}
	if len(act.namedWriters) > 0 {
		// Their pause versions go through the shared store, and the writer's
		// lease with them.
		return refuse("it writes a named volume")
	}
	notNow := func(why string) (fcvm.SandboxMoveCaptured, error) {
		return out, status.Error(codes.Aborted, "no round of the session now: "+why)
	}
	if !act.forking.CompareAndSwap(false, true) {
		return notNow("another capture is running")
	}
	defer act.forking.Store(false)
	if act.leaving() {
		return notNow("it is pausing or ending")
	}
	if gate, ok := s.vmm.(frozenGate); ok {
		if frozen, err := gate.AwaitFrozen(ctx, req.GetInstance()); err != nil || frozen {
			// An idle session has nobody waiting on its pause.
			return notNow("it is frozen")
		}
	}
	s.beginActivity(req.GetInstance())
	defer s.endActivity(req.GetInstance())
	if err := s.prepareGuest(ctx, req.GetInstance()); err != nil {
		return out, err
	}
	endRound, ok := act.awaitRound(ctx, sandboxRoundWait)
	if !ok {
		return notNow("a call runs that cannot be resumed")
	}
	// Callers wait for the snapshot alone, not for its files. The guest drops
	// its old connections as it wakes; a call let in that instant would be
	// dropped with them, unnoticed by the host.
	endRound = sync.OnceFunc(endRound)
	defer endRound()
	resumed := func() { time.Sleep(sandboxRoundSettle); endRound() }
	return mover.CaptureSandboxMove(ctx, fcvm.SandboxMoveRound{Instance: req.GetInstance(), SandboxID: act.sandboxID,
		AccountID: act.accountID, CaptureID: req.GetCaptureId(), Volume: act.volume, Moves: s.moves.files, Resumed: resumed})
}

// OfferSandboxMove lets one node read a pause capture this node holds.
func (s *Server) OfferSandboxMove(_ context.Context, req *vmmdpb.OfferSandboxMoveRequest) (*vmmdpb.OfferSandboxMoveResponse, error) {
	mover, err := s.mover(req.GetAccountId(), req.GetSandboxId(), req.GetStorageKey())
	if err != nil {
		return nil, err
	}
	if !validNodeName(req.GetTargetNode()) {
		return nil, status.Error(codes.InvalidArgument, "target_node must name a node")
	}
	if s.moves.refused(req.GetStorageKey()) {
		return nil, status.Error(codes.FailedPrecondition, "the session's volume was not backed up with this capture")
	}
	if _, err := mover.SandboxMoveObject(s.moves.files, req.GetAccountId(), req.GetSandboxId(), req.GetStorageKey(), fcvm.SandboxMoveDrive); err != nil {
		return nil, status.Error(codes.NotFound, "this node holds no such capture")
	}
	s.moves.admit(req.GetAccountId(), req.GetSandboxId(), req.GetStorageKey(), req.GetTargetNode())
	return &vmmdpb.OfferSandboxMoveResponse{}, nil
}

// DropSandboxMove deletes a move's rounds and ends the offers of its captures.
func (s *Server) DropSandboxMove(_ context.Context, req *vmmdpb.DropSandboxMoveRequest) (*vmmdpb.DropSandboxMoveResponse, error) {
	if _, err := s.mover(req.GetAccountId(), req.GetSandboxId(), req.GetStorageKeys()...); err != nil {
		return nil, err
	}
	var errs []error
	for _, key := range req.GetStorageKeys() {
		errs = append(errs, s.moves.drop(req.GetAccountId(), req.GetSandboxId(), key))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &vmmdpb.DropSandboxMoveResponse{}, nil
}

var sandboxMoveObjects = map[vmmdpb.SandboxMoveObject]string{
	vmmdpb.SandboxMoveObject_SANDBOX_MOVE_OBJECT_MEM:     fcvm.SandboxMoveMem,
	vmmdpb.SandboxMoveObject_SANDBOX_MOVE_OBJECT_VMSTATE: fcvm.SandboxMoveVMState,
	vmmdpb.SandboxMoveObject_SANDBOX_MOVE_OBJECT_DRIVE:   fcvm.SandboxMoveDrive,
	vmmdpb.SandboxMoveObject_SANDBOX_MOVE_OBJECT_BACKING: fcvm.SandboxMoveBacking,
	vmmdpb.SandboxMoveObject_SANDBOX_MOVE_OBJECT_VOLUME:  fcvm.SandboxMoveVolume,
}

// movePeer is the calling node's name by its certificate. A caller on vmmd's
// unix socket has none: the socket's permissions are the boundary there.
func movePeer(ctx context.Context) (node string, local bool) {
	if p, ok := peer.FromContext(ctx); ok && p.AuthInfo == nil && p.Addr != nil && p.Addr.Network() == "unix" {
		return "", true
	}
	node, _ = wire.PeerCN(ctx)
	return node, false
}

// ReadSandboxMove serves one object to the node schedd named for it.
func (s *Server) ReadSandboxMove(req *vmmdpb.ReadSandboxMoveRequest, stream vmmdpb.Vmmd_ReadSandboxMoveServer) (err error) {
	keys := []string{req.GetStorageKey()}
	if base := req.GetBaseStorageKey(); base != "" {
		keys = append(keys, base)
	}
	mover, err := s.mover(req.GetAccountId(), req.GetSandboxId(), keys...)
	if err != nil {
		return err
	}
	object, ok := sandboxMoveObjects[req.GetObject()]
	if !ok {
		return status.Error(codes.InvalidArgument, "object names no part of a capture")
	}
	node, local := movePeer(stream.Context())
	files := make([]string, 0, len(keys))
	for _, key := range keys {
		if !local && !s.moves.admits(req.GetAccountId(), req.GetSandboxId(), key, node) {
			return status.Error(codes.PermissionDenied, "this capture is not offered to the calling node")
		}
		file, err := mover.SandboxMoveObject(s.moves.files, req.GetAccountId(), req.GetSandboxId(), key, object)
		switch {
		case errors.Is(err, fcvm.ErrSandboxMoveObject) && object == fcvm.SandboxMoveBacking:
			return stream.Send(&vmmdpb.ReadSandboxMoveResponse{End: &vmmdpb.ReadSandboxMoveEnd{Missing: true}})
		case errors.Is(err, fcvm.ErrSandboxMoveObject):
			return status.Error(codes.NotFound, "this node holds no such object")
		case err != nil:
			return status.Error(codes.Internal, err.Error())
		}
		files = append(files, file)
	}
	base := ""
	if len(files) == 2 {
		base = files[1]
	}
	end, err := storage.SendNodeCopy(stream.Context(), base, files[0], func(c storage.NodeCopyChunk) error {
		return stream.Send(&vmmdpb.ReadSandboxMoveResponse{Offset: c.Offset, Data: c.Data, Zeros: c.Zeros})
	})
	if err != nil {
		return status.Error(codes.Unavailable, err.Error())
	}
	return stream.Send(&vmmdpb.ReadSandboxMoveResponse{End: &vmmdpb.ReadSandboxMoveEnd{Size: end.Size, Sha256: end.SHA256}})
}

// PullSandboxMove fetches a round, or the session's pause capture, from the
// node it is on.
func (s *Server) PullSandboxMove(ctx context.Context, req *vmmdpb.PullSandboxMoveRequest) (resp *vmmdpb.PullSandboxMoveResponse, err error) {
	started := time.Now()
	defer func() { s.ops.Observe("PullSandboxMove", time.Since(started), err) }()
	keys := []string{req.GetStorageKey()}
	if base := req.GetBaseStorageKey(); base != "" {
		keys = append(keys, base)
	}
	mover, err := s.mover(req.GetAccountId(), req.GetSandboxId(), keys...)
	if err != nil {
		return nil, err
	}
	switch {
	case !validNodeName(req.GetSourceNode()) || req.GetSourceTarget() == "":
		return nil, status.Error(codes.InvalidArgument, "source_node and source_target must name the session's node")
	case req.GetVolumeBackupId() != "" && uuid.Validate(req.GetVolumeBackupId()) != nil:
		return nil, status.Error(codes.InvalidArgument, "volume_backup_id must be a UUID")
	case req.GetFcVersion() != mover.FirecrackerVersion():
		return nil, status.Error(codes.FailedPrecondition, "this node runs another Firecracker")
	case req.GetHasVolume() && s.sandboxVolumes == nil:
		return nil, status.Error(codes.FailedPrecondition, "this node keeps no sandbox volumes")
	}
	sent, err := s.pullMove(ctx, mover, req)
	if err == nil && req.GetFinal() {
		err = s.installMove(ctx, mover, req)
	}
	if err != nil {
		_ = s.moves.drop(req.GetAccountId(), req.GetSandboxId(), req.GetStorageKey())
		s.log.Warn("sandbox: move pull failed", "sandbox_id", req.GetSandboxId(), "source", req.GetSourceNode(), "final", req.GetFinal(), "err", err)
		if errors.Is(err, fcvm.ErrSandboxMoveDisk) {
			return nil, status.Error(codes.ResourceExhausted, "this node lacks the disk for the session")
		}
		return nil, status.Error(codes.Unavailable, "the capture could not be fetched from its node")
	}
	took := time.Since(started).Milliseconds()
	s.log.Info("sandbox: move pulled", "sandbox_id", req.GetSandboxId(), "source", req.GetSourceNode(), "final", req.GetFinal(),
		"sent_bytes", sent, "pull_ms", took)
	return &vmmdpb.PullSandboxMoveResponse{SentBytes: sent, PullMs: took}, nil
}

// pullMove fetches the capture's objects, all at once, into its directory.
func (s *Server) pullMove(ctx context.Context, mover sandboxMover, req *vmmdpb.PullSandboxMoveRequest) (int64, error) {
	dir, err := s.moves.files.Make(req.GetAccountId(), req.GetSandboxId(), req.GetStorageKey())
	if err != nil {
		return 0, err
	}
	s.moves.keep(req.GetAccountId(), req.GetSandboxId(), req.GetStorageKey())
	conn, err := s.moves.dial(ctx, req.GetSourceTarget(), req.GetSourceNode())
	if err != nil {
		return 0, fmt.Errorf("dial %s: %w", req.GetSourceNode(), err)
	}
	defer func() { _ = conn.Close() }()
	type pull struct {
		read      *vmmdpb.ReadSandboxMoveRequest
		base, dst string
	}
	var pulls []pull
	for object, name := range sandboxMoveObjects {
		if name == fcvm.SandboxMoveVolume && !req.GetHasVolume() {
			continue
		}
		p := pull{dst: filepath.Join(dir, name), read: &vmmdpb.ReadSandboxMoveRequest{AccountId: req.GetAccountId(),
			SandboxId: req.GetSandboxId(), StorageKey: req.GetStorageKey(), Object: object}}
		// The small objects are new every time.
		if b := req.GetBaseStorageKey(); b != "" && name != fcvm.SandboxMoveVMState && name != fcvm.SandboxMoveBacking {
			if p.base, err = mover.SandboxMoveObject(s.moves.files, req.GetAccountId(), req.GetSandboxId(), b, name); err != nil {
				return 0, fmt.Errorf("base round: %w", err)
			}
			p.read.BaseStorageKey = b
		}
		pulls = append(pulls, p)
	}
	client := vmmdpb.NewVmmdClient(conn)
	var sent atomic.Int64
	g, ctx := errgroup.WithContext(ctx)
	for _, p := range pulls {
		g.Go(func() error {
			n, err := s.pullMoveObject(ctx, client, p.read, p.base, p.dst)
			sent.Add(n)
			if err != nil {
				return fmt.Errorf("%s: %w", filepath.Base(p.dst), err)
			}
			return nil
		})
	}
	err = g.Wait()
	return sent.Load(), err
}

// sandboxMoveRoomEvery is how much a pull writes between looks at the disk.
const sandboxMoveRoomEvery = 64 << 20

func (s *Server) pullMoveObject(ctx context.Context, client vmmdpb.VmmdClient, req *vmmdpb.ReadSandboxMoveRequest, base, dst string) (sent int64, err error) {
	stream, err := client.ReadSandboxMove(ctx, req)
	if err != nil {
		return 0, err
	}
	w, err := storage.NewNodeCopyWriter(dst, base)
	if err != nil {
		return 0, err
	}
	unchecked := int64(sandboxMoveRoomEvery)
	for {
		msg, err := stream.Recv()
		if err != nil {
			w.Abort()
			return sent, err
		}
		if end := msg.GetEnd(); end != nil {
			if end.GetMissing() {
				w.Abort()
				return sent, nil
			}
			return sent, w.Finish(storage.NodeCopyEnd{Size: end.GetSize(), SHA256: end.GetSha256()})
		}
		n := int64(len(msg.GetData()))
		if unchecked += n; unchecked >= sandboxMoveRoomEvery {
			unchecked = 0
			if err := s.moves.files.Room(sandboxMoveRoomEvery, api.SandboxMoveDiskFloorBytes); err != nil {
				w.Abort()
				return sent, err
			}
		}
		if err := w.Write(storage.NodeCopyChunk{Offset: msg.GetOffset(), Data: msg.GetData(), Zeros: msg.GetZeros()}); err != nil {
			w.Abort()
			return sent, err
		}
		sent += n
	}
}

// installMove makes the pulled pause capture this node's, as if the session
// had paused here, and its volume with it.
func (s *Server) installMove(ctx context.Context, mover sandboxMover, req *vmmdpb.PullSandboxMoveRequest) (err error) {
	account, sandbox, key := req.GetAccountId(), req.GetSandboxId(), req.GetStorageKey()
	var backup *fcvm.PendingVolumeBackup
	if req.GetHasVolume() {
		defer func() {
			if err != nil {
				// The session resumes elsewhere: its volume here is stale.
				_ = s.sandboxVolumes.Remove(account, sandbox)
			}
		}()
		dir, err := s.moves.files.Make(account, sandbox, key)
		if err != nil {
			return err
		}
		backup, err = s.sandboxVolumes.InstallMoved(account, sandbox, filepath.Join(dir, fcvm.SandboxMoveVolume), req.GetVolumeBackupId())
		if err != nil {
			return err
		}
	}
	if err := mover.InstallSandboxMove(ctx, s.moves.files, account, sandbox, key); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		// Nobody hears that it is here: the session resumes elsewhere.
		if pub, ok := s.vmm.(sandboxCapturePublisher); ok {
			err = errors.Join(err, pub.UnpinSandboxCapture(key))
		}
		return err
	}
	if err := s.moves.drop(account, sandbox, key); err != nil {
		s.log.Warn("sandbox: delete a move's files", "sandbox_id", sandbox, "err", err)
	}
	if backup != nil && s.sandboxStorage != nil {
		// The source's copy, and with it an upload cut short, is deleted once
		// the session runs here. Chunks it stored are not sent again.
		s.uploadVolumeBackup(ctx, backup)
	}
	s.settleMove(ctx, mover, key)
	return nil
}

// settleMove keeps the moved capture pinned here until the shared store holds
// it. Its first node uploads it; should that node not get to it, this one
// does.
func (s *Server) settleMove(ctx context.Context, mover sandboxMover, key string) {
	ctx = context.WithoutCancel(ctx)
	wait := time.Duration(api.SandboxMoveSettleSec) * time.Second
	time.AfterFunc(wait, func() {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		settled, err := mover.SettleSandboxMove(ctx, key)
		if err != nil {
			s.log.Warn("sandbox: look for a moved capture in the shared store", "storage_key", key, "err", err)
		}
		if !settled {
			s.publishSandboxCapture(ctx, key)
		}
	})
}
