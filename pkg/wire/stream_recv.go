package wire

import "context"

// RecvUntilDone returns recv's next message, or ctx's error as soon as ctx
// ends while recv is still blocked. A server handler that loops on
// stream.Recv() never sees StreamDrain cancel its context: Recv follows the
// original stream, so an idle client-streaming RPC held GracefulStop for the
// whole grace (vmmd's ReportCapacity stream held every compute schedd stop at
// 5 s, 2026-12-10). Pass the handler's stream.Context().
//
// When ctx ends first, the handler returns while recv is still blocked; gRPC
// then finishes the stream and the blocked RecvMsg returns an error, whose
// result is dropped. grpc-go documents only that Send and Recv may run on
// different goroutines, so TestRecvUntilDoneOnAnIdleGRPCStream proves this
// teardown against a real server under -race (google.golang.org/grpc v1.84).
func RecvUntilDone[T any](ctx context.Context, recv func() (T, error)) (T, error) {
	type result struct {
		msg T
		err error
	}
	got := make(chan result, 1)
	go func() {
		msg, err := recv()
		got <- result{msg, err}
	}()
	select {
	case r := <-got:
		return r.msg, r.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}
