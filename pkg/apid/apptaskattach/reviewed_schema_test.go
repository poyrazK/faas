// adr: 20261216175400
package apptaskattach

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestReviewedSchemaDelivery(t *testing.T) {
	for _, tc := range []struct {
		mode, want string
		sent       int32
	}{
		{"success", "applied", 1}, {"queued", "applied", 1}, {"stale", "not_sent", 0},
		{"disconnect", "unknown", 1}, {"failed", "unknown", 1}, {"forbidden", "not_sent", 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var attempts, sent atomic.Int32
			script := []byte("reviewed script")
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count := attempts.Add(1)
				if tc.mode == "queued" && count == 1 {
					w.WriteHeader(409)
					return
				}
				if tc.mode == "forbidden" {
					w.WriteHeader(403)
					return
				}
				up := websocket.Upgrader{Subprotocols: []string{api.AppTaskAttachSubprotocol}}
				conn, err := up.Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				if err := conn.WriteMessage(websocket.BinaryMessage, []byte{api.AppTaskAttachAttached}); err != nil {
					t.Error(err)
					return
				}
				_, msg, err := conn.ReadMessage()
				if tc.mode == "stale" && err != nil {
					return
				}
				if err != nil || len(msg) == 0 || msg[0] != api.AppTaskAttachStdin || string(msg[1:]) != string(script) {
					t.Error("unexpected input", err)
					return
				}
				sent.Add(1)
				_, closeMsg, err := conn.ReadMessage()
				if err != nil || len(closeMsg) != 1 || closeMsg[0] != api.AppTaskAttachStdinClose {
					t.Error("missing stdin close")
					return
				}
				if tc.mode == "disconnect" {
					return
				}
				status, code := api.AppTaskStatusSucceeded, 0
				if tc.mode == "failed" {
					status, code = api.AppTaskStatusFailed, 1
				}
				data, err := api.EncodeAppTaskAttachTerminal(api.AppTaskAttachTerminalMessage{Status: status, ExitCode: &code})
				if err != nil {
					t.Error(err)
					return
				}
				if err := conn.WriteMessage(websocket.BinaryMessage, append([]byte{api.AppTaskAttachStderr}, "private-output"...)); err != nil {
					t.Error(err)
				}
				if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			dialer := &websocket.Dialer{TLSClientConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone(), Subprotocols: []string{api.AppTaskAttachSubprotocol}}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			status := attachSchema(ctx, dialer, "wss"+strings.TrimPrefix(srv.URL, "https"), nil, script, func() bool { return tc.mode != "stale" })
			wantAttempts := int32(1)
			if tc.mode == "queued" {
				wantAttempts = 2
			}
			if status != tc.want || sent.Load() != tc.sent || attempts.Load() != wantAttempts {
				t.Fatal(status, sent.Load(), attempts.Load())
			}
		})
	}
}
