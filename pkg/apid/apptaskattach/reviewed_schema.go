// adr: 20261216175400
package apptaskattach

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/gorilla/websocket"
	"github.com/onebox-faas/faas/pkg/api"
)

// RunReviewedSchema uses the same gateway and digest-checked SQL built-in
// as schema-run. The origin comes only from the platform configuration.
// Retry a starting VM (409) before attach, never a script or its delivery.
func RunReviewedSchema(ctx context.Context, origin, slug, taskID, bearer, token string, script []byte, current func() bool) string {
	endpoint, err := url.Parse(origin)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.Path != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" || bearer == "" || token == "" || len(script) == 0 {
		return "not_sent"
	}
	endpoint.Scheme = "wss"
	endpoint.Path = api.AppTaskAttachPath(slug, taskID)
	headers := http.Header{}
	headers.Set(api.AppTaskAttachTokenHeader, token)
	headers.Set("Authorization", bearer)
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second, Subprotocols: []string{api.AppTaskAttachSubprotocol}}
	return attachSchema(ctx, &dialer, endpoint.String(), headers, script, current)
}

func attachSchema(ctx context.Context, dialer *websocket.Dialer, target string, headers http.Header, script []byte, current func() bool) string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		conn, resp, err := dialer.DialContext(ctx, target, headers)
		if err == nil {
			defer func() { _ = conn.Close() }()
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			defer stop()
			return sendSchema(conn, script, current)
		}
		if resp == nil {
			return "not_sent"
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusConflict {
			return "not_sent"
		}
		select {
		case <-ctx.Done():
			return "not_sent"
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func sendSchema(conn *websocket.Conn, script []byte, current func() bool) string {
	conn.SetReadLimit(api.AppTaskAttachMaxMessageBytes)
	kind, msg, err := conn.ReadMessage()
	if err != nil || conn.Subprotocol() != api.AppTaskAttachSubprotocol || kind != websocket.BinaryMessage ||
		len(msg) != 1 || msg[0] != api.AppTaskAttachAttached || !current() {
		return "not_sent"
	}
	if conn.WriteMessage(websocket.BinaryMessage, append([]byte{api.AppTaskAttachStdin}, script...)) != nil ||
		conn.WriteMessage(websocket.BinaryMessage, []byte{api.AppTaskAttachStdinClose}) != nil {
		return "unknown"
	}
	for {
		kind, msg, err = conn.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage || len(msg) == 0 {
			return "unknown"
		}
		switch msg[0] {
		case api.AppTaskAttachStdout, api.AppTaskAttachStderr:
			// Discard provider output. Only a confirmed successful exit proves completion.
		case api.AppTaskAttachTerminal:
			result, err := api.DecodeAppTaskAttachTerminal(msg[1:])
			if err == nil && result.Status == api.AppTaskStatusSucceeded && result.ExitCode != nil && *result.ExitCode == 0 {
				return "applied"
			}
			return "unknown"
		default:
			return "unknown"
		}
	}
}
