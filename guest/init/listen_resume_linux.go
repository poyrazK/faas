//go:build linux

package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/connreleaseproto"
	"github.com/onebox-faas/faas/pkg/extension"
	"github.com/onebox-faas/faas/pkg/guestmemproto"
	"github.com/onebox-faas/faas/pkg/profileproto"
	"github.com/onebox-faas/faas/pkg/resumetimingproto"
	"github.com/onebox-faas/faas/pkg/runtimepolicyproto"
	"golang.org/x/sys/unix"
)

// Vsock port the guest-init resume listener binds. The host side
// (vmmd's JailerVMM.TriggerResumeHook) dials VsockResumePort via FC's
// vsock proxy against the per-slot guest CID. ADR-022.
//
// The wire shape (CONNECT-port + JSON resume message + 1-byte ack) is
// covered by pkg/fcvm/vmm_test.go on the host side and
// main_linux_listen_resume_test.go on the guest side. The constants here
// must mirror pkg/fcvm/vmm.go::resumeHookGuestPort and resumeHookMsgResume;
// guest/init does not import pkg/fcvm (one-way layering).
const (
	// VsockResumePort is the AF_VSOCK port the resume hook listens on inside
	// the guest. The host's TriggerResumeHook dials this port via FC's vsock
	// proxy (vmm.go::resumeHookGuestPort). Must match on both sides.
	VsockResumePort = 1024
	// VsockResumeMsgType is the wire-format discriminator the guest accepts.
	// Matches pkg/fcvm/vmm.go::resumeHookMsgResume.
	VsockResumeMsgType uint32 = 1
	// VsockResumeAckOK / AckNack are the single-byte ack values written back
	// after the resume hook returns. 0 = ok, anything else = nack.
	VsockResumeAckOK   = 0
	VsockResumeAckNack = 1
	// The remaining values keep the wire fail-closed while making a metal
	// failure diagnosable. Older hosts treat every non-zero value as a NACK;
	// current vmmd includes the value in its error.
	VsockResumeAckHeader        = 6
	VsockResumeAckMessageType   = 7
	VsockResumeAckBodyLength    = 8
	VsockResumeAckBodyRead      = 9
	VsockResumeAckJSON          = 10
	VsockResumeAckEntropyBase64 = 11
	VsockResumeAckEntropyLength = 12
	// A configured application after_restore callback failed or timed out.
	VsockResumeAckAfterRestore     = 13
	VsockResumeAckBeforeCheckpoint = 14
	// VsockResumeAckUserspaceReseed: a registered Node or Python process did
	// not confirm its userspace RNG reseed (ADR-687). vmmd cold-boots instead
	// of serving a process that may replay the snapshot's random values.
	VsockResumeAckUserspaceReseed = 15
	// VsockExtensionAckUnavailable answers an extension event that no
	// extension endpoint accepted (ADR-20261025150000). vmmd then stops sending
	// per-request invoke events to this instance for
	// extension.InvokeUnavailableBackoff. Older hosts read it as a NACK of a
	// best-effort hook and only log it at debug level.
	VsockExtensionAckUnavailable = 16
	// VsockResumeCapUserspaceReseed follows an OK ack when the reseed
	// barrier ran (ADR-687). vmmd refuses a restore without it, which is how
	// snapshots taken by an older guest-init retire themselves. Hosts that
	// read one byte ignore it.
	VsockResumeCapUserspaceReseed = 0x01
	// VsockResumeMaxEntropyBytes is the upper bound on the entropy payload
	// the guest will accept. Mirrors pkg/fcvm/vmm.go::resumeHookEntropyBytes
	// (256); we keep the host's constant in sync via the V6 metal test. If
	// the host ever ships more than this, we treat it as a wire error and
	// nack — never inject untrusted bytes into the entropy pool.
	VsockResumeMaxEntropyBytes = 256
	// VsockResumeMaxBodyBytes mirrors vmmd's resumeHookMaxBodyBytes. The
	// envelope includes the base64 entropy plus host time and traceparent;
	// capping it at encoded entropy + 64 rejected valid packets.
	VsockResumeMaxBodyBytes = 8 * 1024
	// VsockExtensionMsgType is the host-initiated lifecycle notification
	// discriminator. It shares the resume listener and CONNECT handshake but
	// carries a bounded phase/metadata envelope instead of resume state.
	VsockExtensionMsgType uint32 = 3
	// A terminal init capture asks guest-init to call the configured app hook.
	VsockBeforeCheckpointMsgType uint32 = 5
	// VsockExtensionMaxBodyBytes mirrors extension.MaxEventBytes.
	VsockExtensionMaxBodyBytes = 16 * 1024
	// VsockAppCPULimitMsgType carries a live app quota update over the same
	// host-initiated control listener used for resume and extension events.
	VsockAppCPULimitMsgType      = runtimepolicyproto.AppCPULimitMessageType
	VsockAppCPULimitMaxBodyBytes = runtimepolicyproto.AppCPULimitMaxBodyBytes
)

type extensionHookRequest struct {
	Phase    extension.Phase   `json:"phase"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// warmBuilderResume is signalled after a successful resume-hook request. A
// builder guest uses the same host→guest vsock handshake as app restores, but
// consumes the successful request as permission to start the next build.
// The buffer prevents the short-lived gRPC restore call from racing the
// builder's wait loop.
var warmBuilderResume = make(chan struct{}, 1)
var warmBuilderEnabled atomic.Bool
var beforeCheckpoint atomic.Pointer[beforeCheckpointRuntime]

func enableWarmBuilderResume() {
	warmBuilderEnabled.Store(true)
}

func signalWarmBuilderResume() {
	select {
	case warmBuilderResume <- struct{}{}:
	default:
		// A duplicate resume is harmless; one pending wake is enough to
		// release the builder wait loop.
	}
}

func waitWarmBuilderResume() {
	<-warmBuilderResume
}

// VsockResumeBindCID is the CID the guest's listener binds on. We use
// VMADDR_CID_ANY (0xffffffff) so the listener accepts inbound on whatever
// CID Firecracker assigned this instance (slot-derived, see pkg/fcvm/
// GuestVsockCID). The Linux kernel reports the host's CID as
// VMADDR_CID_HOST=2, so binding on 2 or 3 would target the wrong end of
// the connection.
const VsockResumeBindCID = 0xffffffff

// listenResumeHook opens an AF_VSOCK socket bound to VsockResumePort on
// VsockResumeBindCID (VMADDR_CID_ANY) and spawns acceptResumeConns in the
// background. Called from boot() before the supervisor starts the app, so
// the post-restore dial from vmmd never races the listener coming up.
//
// Binding on VMADDR_CID_ANY accepts inbound on whatever CID Firecracker
// assigned this instance — the slot-derived guest_cid from
// pkg/fcvm/GuestVsockCID. The Linux kernel's VMADDR_CID_HOST is 2 (NOT 3);
// binding on 2 would target the host kernel's vsock namespace, not ours.
//
// The listener is multi-shot: each connection runs the resume hook once and
// closes. Production Restore dials exactly once; a re-dial re-runs the hook,
// which is harmless on a healthy guest and useful for operator debugging.
//
// Idempotency: acceptResumeConns retries interrupted and aborted accepts. A
// terminal error closes the listener and is logged. The boot() caller does not
// wait on this goroutine.
func listenResumeHook(log *slog.Logger, onResume ...func()) error {
	return listenResumeHookWithExtension(log, func() {
		for _, callback := range onResume {
			if callback != nil {
				callback()
				break
			}
		}
	}, nil, nil)
}

func listenResumeHookWithExtension(log *slog.Logger, onResume func(), onExtension func(extensionHookRequest) error, onCritical func() error, onCPULimit ...func(int) error) error {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("vsock socket: %w", err)
	}
	addr := &unix.SockaddrVM{CID: VsockResumeBindCID, Port: VsockResumePort}
	if err := unix.Bind(fd, addr); err != nil {
		_ = unix.Close(fd)
		return fmt.Errorf("vsock bind (cid=VMADDR_CID_ANY) %d: %w", VsockResumePort, err)
	}
	if err := unix.Listen(fd, 1); err != nil {
		_ = unix.Close(fd)
		return fmt.Errorf("vsock listen: %w", err)
	}
	if onExtension == nil && onCritical == nil && len(onCPULimit) == 0 {
		go acceptResumeConns(fd, log, onResume)
	} else {
		go acceptResumeConnsWithExtension(fd, log, unix.Accept4, onResume, onExtension, onCritical, onCPULimit...)
	}
	return nil
}

// acceptResumeConns accepts connections on fd and dispatches each to a
// goroutine running handleResumeConn. Sequential accepts; each handle runs in
// its own goroutine so a slow hook does not back up the listener.
func acceptResumeConns(fd int, log *slog.Logger, onResume ...func()) {
	acceptResumeConnsWith(fd, log, unix.Accept4, onResume...)
}

// Own the listening descriptor for the lifetime of the accept loop. A terminal
// error must not leave a listening socket with no goroutine to service it.
func acceptResumeConnsWith(fd int, log *slog.Logger, accept func(int, int) (int, unix.Sockaddr, error), onResume ...func()) {
	defer func() { _ = unix.Close(fd) }()
	for {
		raw, _, err := accept(fd, unix.SOCK_CLOEXEC)
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.ECONNABORTED) {
			continue
		}
		if err != nil {
			log.Warn("vsock accept ended", "err", err)
			return
		}
		f := os.NewFile(uintptr(raw), "vsock")
		go handleResumeConn(f, log, onResume...)
	}
}

func acceptResumeConnsWithExtension(fd int, log *slog.Logger, accept func(int, int) (int, unix.Sockaddr, error), onResume func(), onExtension func(extensionHookRequest) error, onCritical func() error, onCPULimit ...func(int) error) {
	defer func() { _ = unix.Close(fd) }()
	for {
		raw, _, err := accept(fd, unix.SOCK_CLOEXEC)
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.ECONNABORTED) {
			continue
		}
		if err != nil {
			log.Warn("vsock accept ended", "err", err)
			return
		}
		f := os.NewFile(uintptr(raw), "vsock")
		go handleResumeConnWithExtension(f, log, onResume, onExtension, onCritical, onCPULimit...)
	}
}

// handleResumeConn reads the resume request, runs RunResumeHook, and writes
// the ack. Closes the file on return regardless of error.
//
// Wire format (ADR-022): 4-byte big-endian msg type + 4-byte big-endian body
// length + JSON body {"hostTimeUnixNano": N} + 1-byte ack. The length prefix
// keeps the guest off EOF-watching — some AF_VSOCK proxies don't propagate
// CloseWrite promptly through to the guest side.
// runResumeHookFn is RunResumeHook behind a seam: the kernel reseed and clock
// step need root, but the userspace reseed barrier after them does not.
var runResumeHookFn = runResumeHookTimed

// resumeAckFrame is a successful resume's ack. A guest that holds the
// ADR-687 contract follows it with a capability byte; that byte also carries
// resumetimingproto.CapTimings and the timing frame comes last, where a host
// that reads only the capability byte never sees it. A guest that does not
// hold the contract sends the bare ack, exactly as before.
func resumeAckFrame(reseedContract bool, timings resumetimingproto.Timings) []byte {
	ack := []byte{VsockResumeAckOK}
	if !reseedContract {
		return ack
	}
	framed, err := resumetimingproto.AppendFrame([]byte{VsockResumeAckOK, VsockResumeCapUserspaceReseed | resumetimingproto.CapTimings}, timings)
	if err != nil {
		return append(ack, VsockResumeCapUserspaceReseed)
	}
	return framed
}

func handleResumeConn(f *os.File, log *slog.Logger, onResume ...func()) {
	handleResumeConnWithExtension(f, log, func() {
		for _, callback := range onResume {
			if callback != nil {
				callback()
				break
			}
		}
	}, nil, nil)
}

func handleResumeConnWithExtension(f *os.File, log *slog.Logger, onResume func(), onExtension func(extensionHookRequest) error, onCritical func() error, onCPULimit ...func(int) error) {
	defer func() { _ = f.Close() }()

	var hdr [8]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		log.Warn("vsock read header", "err", err)
		resumeDiag(fmt.Sprintf("resume: read header err=%v", err))
		return
	}
	received := time.Now()
	msgType := binary.BigEndian.Uint32(hdr[:4])
	if msgType == VsockExtensionMsgType {
		handleExtensionConn(f, log, hdr[4:], onExtension)
		return
	}
	if msgType == VsockBeforeCheckpointMsgType {
		handleBeforeCheckpointConn(f, log, hdr[4:])
		return
	}
	if msgType == VsockAppCPULimitMsgType {
		handleAppCPULimitConn(f, log, hdr[4:], firstCPULimitHandler(onCPULimit))
		return
	}
	if msgType == connreleaseproto.MessageType {
		handleReleaseConnectionsConn(f, log, hdr[4:])
		return
	}
	if msgType == guestmemproto.MessageType {
		handleMemoryStatsConn(f, log, hdr[4:])
		return
	}
	if msgType == profileproto.CaptureMessageType {
		handleProfileCaptureConn(f, log, hdr[4:])
		return
	}
	if msgType != VsockResumeMsgType {
		log.Warn("vsock unknown msg type", "type", msgType)
		resumeDiag(fmt.Sprintf("resume: unknown message type=%d", msgType))
		_, _ = f.Write([]byte{VsockResumeAckMessageType})
		return
	}
	if executionGuestMode.Load() && !executionGuest.Load() {
		log.Warn("execution resume rejected after payload admission")
		_, _ = f.Write([]byte{VsockResumeAckNack})
		return
	}
	bodyLen := binary.BigEndian.Uint32(hdr[4:8])
	// Guard against a malicious peer pinning the guest on a giant body.
	// The cap mirrors vmmd's 8 KiB resumeHookMaxBodyBytes and is deliberately
	// independent of the entropy cap because the JSON envelope carries host
	// time and traceparent in addition to base64 entropy.
	if bodyLen == 0 || bodyLen > uint32(VsockResumeMaxBodyBytes) {
		log.Warn("vsock resume body length out of range", "len", bodyLen, "max", VsockResumeMaxBodyBytes)
		resumeDiag(fmt.Sprintf("resume: body length out of range=%d max=%d", bodyLen, VsockResumeMaxBodyBytes))
		_, _ = f.Write([]byte{VsockResumeAckBodyLength})
		return
	}
	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(f, body); err != nil {
		log.Warn("vsock read body", "err", err)
		resumeDiag(fmt.Sprintf("resume: read body len=%d err=%v", bodyLen, err))
		_, _ = f.Write([]byte{VsockResumeAckBodyRead})
		return
	}
	var req struct {
		HostTimeUnixNano    int64  `json:"hostTimeUnixNano"`
		Entropy             string `json:"entropy"`             // base64; decode + ioctl(RNDADDENTROPY)
		Traceparent         string `json:"traceparent"`         // W3C; empty is tolerated (issues PR-4)
		EventPublishVerdict bool   `json:"eventPublishVerdict"` // ADR-20261031102000; absent from an older vmmd
		IdentityReload      bool   `json:"identityReload"`      // ADR-20261031193635; restore of a branch from a credential-free capture
		// QualificationReceipt is sent only by a native qualification
		// restore: re-attest the boot configuration under a fresh token.
		QualificationReceipt *struct {
			Token  string `json:"token"`
			MACKey string `json:"macKey"` // hex; never logged
		} `json:"qualificationReceipt"`
		// ADR-20261107160000: the serving instance; absent from an older vmmd.
		Identity *struct {
			InstanceID string `json:"instanceId"`
			NodeID     string `json:"nodeId"`
			Region     string `json:"region"`
		} `json:"identity"`
		// ADR-20261213134629 §8: whether the namespace this guest now runs
		// in carries IPv6. An older vmmd omits it and never gives a
		// namespace IPv6, so absent means off.
		IPv6 bool `json:"ipv6"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		log.Warn("vsock resume body parse", "err", err)
		resumeDiag(fmt.Sprintf("resume: body json err=%v", err))
		_, _ = f.Write([]byte{VsockResumeAckJSON})
		return
	}
	// The vmmd restoring this VM decides how in-guest publishes are answered,
	// whichever vmmd the snapshot booted under.
	eventPublishVerdict.Store(req.EventPublishVerdict)
	// ADR-022: host entropy is what makes two restores of one snapshot
	// diverge (virtio-rng state is part of the snapshot, and the CRNG is
	// only rekeyed after it is mixed in). A resume without it would serve
	// with the snapshot's random state, so it NACKs and vmmd cold-boots.
	if req.Entropy == "" {
		log.Warn("vsock resume entropy missing")
		resumeDiag("resume: entropy missing")
		_, _ = f.Write([]byte{VsockResumeAckEntropyLength})
		return
	}
	var entropy []byte
	{
		decoded, decErr := base64.StdEncoding.DecodeString(req.Entropy)
		if decErr != nil {
			log.Warn("vsock resume entropy base64", "err", decErr)
			resumeDiag(fmt.Sprintf("resume: entropy base64 err=%v", decErr))
			_, _ = f.Write([]byte{VsockResumeAckEntropyBase64})
			return
		}
		if len(decoded) == 0 || len(decoded) > VsockResumeMaxEntropyBytes {
			log.Warn("vsock resume entropy length out of range", "len", len(decoded), "max", VsockResumeMaxEntropyBytes)
			resumeDiag(fmt.Sprintf("resume: entropy length out of range=%d max=%d", len(decoded), VsockResumeMaxEntropyBytes))
			_, _ = f.Write([]byte{VsockResumeAckEntropyLength})
			return
		}
		entropy = decoded
	}
	timings := resumetimingproto.Timings{ReadUs: time.Since(received).Microseconds()}

	if err := runResumeHookFn(req.HostTimeUnixNano, entropy, &timings); err != nil {
		// Keep ACK=1 as the generic NACK for malformed/unknown failures, but
		// preserve the failing stage on the wire for vmmd diagnostics. Every
		// non-zero value remains a fail-closed NACK to older hosts.
		ack := byte(VsockResumeAckNack)
		switch {
		case strings.Contains(err.Error(), "resume: add entropy:"):
			ack = 2
		case strings.Contains(err.Error(), "resume: reseed entropy:"):
			ack = 3
		case strings.Contains(err.Error(), "resume: step clock:"):
			ack = 4
		case strings.Contains(err.Error(), "resume: write uuid marker:"):
			ack = 5
		}
		log.Error("vsock resume hook failed", "err", err, "ack", ack)
		_, _ = f.Write([]byte{ack})
		return
	}
	// Issue #555 PR-4: stash the W3C traceparent for the supervisor
	// to read at Start(). The package var is the only safe seam
	// between the vsock accept goroutine and the supervisor's main
	// goroutine — the resume hook doesn't return a value, and the
	// runner env can't be threaded back through the supervisor
	// without a refactor that breaks the test fixture.
	// ADR-20261107160000: publish the serving instance before any workload
	// code runs again. A failed write is not a uniqueness failure, so the
	// resume proceeds and the file keeps an older identity.
	if id := req.Identity; id != nil {
		if err := publishResumedInstanceIdentity(id.InstanceID, id.NodeID, id.Region, time.Now()); err != nil {
			log.Warn("vsock resume: instance identity not published", "err", err)
		}
	}
	// ADR-20261213134629 §8: match eth0's IPv6 to the namespace before the
	// workload runs again, and tell vmmd what it got.
	if req.IPv6 || tenantIPv6On.Load() {
		timings.IPv6 = setTenantIPv6(req.IPv6, log)
	}
	// ADR-687: the kernel is reseeded; now every registered workload process
	// must reseed its userspace generators before the instance can serve.
	stage := time.Now()
	stats, err := reseedRestoredWorkloads()
	if err != nil {
		log.Error("vsock resume: userspace reseed failed", "err", err)
		resumeDiag(fmt.Sprintf("resume: userspace reseed err=%v", err))
		_, _ = f.Write([]byte{VsockResumeAckUserspaceReseed})
		return
	}
	timings.UserspaceReseedUs = time.Since(stage).Microseconds()
	timings.ReseedClients = stats.Clients
	timings.ReseedSlowestUs, timings.ReseedSlowestRuntime = stats.Slowest.Microseconds(), stats.SlowestRuntime
	// ADR-20261109140000: report, never refuse, interpreter processes the
	// barrier could not reach.
	coverage := resumeReseedCoverage()
	if n, runtimes := coverage.unregistered, coverage.runtimes; n > 0 {
		timings.ReseedUnregistered, timings.ReseedUnregisteredRuntimes = n, strings.Join(runtimes, ",")
		// The line lands in the customer's logs on every wake; it named no
		// remedy (prod hunt 2026-11-21, a plain Go net/http app).
		log.Warn("restore: processes not covered by the userspace RNG reseed may repeat random values across wakes",
			"processes", n, "runtimes", timings.ReseedUnregisteredRuntimes, "docs", reseedDocsURL)
	}
	// ADR-20261110170000: Go ID libraries keep per-process random state that
	// nothing outside the program can reset.
	if libs := coverage.goIDModules; len(libs) > 0 {
		log.Warn("restore: Go ID libraries in this app may generate the same IDs in instances restored from one snapshot",
			"modules", strings.Join(libs, ","), "docs", reseedDocsURL)
	}
	stage = time.Now()
	resumeGuestProfiles()
	timings.ProfilesUs = time.Since(stage).Microseconds()
	SetResumeTraceparent(req.Traceparent)
	// The userspace reseed above runs first, so an application
	// after_restore callback never sees the snapshot's random state.
	switch {
	case req.IdentityReload:
		// The branch's identity replaces the capture's placeholders, and
		// the hook's acknowledgement goes back to vmmd. A guest that cannot
		// reload refuses, so vmmd cold-boots the branch instead.
		stage = time.Now()
		reload := restoreIdentityReloader.Load()
		if reload == nil {
			log.Warn("restore identity reload requested but after_restore.identity is not reload")
			_, _ = f.Write([]byte{VsockResumeAckAfterRestore})
			return
		}
		digest, err := (*reload)()
		if err != nil {
			log.Warn("restore identity reload failed", "err", err)
			_, _ = f.Write([]byte{VsockResumeAckAfterRestore})
			return
		}
		timings.AfterRestoreUs = time.Since(stage).Microseconds()
		timings.IdentityDigest = digest
	case onCritical != nil:
		stage = time.Now()
		if err := onCritical(); err != nil {
			log.Warn("application after_restore hook failed", "err", err)
			_, _ = f.Write([]byte{VsockResumeAckAfterRestore})
			return
		}
		timings.AfterRestoreUs = time.Since(stage).Microseconds()
	}
	timings.TotalUs = time.Since(received).Microseconds()
	_, _ = f.Write(resumeAckFrame(restoreReseedContractHolds(), timings))
	if receipt := req.QualificationReceipt; receipt != nil {
		// vmmd opens the restore's guest-event channel only after this ack.
		go emitQualificationRestoreReceiptFn(log, receipt.Token, receipt.MACKey)
	}
	if warmBuilderEnabled.Load() {
		signalWarmBuilderResume()
	}
	if onResume != nil {
		onResume()
	}
}

func handleBeforeCheckpointConn(f *os.File, log *slog.Logger, lengthHeader []byte) {
	if binary.BigEndian.Uint32(lengthHeader) != 0 {
		_, _ = f.Write([]byte{VsockResumeAckBodyLength})
		return
	}
	profilingActive := pauseGuestProfiles()
	cfg := beforeCheckpoint.Load()
	if cfg == nil && profilingActive {
		_, _ = f.Write([]byte{VsockResumeAckOK})
		return
	}
	if cfg == nil {
		log.Warn("before_checkpoint requested without guest configuration")
		_, _ = f.Write([]byte{VsockResumeAckBeforeCheckpoint})
		return
	}
	if err := callBeforeCheckpointHook(cfg.hook, cfg.port); err != nil {
		resumeGuestProfiles()
		log.Warn("application before_checkpoint hook failed", "err", err)
		_, _ = f.Write([]byte{VsockResumeAckBeforeCheckpoint})
		return
	}
	_, _ = f.Write([]byte{VsockResumeAckOK})
}

// handleMemoryStatsConn answers vmmd's pre-capture memory question with a
// /proc/meminfo summary. It is diagnostic only: vmmd captures regardless.
func handleMemoryStatsConn(f *os.File, log *slog.Logger, lengthHeader []byte) {
	if binary.BigEndian.Uint32(lengthHeader) != 0 {
		_, _ = f.Write([]byte{VsockResumeAckBodyLength})
		return
	}
	reply, err := memoryStatsReply("/proc/meminfo")
	if err != nil {
		log.Warn("memory stats", "err", err)
		_, _ = f.Write([]byte{VsockResumeAckJSON})
		return
	}
	_, _ = f.Write(reply)
}

// memoryStatsReply frames the reply as an OK byte, a 4-byte big-endian length
// and the guestmemproto.Stats JSON.
func memoryStatsReply(path string) ([]byte, error) {
	// nolint:forbidigo // fixed procfs path inside the guest.
	in, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = in.Close() }()
	stats, err := guestmemproto.Parse(in)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(stats)
	if err != nil {
		return nil, err
	}
	reply := make([]byte, 5, 5+len(body))
	reply[0] = VsockResumeAckOK
	binary.BigEndian.PutUint32(reply[1:5], uint32(len(body)))
	return append(reply, body...), nil
}

func firstCPULimitHandler(handlers []func(int) error) func(int) error {
	if len(handlers) == 0 {
		return nil
	}
	return handlers[0]
}

func handleAppCPULimitConn(f *os.File, log *slog.Logger, lengthHeader []byte, apply func(int) error) {
	bodyLen := binary.BigEndian.Uint32(lengthHeader)
	if bodyLen == 0 || bodyLen > uint32(VsockAppCPULimitMaxBodyBytes) {
		log.Warn("vsock app CPU policy body length out of range", "len", bodyLen, "max", VsockAppCPULimitMaxBodyBytes)
		_, _ = f.Write([]byte{VsockResumeAckBodyLength})
		return
	}
	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(f, body); err != nil {
		log.Warn("vsock read app CPU policy body", "err", err)
		_, _ = f.Write([]byte{VsockResumeAckBodyRead})
		return
	}
	var req runtimepolicyproto.AppCPULimitUpdate
	if err := json.Unmarshal(body, &req); err != nil || !api.ValidAnyAppCPUCeilingMillicores(req.CPUMillicores) {
		log.Warn("vsock app CPU policy body rejected", "err", err, "cpu_millicores", req.CPUMillicores)
		_, _ = f.Write([]byte{VsockResumeAckJSON})
		return
	}
	if apply == nil {
		_, _ = f.Write([]byte{VsockResumeAckNack})
		return
	}
	if err := apply(req.CPUMillicores); err != nil {
		log.Warn("apply guest app CPU policy", "cpu_millicores", req.CPUMillicores, "err", err)
		_, _ = f.Write([]byte{VsockResumeAckNack})
		return
	}
	_, _ = f.Write([]byte{VsockResumeAckOK})
}

func handleExtensionConn(f *os.File, log *slog.Logger, lengthHeader []byte, onExtension func(extensionHookRequest) error) {
	bodyLen := binary.BigEndian.Uint32(lengthHeader)
	if bodyLen == 0 || bodyLen > uint32(VsockExtensionMaxBodyBytes) {
		log.Warn("vsock extension body length out of range", "len", bodyLen, "max", VsockExtensionMaxBodyBytes)
		_, _ = f.Write([]byte{VsockResumeAckBodyLength})
		return
	}
	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(f, body); err != nil {
		log.Warn("vsock read extension body", "err", err)
		_, _ = f.Write([]byte{VsockResumeAckBodyRead})
		return
	}
	var req extensionHookRequest
	if err := json.Unmarshal(body, &req); err != nil || !req.Phase.Valid() || len(req.Metadata) > 32 {
		if err == nil {
			err = fmt.Errorf("invalid phase or metadata")
		}
		log.Warn("vsock extension body parse", "err", err)
		_, _ = f.Write([]byte{VsockResumeAckJSON})
		return
	}
	for key, value := range req.Metadata {
		if strings.TrimSpace(key) == "" || len(key) > 128 || len(value) > 1024 {
			log.Warn("vsock extension metadata out of range", "key", key)
			_, _ = f.Write([]byte{VsockResumeAckJSON})
			return
		}
	}
	ack := byte(VsockResumeAckOK)
	if onExtension != nil && extension.IsUnavailable(onExtension(req)) {
		ack = VsockExtensionAckUnavailable
	}
	_, _ = f.Write([]byte{ack})
}
