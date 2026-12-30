package apidserver

import (
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// SetVisualCheckFiles makes the server look able to picture pages, kept in
// files. No browser is ever opened.
func SetVisualCheckFiles(e TestEnv, files storage.StorageBackend) {
	e.s.sandboxAPI = &sandboxes.Handler{Store: &agentstore.Store{}, Files: files, Browser: true, WebNetwork: true, BrowserActions: true}
}
