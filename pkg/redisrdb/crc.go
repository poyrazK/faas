// Package redisrdb writes and reads Redis RDB files for `gregale redis
// export` and `import` (ADR-20261116192126 amendment 8). A managed cache's
// client may not run SYNC, so the export is assembled from DUMP payloads and
// the import is replayed as RESTORE payloads: the RDB value encoding is the
// same in both, so values are copied as raw bytes and never decoded.
package redisrdb

import (
	"encoding/binary"
	"hash/crc64"
)

// jonesTable is CRC-64-Jones (Redis's crc64), reflected.
var jonesTable = crc64.MakeTable(0x95ac9329ac4bc9b5)

// crcUpdate continues Redis's crc64 (initial value 0, no final xor) over p.
// Go's crc64 complements on entry and exit, so complement around it.
func crcUpdate(crc uint64, p []byte) uint64 {
	return ^crc64.Update(^crc, jonesTable, p)
}

// Checksum is Redis's crc64 of p.
func Checksum(p []byte) uint64 { return crcUpdate(0, p) }

// DumpPayload builds the payload RESTORE takes: the value's type byte and
// encoding, the RDB version, and the crc64 of both.
func DumpPayload(valueType byte, value []byte, version uint16) []byte {
	out := make([]byte, 0, 1+len(value)+10)
	out = append(out, valueType)
	out = append(out, value...)
	out = binary.LittleEndian.AppendUint16(out, version)
	return binary.LittleEndian.AppendUint64(out, Checksum(out))
}

// SplitDumpPayload checks a DUMP payload and returns its type byte, value
// encoding and RDB version.
func SplitDumpPayload(payload []byte) (byte, []byte, uint16, error) {
	n := len(payload)
	if n < 11 {
		return 0, nil, 0, errMalformedDump
	}
	if Checksum(payload[:n-8]) != binary.LittleEndian.Uint64(payload[n-8:]) {
		return 0, nil, 0, errDumpChecksum
	}
	return payload[0], payload[1 : n-10], binary.LittleEndian.Uint16(payload[n-10 : n-8]), nil
}
