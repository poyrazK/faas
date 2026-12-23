package vmmdgrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"

	"github.com/google/uuid"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// The host controls storage. The guest receives an ordinary workspace
// file operation and never handles a grant or an object key.
func (s *Server) transferAgentArtifact(ctx context.Context, conn net.Conn, account string, a *vmmdpb.RunSandboxAction) ([]byte, error) {
	if s.sandboxStorage == nil {
		return nil, errors.New("artifact storage unavailable")
	}
	p, ok := sandboxproto.WorkspacePath("/workspace", a.GetExec().GetPath())
	if !ok || p == "." {
		return nil, errors.New("expected a file in /workspace")
	}
	if a.GetKind() == api.SandboxExecActionArtifactSave {
		return s.saveAgentArtifact(ctx, conn, account, a.GetActionId(), p)
	}
	// Key and Text are the admitted artifact UUID and its expected digest.
	id, err := uuid.Parse(a.GetKey())
	if err != nil || id == uuid.Nil || id.String() != a.GetKey() {
		return nil, errors.New("invalid artifact ID")
	}
	b, err := agentartifacts.Read(ctx, s.sandboxStorage, account, id.String(), a.GetText())
	if err != nil {
		return nil, errors.New("artifact unavailable or corrupt")
	}
	raw, err := execWriteBounded(ctx, conn, api.SandboxExecAction{Path: p, Content: b, Mode: 0o600}, api.AgentArtifactMaxBytes)
	var wrote api.SandboxExecFileWritten
	if err != nil || json.Unmarshal(raw, &wrote) != nil || wrote.Bytes != int64(len(b)) {
		return nil, errors.New("could not import the artifact into the workspace")
	}
	return json.Marshal(api.AgentArtifactReceipt{Bytes: wrote.Bytes, SHA256: a.GetText()})
}

func (s *Server) saveAgentArtifact(ctx context.Context, conn net.Conn, account, actionID, p string) ([]byte, error) {
	id, err := uuid.Parse(actionID)
	if err != nil || id == uuid.Nil || id.String() != actionID {
		return nil, errors.New("invalid artifact action ID")
	}
	var data bytes.Buffer
	var result sandboxproto.TransferResult
	tooLarge := errors.New("artifact exceeds the file size limit")
	req := sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: p, MaxBytes: api.AgentArtifactMaxBytes + 1}
	err = sandboxproto.Do(ctx, conn, req, func(_ uint32, b []byte) error {
		if len(b) > api.AgentArtifactMaxBytes-data.Len() {
			return tooLarge
		}
		_, err := data.Write(b)
		return err
	}, &result)
	if errors.Is(err, tooLarge) || result.Truncated {
		return nil, tooLarge
	}
	if err != nil || int64(data.Len()) != result.Bytes {
		return nil, errors.New("could not read the complete workspace file")
	}
	receipt := api.AgentArtifactReceipt{Bytes: result.Bytes, SHA256: agentartifacts.Digest(data.Bytes())}
	if err := s.sandboxStorage.Put(ctx, agentartifacts.Key(account, actionID), &data); err != nil {
		return nil, errors.New("could not save the artifact")
	}
	return json.Marshal(receipt)
}
