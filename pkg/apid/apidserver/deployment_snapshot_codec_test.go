package apidserver

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestDeploymentHistorySnapshotEncoding(t *testing.T) {
	const overhead = 28 // GCM nonce and tag
	for _, n := range []int{0, 1, 275, 400, 1000} {
		ids := make([]string, n)
		for i := range ids {
			ids[i] = strconv.Itoa(1000000000 + i*17)
		}
		cut := "1000000000:1000020000:" + strings.Join(ids, ",")
		plain, err := encodeDeploymentCut(cut, overhead)
		if err != nil {
			t.Fatalf("%d transactions: %v", n, err)
		}
		if size := 4 + base64.RawURLEncoding.EncodedLen(len(plain)+overhead); size > api.MaxDeploymentSnapshotBytes {
			t.Fatalf("%d transactions: token size %d", n, size)
		}
		if n < 275 && string(plain) != cut {
			t.Fatal("changed a short snapshot")
		}
		got, err := decodeDeploymentCut(plain)
		if err != nil || got != cut {
			t.Fatalf("%d transactions: snapshot mismatch: %v", n, err)
		}
		if n >= 275 {
			if _, err := decodeDeploymentCut(plain[:len(plain)-1]); err == nil {
				t.Fatal("accepted truncated compressed cut")
			}
		}
	}
}

func TestDeploymentHistorySnapshotExpansionBound(t *testing.T) {
	oversized := strings.Repeat("1", maxDeploymentCutBytes+1)
	if _, err := encodeDeploymentCut(oversized, 28); err == nil {
		t.Fatal("accepted oversized cut")
	}
	var buf bytes.Buffer
	buf.WriteString(compressedDeploymentCut)
	w := zlib.NewWriter(&buf)
	if _, err := w.Write([]byte(oversized)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeDeploymentCut(buf.Bytes()); err == nil {
		t.Fatal("expanded oversized cut")
	}
}
