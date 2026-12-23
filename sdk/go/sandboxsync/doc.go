// Package sandboxsync keeps a local directory and a Gregale sandbox
// session's /workspace directory in step (ADR-20261218140941).
//
//	c := sandboxsync.New("https://api.gregale.dev", os.Getenv("GREGALE_API_KEY"))
//	res, err := c.Sync(ctx, sandboxID, "./repo", sandboxsync.Options{})
//	if err == nil && !res.Applied {
//		// res.Conflicts: paths both sides changed; nothing was changed.
//	}
//
// Sync is three-way against the manifest both sides agreed on after the
// last sync, kept in the same file the gregale CLI keeps, so `gregale
// sandbox session sync` and this package can take turns. It sends whole
// files; use the CLI for chunked, resumable transfers of large files, the
// git fast path and --watch.
//
// The package needs Go 1.25 or later (it uses os.Root); on older Go it is
// empty.
package sandboxsync
