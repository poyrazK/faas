package outbound

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// openStream yields the given SSE text and then blocks, like a server that
// keeps the stream open for later notifications.
type openStream struct {
	r       io.Reader
	blocked chan struct{}
}

func (s *openStream) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if errors.Is(err, io.EOF) {
		<-s.blocked
		return 0, io.EOF
	}
	return n, err
}

func TestReadMCPEventStreamStopsAtMatchingResponse(t *testing.T) {
	sse := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n" +
		"data: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{}}\n\n" +
		"data: {\"jsonrpc\":\"2.0\",\"id\":3,\"result\":{\"ok\":true}}\n\n"
	body := &openStream{r: strings.NewReader(sse), blocked: make(chan struct{})}
	defer close(body.blocked)
	done := make(chan struct{})
	var got []byte
	var err error
	go func() {
		got, err = readMCPEventStream(body, json.RawMessage(" 3 "), 1<<20)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("reader waited for the stream to close after the matching response")
	}
	if err != nil {
		t.Fatalf("readMCPEventStream: %v", err)
	}
	if !bytes.Equal(got, []byte(sse)) {
		t.Fatalf("got %q, want the stream through the matching event", got)
	}
}

func TestReadMCPEventStreamLimitsAndClosedStreams(t *testing.T) {
	notification := "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n"
	if _, err := readMCPEventStream(strings.NewReader(strings.Repeat(notification, 10)), json.RawMessage(`"a"`), 64); !errors.Is(err, errMCPStreamTooLarge) {
		t.Fatalf("oversized stream: err = %v, want errMCPStreamTooLarge", err)
	}
	// A server that closes without answering hands back what it sent.
	got, err := readMCPEventStream(strings.NewReader(notification), json.RawMessage(`"a"`), 1<<20)
	if err != nil || string(got) != notification {
		t.Fatalf("closed stream: got %q, %v", got, err)
	}
	if _, err := readMCPEventStream(strings.NewReader(notification), nil, 1<<20); err == nil {
		t.Fatal("missing request id: want an error")
	}
}
