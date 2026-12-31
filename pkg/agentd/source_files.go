package agentd

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sourceFiles unpacks the files of a run that also has a checkout
// (ADR-20261229103500 §4). apid stored them as an input image, which the
// checkout's place on the input drive leaves no room for. They land under
// /input/files, as a conversation's do. A *CheckoutError ends the run.
func (c *Checkouts) sourceFiles(ctx context.Context, claim agentstore.Claim) ([]agentrunproto.File, error) {
	final := func(err error) error { return &CheckoutError{Code: outcomeFilesUnavailable, Err: err} }
	if c == nil {
		return nil, final(errors.New("this agentd has no checkout source"))
	}
	r, err := c.Storage.Get(ctx, inputImageKey(claim.AccountID, claim.Source.SHA256))
	if objectGone(err) {
		return nil, final(errors.New("the run's files are not stored any more"))
	}
	if err != nil {
		return nil, fmt.Errorf("agentd: read the run's files: %w", err)
	}
	defer func() { _ = r.Close() }()
	tmp, err := os.CreateTemp(c.TempDir, "agent-files-*.img")
	if err != nil {
		return nil, fmt.Errorf("agentd: read the run's files: %w", err)
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	// The archive is no larger than the files, plus a header for each.
	if _, err := io.Copy(tmp, io.LimitReader(r, 2*api.AgentMissionCheckoutFilesMaxBytes)); err != nil {
		return nil, fmt.Errorf("agentd: read the run's files: %w", err)
	}
	archive, err := agentrunproto.OpenInputArchive(tmp, agentrunproto.Checkout{SHA256: claim.Source.SHA256, Bytes: claim.Source.Bytes})
	if err != nil {
		return nil, final(err)
	}
	files, err := unpackFiles(archive)
	if err != nil {
		return nil, final(err)
	}
	return files, nil
}

// unpackFiles reads the archive's regular files. As in the guest, its first
// folder is dropped. Only files for /input/files are taken, which have an
// allowance of their own.
func unpackFiles(archive io.Reader) ([]agentrunproto.File, error) {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return nil, fmt.Errorf("open the run's files: %w", err)
	}
	var out []agentrunproto.File
	var total int64
	for in := tar.NewReader(gz); ; {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the run's files: %w", err)
		}
		_, name, _ := strings.Cut(h.Name, "/")
		if h.Typeflag != tar.TypeReg || !strings.HasPrefix(name, agentrunproto.ConversationFilesDir+"/") {
			return nil, fmt.Errorf("the run's files hold an unexpected entry %q", h.Name)
		}
		if total += h.Size; total > api.AgentMissionCheckoutFilesMaxBytes || len(out) == api.AgentMissionCheckoutFilesMax {
			return nil, errors.New("the run's files are too large to send with a checkout")
		}
		content, err := io.ReadAll(in)
		if err != nil {
			return nil, fmt.Errorf("read the run's files: %w", err)
		}
		out = append(out, agentrunproto.File{Path: name, Content: content})
	}
}
