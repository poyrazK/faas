package main

// Guest writes to AF_VSOCK streams are capped at vsockWriteMax bytes each.
//
// Linux 6.18 builds a vsock packet from one write as a nonlinear skb once its
// payload is over SKB_WITH_OVERHEAD(PAGE_SIZE << PAGE_ALLOC_COSTLY_ORDER)
// (about 32 KB), and hands it to the device as one virtio descriptor per
// fragment. Firecracker (1.10 and 1.17 alike) copies such a packet into a
// connection's host-side TX buffer descriptor by descriptor; when that buffer
// fills part way, the copy returns a partial count that send_bytes discards,
// so the rest of the packet is lost without an error. A sandbox port's 8 MiB
// echo then failed every run with vmmd reading a garbage frame length, and
// any stream (WAL archiving, replication, imports, the outbound relay, the
// build registry mirror) was exposed. A write of at most vsockWriteMax bytes
// stays one linear packet, which Firecracker either takes whole or refuses.

import (
	"io"
)

// vsockWriteMax bounds one write(2) to a guest AF_VSOCK stream: half of the
// largest payload Linux 6.18 still allocates as a linear skb.
const vsockWriteMax = 16 << 10

// vsockWriteAll writes p with write in pieces of at most vsockWriteMax bytes.
func vsockWriteAll(write func([]byte) (int, error), p []byte) (int, error) {
	written := 0
	for written < len(p) {
		n, err := write(p[written:min(len(p), written+vsockWriteMax)])
		written += n
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}

// vsockWriterOnly hides every method of w but Write, so io.CopyBuffer cannot
// reach a promoted (*os.File).ReadFrom that would write past the cap.
type vsockWriterOnly struct{ w io.Writer }

func (o vsockWriterOnly) Write(p []byte) (int, error) { return o.w.Write(p) }

// vsockReadFrom copies r to w, a capped vsock writer, through w's Write.
func vsockReadFrom(w io.Writer, r io.Reader) (int64, error) {
	return io.CopyBuffer(vsockWriterOnly{w}, r, make([]byte, vsockWriteMax))
}
