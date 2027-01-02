package sched

// adr: 20270101161500 — live moves. A session on a draining node is copied to
// another while it runs: each round captures it and sends what changed since
// the round before. Then it is evacuated as ever (sandbox_evacuate.go), but
// its pause capture goes straight to the other node, which resumes it at once.
// Whatever fails on the way leaves the ordinary evacuation, through the
// shared store.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// SandboxMoveClient is one vmmd's part in live moves.
type SandboxMoveClient interface {
	CaptureSandboxMove(ctx context.Context, req *vmmdpb.CaptureSandboxMoveRequest) (*vmmdpb.CaptureSandboxMoveResponse, error)
	OfferSandboxMove(ctx context.Context, req *vmmdpb.OfferSandboxMoveRequest) error
	PullSandboxMove(ctx context.Context, req *vmmdpb.PullSandboxMoveRequest) (*vmmdpb.PullSandboxMoveResponse, error)
	DropSandboxMove(ctx context.Context, req *vmmdpb.DropSandboxMoveRequest) error
}

// sandboxMoveRouter finds a node's SandboxMoveClient.
type sandboxMoveRouter interface {
	SandboxMoves(ctx context.Context, nodeID string) (SandboxMoveClient, error)
}

// SandboxMoves is nodeID's part in live moves.
func (r *VMMRouter) SandboxMoves(ctx context.Context, nodeID string) (SandboxMoveClient, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	moves, ok := cli.(SandboxMoveClient)
	if !ok {
		return nil, api.NewProblem(501, api.CodeNotImplemented, "Live moves unavailable", "vmmd client does not move sandboxes")
	}
	return moves, nil
}

func (c *VMMClient) CaptureSandboxMove(ctx context.Context, req *vmmdpb.CaptureSandboxMoveRequest) (*vmmdpb.CaptureSandboxMoveResponse, error) {
	fields, _ := wire.FromContext(ctx)
	return c.cli.CaptureSandboxMove(wire.WithCorrelationOutgoing(ctx, fields), req)
}

func (c *VMMClient) OfferSandboxMove(ctx context.Context, req *vmmdpb.OfferSandboxMoveRequest) error {
	fields, _ := wire.FromContext(ctx)
	_, err := c.cli.OfferSandboxMove(wire.WithCorrelationOutgoing(ctx, fields), req)
	return err
}

func (c *VMMClient) PullSandboxMove(ctx context.Context, req *vmmdpb.PullSandboxMoveRequest) (*vmmdpb.PullSandboxMoveResponse, error) {
	fields, _ := wire.FromContext(ctx)
	return c.cli.PullSandboxMove(wire.WithCorrelationOutgoing(ctx, fields), req)
}

func (c *VMMClient) DropSandboxMove(ctx context.Context, req *vmmdpb.DropSandboxMoveRequest) error {
	fields, _ := wire.FromContext(ctx)
	_, err := c.cli.DropSandboxMove(wire.WithCorrelationOutgoing(ctx, fields), req)
	return err
}

// Outcomes of a move, for its metric.
const (
	SandboxMoveDone     = "moved"
	SandboxMoveNoTarget = "no_target"
	SandboxMoveRefused  = "refused"
	SandboxMoveFailed   = "failed"
)

// sandboxMoveRefresh is how often a session that is slow to pause, because a
// call runs, is copied again, so its pause has little left to send.
var sandboxMoveRefresh = time.Duration(api.SandboxMoveRoundTTLSec) * time.Second / 3

// sandboxMove is one running session's move off source.
type sandboxMove struct {
	r      *AgentRunner
	router sandboxMoveRouter
	a      SandboxAdmission
	req    Request
	// instance is the session's VM on source.
	instance string
	source   string

	// mu is held for a round and for the hand-over; cancel ends the round.
	mu       sync.Mutex
	cancelMu sync.Mutex
	cancel   context.CancelFunc
	over     bool

	target  state.ComputeNode
	from    state.ComputeNode
	release func()
	// round is the newest round both nodes hold, "" before the first.
	round string
}

// newSandboxMove is the session's move, or nil when it cannot move live.
func (r *AgentRunner) newSandboxMove(a SandboxAdmission, nodeID, instance string) *sandboxMove {
	router, ok := r.router.(sandboxMoveRouter)
	if !ok || !r.cfg.SandboxLiveMove || a.Task != nil || a.StaticEgress != "" || a.PinnedTemplateBuild {
		return nil
	}
	for _, v := range a.NamedVolumes {
		if !v.ReadOnly {
			return nil // Its pause versions go through the shared store.
		}
	}
	req := Request{Instance: "sandbox-move-" + a.SandboxID, Plan: a.Plan, RAMMB: a.RAMMB, VCPU: a.VCPU, CPUMillicores: a.CPUMillicores, Sandbox: true}
	if a.Base != "" {
		req.basePool = r.basePool
	}
	if a.large() {
		req.agentPool = r.largePool
	}
	return &sandboxMove{r: r, router: router, a: a, req: req, instance: instance, source: nodeID}
}

// place reserves room for the session on a node that can restore its memory.
func (m *sandboxMove) place(ctx context.Context) error {
	from, ok := m.r.engine.breakerNode(ctx, m.source)
	if !ok {
		return errors.New("the session's node is unknown")
	}
	cpu := state.SnapshotCPUPlatform(from.CPUTemplate, from.CPUModel)
	nodes := map[string]state.ComputeNode{}
	req := m.req
	req.ExcludeNodeIDs = []string{m.source}
	for _, n := range m.r.engine.activeNodesForCPU(ctx) {
		if state.SnapshotCPUPlatform(n.CPUTemplate, n.CPUModel) != cpu {
			req.ExcludeNodeIDs = append(req.ExcludeNodeIDs, n.ID)
		}
		nodes[n.ID] = n
	}
	// The volume moves with the session, so its source is no preference.
	a := m.a
	a.Resume, a.Volume.NodeID = nil, ""
	placement, release, err := m.r.admitWithVolumes(ctx, a, req)
	if err != nil {
		return err
	}
	target, ok := nodes[placement.NodeID]
	if !ok || target.TargetURL == "" || placement.NodeID == m.source {
		release()
		return fmt.Errorf("node %q cannot take the move", placement.NodeID)
	}
	m.from, m.target, m.release = from, target, release
	return nil
}

// errMoveWithoutRounds: the session's node takes no round of it now, but its
// pause capture can still go straight to the target.
var errMoveWithoutRounds = errors.New("sched: no rounds of this session now")

// takeRound copies the session to the target once more and returns what it
// sent.
func (m *sandboxMove) takeRound(ctx context.Context) (sent int64, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(api.SandboxMoveRoundSec)*time.Second)
	defer cancel()
	source, err := m.router.SandboxMoves(ctx, m.source)
	if err != nil {
		return 0, err
	}
	target, err := m.router.SandboxMoves(ctx, m.target.ID)
	if err != nil {
		return 0, err
	}
	captured, err := source.CaptureSandboxMove(ctx, &vmmdpb.CaptureSandboxMoveRequest{AccountId: m.a.AccountID, SandboxId: m.a.SandboxID,
		Instance: m.instance, CaptureId: uuid.NewString(), TargetNode: m.target.Name})
	if status.Code(err) == codes.Aborted {
		return 0, errMoveWithoutRounds
	}
	if err != nil {
		return 0, fmt.Errorf("capture: %w", err)
	}
	key := captured.GetStorageKey()
	if captured.GetVolumeBytes() > api.SandboxMoveVolumeBytesMax {
		m.drop(ctx, key)
		return 0, errors.New("the session's volume holds too much to move")
	}
	pulled, err := target.PullSandboxMove(ctx, &vmmdpb.PullSandboxMoveRequest{AccountId: m.a.AccountID, SandboxId: m.a.SandboxID,
		StorageKey: key, BaseStorageKey: m.round, SourceNode: m.from.Name, SourceTarget: m.from.TargetURL,
		FcVersion: captured.GetFcVersion(), HasVolume: captured.GetVolumeBytes() > 0})
	if err != nil {
		m.drop(ctx, key)
		return 0, fmt.Errorf("pull: %w", err)
	}
	m.drop(ctx, m.round)
	m.round = key
	m.r.cfg.SandboxMoveMetrics.round(pulled.GetSentBytes())
	return pulled.GetSentBytes(), nil
}

// drop deletes a round on both nodes, or ends the offer of a pause capture; a
// vmmd does either itself after the TTL.
func (m *sandboxMove) drop(ctx context.Context, key string) {
	if key == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for _, node := range []string{m.source, m.target.ID} {
		cli, err := m.router.SandboxMoves(ctx, node)
		if err == nil {
			err = cli.DropSandboxMove(ctx, &vmmdpb.DropSandboxMoveRequest{AccountId: m.a.AccountID, SandboxId: m.a.SandboxID, StorageKeys: []string{key}})
		}
		if err != nil {
			slog.Default().Debug("sched: drop a sandbox move round", "sandbox_id", m.a.SandboxID, "node", node, "err", err)
		}
	}
}

// during runs f with the move held, unless it is over; end cancels f.
func (m *sandboxMove) during(ctx context.Context, f func(ctx context.Context) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m.cancelMu.Lock()
	over := m.over
	m.cancel = cancel
	m.cancelMu.Unlock()
	if over {
		return context.Canceled
	}
	return f(ctx)
}

// prepare copies the session to another node until little is left to send. It
// reports whether the session's pause can go to that node.
func (m *sandboxMove) prepare(ctx context.Context) bool {
	leave, err := m.r.moveTurn(ctx, m.source)
	if err != nil {
		m.r.cfg.SandboxMoveMetrics.ended(SandboxMoveFailed)
		return false
	}
	defer leave()
	started, rounds, total := time.Now(), 0, int64(0)
	outcome := SandboxMoveNoTarget
	err = m.during(ctx, func(ctx context.Context) error {
		if err := m.place(ctx); err != nil {
			return err
		}
		outcome = SandboxMoveRefused
		last := int64(-1)
		for rounds < api.SandboxMoveRoundsMax {
			sent, err := m.takeRound(ctx)
			if errors.Is(err, errMoveWithoutRounds) {
				return nil
			}
			if err != nil {
				if rounds > 0 && ctx.Err() == nil {
					return nil // The rounds before still spare the pause most of it.
				}
				return err
			}
			rounds++
			total += sent
			// Copying again helps only while each round has less to send.
			if sent <= api.SandboxMoveSettledBytes || last >= 0 && sent > last/2 {
				return nil
			}
			last = sent
		}
		return nil
	})
	if err != nil {
		if ctx.Err() == nil {
			m.r.cfg.SandboxMoveMetrics.ended(outcome)
			slog.Default().Info("sched: sandbox not moved live", "sandbox_id", m.a.SandboxID, "node", m.source, "outcome", outcome, "err", err)
		}
		m.end(ctx)
		return false
	}
	slog.Default().Info("sched: sandbox ready to move", "sandbox_id", m.a.SandboxID, "from", m.source, "to", m.target.ID,
		"rounds", rounds, "sent_bytes", total, "took_ms", time.Since(started).Milliseconds())
	return true
}

// refresh copies the session again every sandboxMoveRefresh until ctx ends:
// its pause waits for its calls.
func (m *sandboxMove) refresh(ctx context.Context) {
	tick := time.NewTicker(sandboxMoveRefresh)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := m.during(ctx, func(ctx context.Context) error { _, err := m.takeRound(ctx); return err }); err != nil &&
			!errors.Is(err, errMoveWithoutRounds) && ctx.Err() == nil {
			slog.Default().Info("sched: sandbox move not refreshed", "sandbox_id", m.a.SandboxID, "err", err)
		}
	}
}

// handOver carries the session's pause capture to the target and returns the
// node that holds it: the target, or "" for the node that took it.
func (m *sandboxMove) handOver(ctx context.Context, p SandboxPaused) string {
	m.stopRound()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.release == nil || m.over || p.DiskOnly || m.a.Volume.GB > 0 && p.VolumeBackupID == "" {
		return ""
	}
	// The whole capture: an idle session, on which nobody waits, or one whose
	// last round is gone.
	whole := time.Duration(api.SandboxMoveRoundSec) * time.Second / 2
	// The next node reads the capture no longer than the move lasts.
	defer func() { go m.drop(ctx, p.Snapshot.StorageKey) }()
	started := time.Now()
	var sent int64
	var err error
	if m.round == "" {
		sent, err = m.pullPause(ctx, p, "", whole)
	} else if sent, err = m.pullPause(ctx, p, m.round, time.Duration(api.SandboxMoveFinalSec)*time.Second); err != nil && pullWithoutRound(err) {
		// Both nodes delete a round after its TTL, and a restarted vmmd all.
		slog.Default().Info("sched: sandbox hand-over without its last round", "sandbox_id", m.a.SandboxID, "err", err)
		sent, err = m.pullPause(ctx, p, "", whole)
	}
	if err != nil {
		m.r.cfg.SandboxMoveMetrics.ended(SandboxMoveFailed)
		slog.Default().Warn("sched: sandbox hand-over failed; it resumes once its capture is uploaded",
			"sandbox_id", m.a.SandboxID, "from", m.source, "to", m.target.ID, "err", err)
		return ""
	}
	m.r.cfg.SandboxMoveMetrics.ended(SandboxMoveDone)
	m.r.cfg.SandboxMoveMetrics.handedOver(sent, time.Since(started))
	slog.Default().Info("sched: sandbox moved", "sandbox_id", m.a.SandboxID, "from", m.source, "to", m.target.ID,
		"sent_bytes", sent, "pause_ms", p.PauseMs, "hand_over_ms", time.Since(started).Milliseconds())
	return m.target.ID
}

// pullWithoutRound reports a failed hand-over that may still work without a
// base: not one too slow already, short of disk, or refused outright.
func pullWithoutRound(err error) bool {
	switch status.Code(err) {
	case codes.DeadlineExceeded, codes.Canceled, codes.ResourceExhausted, codes.FailedPrecondition, codes.Unimplemented:
		return false
	}
	return !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled)
}

// pullPause has the target fetch the pause capture as changes to round base,
// or whole.
func (m *sandboxMove) pullPause(ctx context.Context, p SandboxPaused, base string, wait time.Duration) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	source, err := m.router.SandboxMoves(ctx, m.source)
	if err != nil {
		return 0, err
	}
	target, err := m.router.SandboxMoves(ctx, m.target.ID)
	if err != nil {
		return 0, err
	}
	if err := source.OfferSandboxMove(ctx, &vmmdpb.OfferSandboxMoveRequest{AccountId: m.a.AccountID, SandboxId: m.a.SandboxID,
		StorageKey: p.Snapshot.StorageKey, TargetNode: m.target.Name}); err != nil {
		return 0, fmt.Errorf("offer: %w", err)
	}
	resp, err := target.PullSandboxMove(ctx, &vmmdpb.PullSandboxMoveRequest{AccountId: m.a.AccountID, SandboxId: m.a.SandboxID,
		StorageKey: p.Snapshot.StorageKey, BaseStorageKey: base, SourceNode: m.from.Name, SourceTarget: m.from.TargetURL,
		FcVersion: p.Snapshot.FCVersion, Final: true, HasVolume: p.VolumeBackupID != "", VolumeBackupId: p.VolumeBackupID})
	return resp.GetSentBytes(), err
}

// stopRound ends the round in flight.
func (m *sandboxMove) stopRound() {
	m.cancelMu.Lock()
	defer m.cancelMu.Unlock()
	if m.cancel != nil {
		m.cancel()
	}
}

// end gives back the target's room and deletes the last round.
func (m *sandboxMove) end(ctx context.Context) {
	m.cancelMu.Lock()
	m.over = true
	m.cancelMu.Unlock()
	m.stopRound()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.release != nil {
		m.release()
		m.release = nil
	}
	if m.round != "" {
		round := m.round
		m.round = ""
		go m.drop(context.WithoutCancel(ctx), round)
	}
}

// moveTurn waits for one of node's SandboxMovesPerNodeMax moves.
func (r *AgentRunner) moveTurn(ctx context.Context, node string) (leave func(), err error) {
	r.movesMu.Lock()
	if r.moves == nil {
		r.moves = map[string]chan struct{}{}
	}
	turns := r.moves[node]
	if turns == nil {
		turns = make(chan struct{}, api.SandboxMovesPerNodeMax)
		r.moves[node] = turns
	}
	r.movesMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(api.SandboxMoveWaitSec)*time.Second)
	defer cancel()
	select {
	case turns <- struct{}{}:
		return func() { <-turns }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
