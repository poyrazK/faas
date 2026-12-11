package forwardstream

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
)

// HTTPStream is the server side of ForwardHTTPStream.
type HTTPStream = grpc.BidiStreamingServer[vmmdpb.ForwardHTTPStreamRequest, vmmdpb.ForwardHTTPStreamResponse]

// Private headers of the persistent bridge's H2C hop (cmd/vmmd-stream-bridge
// framing.go). The bridge strips every X-Faas-Bridge-* request header before
// the guest sees the request.
const (
	BridgePersistentHeader = "X-Faas-Bridge-Persistent"
	BridgeProtocolHeader   = "X-Faas-Bridge-Protocol"
	BridgePortHeader       = "X-Faas-Bridge-Port"
	BridgeHostHeader       = "X-Faas-Bridge-Host"
	BridgeFramingHeader    = "X-Faas-Bridge-Framing"
	BridgeGateHeader       = "X-Faas-Bridge-Gate"
)

// BridgeH2CTransport is an HTTP/2 cleartext client transport to a bridge's
// data socket, checking each connection's peer with verifyPeer.
func BridgeH2CTransport(socket string, verifyPeer func(net.Conn) error) *http2.Transport {
	return &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, _, _ string, _ *tls.Config) (net.Conn, error) {
			var d net.Dialer
			conn, err := d.DialContext(ctx, "unix", socket)
			if err != nil {
				return nil, err
			}
			if err := verifyPeer(conn); err != nil {
				_ = conn.Close()
				return nil, err
			}
			return conn, nil
		},
		IdleConnTimeout: 5 * time.Minute,
		ReadIdleTimeout: 30 * time.Second,
		PingTimeout:     15 * time.Second,
		// ADR-127 §D2 (Layer 9): the same pins as the other H2C transports
		// (newGuestH2CTransport in cmd/vmmd-stream-bridge,
		// newInternalProxyH2CTransport in pkg/gateway).
		MaxReadFrameSize:           1 << 20,
		MaxHeaderListSize:          1 << 20,
		StrictMaxConcurrentStreams: true,
	}
}

// GuestHTTPClient returns guest redirects to the customer unchanged:
// following Location inside the microVM would change both status and
// destination before public ingress delivers the guest response.
func GuestHTTPClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// NewForwardHTTPRequest preserves the gateway's request-body framing across
// the gRPC hop. http.NoBody closes the H2 stream in its initial headers so
// the bridge can pass a known-empty body to the guest transport.
func NewForwardHTTPRequest(ctx context.Context, init *vmmdpb.ForwardHTTPRequestInit, body io.Reader) (*http.Request, error) {
	method := init.GetMethod()
	if method == "" {
		method = "POST"
	}
	if init.GetContentLengthKnown() && init.GetContentLength() < 0 {
		return nil, fmt.Errorf("known content length cannot be negative")
	}
	requestBody := body
	if init.GetContentLengthKnown() && init.GetContentLength() == 0 {
		requestBody = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://unix"+init.GetRequestUri(), requestBody)
	if err != nil {
		return nil, err
	}
	if init.GetContentLengthKnown() {
		req.ContentLength = init.GetContentLength()
	}
	return req, nil
}

// BridgeProtocol is the bridge framing for a request: FAAS_BRIDGE_PROTOCOL
// when set (h1 or h2c; anything else is h1), else the app's protocol.
func BridgeProtocol(init *vmmdpb.ForwardHTTPRequestInit) string {
	return BridgeProtocolWith(BridgeProtocolOverride(), init)
}

// BridgeProtocolOverride is this process's FAAS_BRIDGE_PROTOCOL: h1 or h2c
// when set (anything else is h1), else empty.
func BridgeProtocolOverride() string {
	override := strings.TrimSpace(os.Getenv("FAAS_BRIDGE_PROTOCOL"))
	switch override {
	case "", "h1", "h2c":
		return override
	default:
		return "h1"
	}
}

// BridgeProtocolWith is BridgeProtocol with override (BridgeProtocolOverride's
// values) in place of this process's environment.
func BridgeProtocolWith(override string, init *vmmdpb.ForwardHTTPRequestInit) string {
	switch override {
	case "":
		return AppProtocolToBridgeProtocol(init.GetAppProtocol())
	case "h2c":
		return "h2c"
	default:
		return "h1"
	}
}

// AppProtocolToBridgeProtocol translates app_protocol (ADR-124 {http1,
// http2, grpc}) into the bridge framing (ADR-126 {h1, h2c}). Unknown or
// empty values fall back to h1, the zero-behavior-change baseline; apid
// rejects out-of-set values, so an unknown one is logged.
func AppProtocolToBridgeProtocol(appProtocol string) string {
	switch appProtocol {
	case "http2", "grpc":
		return "h2c"
	case "http1", "":
		return "h1"
	default:
		slog.Warn("forwardstream: unknown app_protocol from ForwardHTTPRequestInit; falling back to legacy h1+chunked bridge path",
			"app_protocol", appProtocol, "fallback", "h1")
		return "h1"
	}
}

// SanitizeHeaderValue strips CR, LF and NUL: the bridge writes values
// verbatim toward the guest, so CR/LF would smuggle a header line.
func SanitizeHeaderValue(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\r' || c == '\n' || c == 0 {
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// responseBodyBuffers holds the 8 KiB read buffers of response-body pumps.
// A buffer per response was vmmd's largest allocation per request
// (2026-11-06 allocs profile), mostly for bodies of a few bytes.
var responseBodyBuffers = sync.Pool{New: func() any {
	buf := make([]byte, 8*1024)
	return &buf
}}

// ResponseSender is the response half of a ForwardHTTPStream.
type ResponseSender interface {
	Send(*vmmdpb.ForwardHTTPStreamResponse) error
}

// SendResponseBody streams body in chunks of at most 8 KiB, as each read
// returns them, and reports nil at EOF. Each chunk is a copy: gRPC may still
// hold a sent message, so the buffer is reused only for the next read.
func SendResponseBody(stream ResponseSender, body io.Reader) error {
	pooled := responseBodyBuffers.Get().(*[]byte)
	defer responseBodyBuffers.Put(pooled)
	buf := *pooled
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if serr := stream.Send(&vmmdpb.ForwardHTTPStreamResponse{
				Frame: &vmmdpb.ForwardHTTPStreamResponse_BodyChunk{
					BodyChunk: append([]byte(nil), buf[:n]...),
				},
			}); serr != nil {
				return status.Errorf(codes.Internal, "send body chunk: %v", serr)
			}
		}
		if errors.Is(rerr, io.EOF) {
			return nil
		}
		if rerr != nil {
			return status.Errorf(codes.Internal, "read body: %v", rerr)
		}
	}
}
