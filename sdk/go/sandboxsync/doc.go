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
// sandbox session sync` and this package can take turns. A file of
// 256 KiB or more travels as chunks, and only the chunks the other side
// lacks are sent; use the CLI for the git fast path.
//
// A text file edited on both sides is merged when the edits are on different
// lines, and the local files a sync replaces are kept for a week: Undo
// brings them back.
//
// Transfer brings one session's file changes into another, such as a fork's
// work back into its source, without a local directory.
//
// Watch syncs again whenever either side changes, until its context ends.
//
// The package needs Go 1.25 or later (it uses os.Root); on older Go it is
// empty.
package sandboxsync
