// Package browserrecording holds the browser session recording replay page
// (ADR-20261201081510 §5): apid serves it beside a recording's routes, and
// the CLI writes a copy with a downloaded recording, where it plays the
// folder offline.
package browserrecording

import _ "embed"

//go:embed player.html
var playerHTML []byte

// PlayerHTML is the self-contained replay page.
func PlayerHTML() []byte { return playerHTML }
