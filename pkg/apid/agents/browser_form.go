package agents

import "github.com/onebox-faas/faas/pkg/api"

// browserFormActions are gregale_browser's form and page actions
// (ADR-20261211201414 §6), taken once their switch is on.
var browserFormActions = map[string]bool{api.SandboxBrowserActionDrag: true, api.SandboxBrowserActionCheck: true}
