package apidserver

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"io"

	"github.com/onebox-faas/faas/pkg/api"
)

// A busy Postgres snapshot includes every in-flight transaction ID. Keep
// the ds1 envelope and existing short plaintexts unchanged. The store's
// text snapshots cannot start with NUL, so mark compressed cuts inside
// the authenticated payload. Only decode after successful authentication.
const (
	compressedDeploymentCut = "\x00z1"
	maxDeploymentCutBytes   = 128 << 10
)

var errDeploymentCut = errors.New("invalid or oversized deployment snapshot")

func encodeDeploymentCut(cut string, overhead int) ([]byte, error) {
	if len(cut) == 0 || len(cut) > maxDeploymentCutBytes || cut[0] == 0 {
		return nil, errDeploymentCut
	}
	fits := func(size int) bool {
		return len("ds1.")+base64.RawURLEncoding.EncodedLen(size+overhead) <= api.MaxDeploymentSnapshotBytes
	}
	if fits(len(cut)) {
		return []byte(cut), nil
	}
	var buf bytes.Buffer
	buf.WriteString(compressedDeploymentCut)
	w := zlib.NewWriter(&buf)
	if _, err := io.WriteString(w, cut); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if !fits(buf.Len()) {
		return nil, errDeploymentCut
	}
	return buf.Bytes(), nil
}

func decodeDeploymentCut(plain []byte) (string, error) {
	if len(plain) == 0 {
		return "", errDeploymentCut
	}
	if plain[0] != 0 {
		return string(plain), nil
	}
	data, ok := bytes.CutPrefix(plain, []byte(compressedDeploymentCut))
	if !ok {
		return "", errDeploymentCut
	}
	r, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	cut, err := io.ReadAll(io.LimitReader(r, maxDeploymentCutBytes+1))
	if err != nil || len(cut) == 0 || len(cut) > maxDeploymentCutBytes {
		return "", errDeploymentCut
	}
	return string(cut), nil
}
