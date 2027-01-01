// adr: 20261027090013 §4 — vmmd is root and the guest is not trusted: the
// host itself holds an operation to its limits.
package sandboxproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// rawGuest answers one request with the given bytes and closes, whatever the
// request was.
func rawGuest(answer []byte) net.Conn {
	host, guest := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, guest) }()
	go func() {
		_, _ = guest.Write(answer)
		_ = guest.Close()
	}()
	return host
}

func rawFrame(frameType uint32, body string) []byte {
	b := binary.BigEndian.AppendUint32(nil, frameType)
	b = binary.BigEndian.AppendUint32(b, uint32(len(body)))
	return append(b, body...)
}

func rawFrames(frames ...[]byte) []byte { return bytes.Join(frames, nil) }

func TestHostHoldsADownloadToItsLimit(t *testing.T) {
	data := func(s string) []byte { return rawFrame(FrameData, s) }
	result := func(s string) []byte { return rawFrame(FrameResult, s) }
	for _, tc := range []struct {
		name   string
		op     string
		max    int64
		answer []byte
		want   string // "" is success, else a guest error code or "mismatch" / "unexpected"
		got    int
	}{
		{"exactly the limit", OpFileRead, 4, rawFrames(data("ab"), data("cd"), result(`{"bytes":4}`)), "", 4},
		{"no limit", OpFileRead, 0, rawFrames(data("abcdef"), result(`{"bytes":6}`)), "", 6},
		{"file over the limit", OpFileRead, 4, rawFrames(data("abc"), data("de"), result(`{"bytes":4}`)), CodeTooLarge, 3},
		{"archive over the limit", OpArchiveCreate, 4, rawFrames(data("abcde"), result(`{"bytes":4,"entries":1}`)), CodeTooLarge, 0},
		{"fewer reported", OpArchiveCreate, 9, rawFrames(data("abcde"), result(`{"bytes":1,"entries":1}`)), "mismatch", 5},
		{"more reported", OpFileRead, 9, rawFrames(data("ab"), result(`{"bytes":9}`)), "mismatch", 2},
		{"negative", OpFileRead, 9, result(`{"bytes":-1}`), "mismatch", 0},
		{"another stream's frames", OpFileRead, 4, rawFrames(rawFrame(FrameStdout, "abcdefgh"), result(`{"bytes":0}`)), "unexpected", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := 0
			err := Do(t.Context(), rawGuest(tc.answer), Request{Op: tc.op, Path: "f", MaxBytes: tc.max},
				func(_ uint32, body []byte) error { got += len(body); return nil }, nil)
			var refused *GuestError
			switch {
			case tc.want == "" && err != nil,
				tc.want == CodeTooLarge && (!errors.As(err, &refused) || refused.Code != CodeTooLarge),
				tc.want == "mismatch" && !errors.Is(err, ErrDownloadMismatch),
				tc.want == "unexpected" && !errors.Is(err, ErrUnexpectedFrame):
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if got != tc.got {
				t.Fatalf("the caller received %d bytes, want %d", got, tc.got)
			}
		})
	}
}

// A fetch's max_bytes is the files' size: the stream around them is longer.
func TestAFetchMayCarryMoreThanItsFiles(t *testing.T) {
	answer := rawFrames(rawFrame(FrameData, "header and file"), rawFrame(FrameResult, `{"entries":1}`))
	req := Request{Op: OpFileFetch, Path: ".", MaxBytes: 4, MaxEntries: 1}
	if err := Do(t.Context(), rawGuest(answer), req, nil, nil); err != nil {
		t.Fatal(err)
	}
}

// Whatever a guest answers, the host must end the operation, hand over no
// more than the limit, and accept only a result that counts what it received.
func FuzzGuestAnswer(f *testing.F) {
	f.Add(rawFrames(rawFrame(FrameData, "ab"), rawFrame(FrameResult, `{"bytes":2}`)), uint16(2), uint8(0))
	f.Add(rawFrames(rawFrame(FrameData, "abc"), rawFrame(FrameResult, `{"bytes":3}`)), uint16(2), uint8(1))
	f.Add(rawFrame(FrameError, `{"code":"Not A Code","message":"x"}`), uint16(9), uint8(0))
	f.Add(rawFrame(FrameResult, `{"bytes":1e99}`), uint16(9), uint8(1))
	f.Add(rawFrames(rawFrame(FrameStdout, "out"), rawFrame(FrameStderr, "err"), rawFrame(FrameEvent, `{}`), rawFrame(FrameResult, `{}`)), uint16(0), uint8(2))
	f.Add([]byte{0, 0, 0, 1, 0xff, 0xff, 0xff, 0xff}, uint16(1), uint8(0))
	f.Add([]byte{0, 0, 0}, uint16(1), uint8(2))
	f.Fuzz(func(t *testing.T, answer []byte, limit uint16, op uint8) {
		req := Request{Op: OpFileRead, Path: "f", MaxBytes: int64(limit) + 1}
		switch op % 3 {
		case 1:
			req.Op = OpArchiveCreate
		case 2:
			req = Request{Op: OpExecStats, Handle: "0123456789abcdef0123456789abcdef"}
			if req.Validate() != nil {
				req = Request{Op: OpFileList}
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		var received int64
		var raw json.RawMessage
		err := Do(ctx, rawGuest(answer), req, func(_ uint32, body []byte) error { received += int64(len(body)); return nil }, nil)
		if ctx.Err() != nil {
			t.Fatal("the operation outlived the guest's answer")
		}
		if received > int64(len(answer)) || (req.MaxBytes > 0 && received > req.MaxBytes) {
			t.Fatalf("the caller received %d bytes of a %d-byte answer, limit %d", received, len(answer), req.MaxBytes)
		}
		var refused *GuestError
		if errors.As(err, &refused) && (!errorCodeRE.MatchString(refused.Code) || len(refused.Message) > 1024) {
			t.Fatalf("the host kept an unbounded guest error: %q", refused.Code)
		}
		if err != nil || req.MaxBytes == 0 {
			return
		}
		// The accepted answer again, for its result.
		c, err := Start(ctx, rawGuest(answer), req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		if raw, err = c.Wait(ctx, nil); err != nil {
			t.Fatalf("the same answer failed the second time: %v", err)
		}
		var result struct {
			Bytes int64 `json:"bytes"`
		}
		if err := json.Unmarshal(raw, &result); err != nil || result.Bytes != received {
			t.Fatalf("accepted a result of %d bytes for %d received (%v)", result.Bytes, received, err)
		}
	})
}

// A CLI request is one short line a sandbox writes to root vmmd.
func FuzzReadCLIRequest(f *testing.F) {
	f.Add([]byte("{\"command\":\"whoami\"}\n"))
	f.Add([]byte("{\"command\":\"logs\",\"limit\":100}\n"))
	f.Add([]byte("{\"command\":\"logs\",\"limit\":101}\n"))
	f.Add([]byte("{\"command\":\"status\",\"app\":\"other\"}\n"))
	f.Add([]byte("{\"command\":\"status\"}{}\n"))
	f.Add(bytes.Repeat([]byte(" "), 4096))
	f.Fuzz(func(t *testing.T, line []byte) {
		in := bytes.NewReader(line)
		req, err := ReadCLIRequest(in)
		if read := len(line) - in.Len(); read > 1024 {
			t.Fatalf("read %d bytes of a request; a line is at most 1024", read)
		}
		if err != nil {
			return
		}
		if req.Validate() != nil || req.Limit < 0 || req.Limit > CLIMaxRows {
			t.Fatalf("accepted %+v", req)
		}
	})
}
