package sandboxtransfer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path"

	"github.com/onebox-faas/faas/pkg/api"
)

// RunDirect has the gateway make the transfer (files:transfer), so the files
// do not pass through the caller. It runs the transfer here when the gateway
// does not: one from before that route, a transfer over the gateway's limits
// or time, a busy gateway. Starting over is safe. The target takes changes
// only over the versions that were read, and chunks that arrived are kept.
func RunDirect(ctx context.Context, client *api.Client, o Options) (Result, error) {
	// A dry run moves no large files, and here its lists are complete. A
	// caller's limits under the gateway's hold only here.
	if o.DryRun || o.MaxEntries < api.SandboxTransferEntriesMax || o.MaxBytes < api.SandboxTransferBytesMax {
		return Run(ctx, client, o)
	}
	res, err := direct(ctx, client, o)
	if err == nil || ctx.Err() != nil {
		return res, err
	}
	// Whatever is wrong with the request itself is found again, and named.
	return Run(ctx, client, o)
}

func direct(ctx context.Context, client *api.Client, o Options) (Result, error) {
	req := api.SandboxTransferRequest{
		From:       api.SandboxTransferSource{SandboxID: o.From.SandboxID, Token: o.From.Token, Path: path.Join("/workspace", o.From.Dir)},
		Path:       path.Join("/workspace", o.To.Dir),
		OnConflict: o.OnConflict, AllowDeletes: o.AllowDeletes, NoMerge: o.NoMerge,
	}
	for _, s := range o.Only {
		req.Only = append(req.Only, api.SandboxTransferPath{Path: s.Path, Version: s.Version})
	}
	var res Result
	raw, err := client.SandboxData(ctx, o.To.SandboxID, o.To.Token, http.MethodPost, "/files:transfer", nil, req)
	if err != nil {
		return res, err
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return res, fmt.Errorf("read the transfer: %w", err)
	}
	if res.From != o.From.SandboxID || res.To != o.To.SandboxID {
		return res, fmt.Errorf("the gateway answered for another transfer")
	}
	return res, nil
}
