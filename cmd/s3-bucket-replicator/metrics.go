package main

import (
	"context"
	"errors"
	"flag"
	"net"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/s3replication"
)

func runMetrics(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metrics", flag.ContinueOnError)
	listen := flags.String("listen", "127.0.0.1:9416", "operator loopback address for /metrics")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("metrics accepts only --listen")
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("metrics --listen must use a literal loopback address and port")
	}
	pool, err := openReplicationPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	server := &http.Server{
		Addr: *listen, Handler: s3replication.NewMetricsHandler(s3replication.Store{Pool: pool}),
		ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
	}
	shutdown := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(shutdown)
		deadline, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(deadline); err != nil {
			_ = server.Close()
		}
	})
	err = server.ListenAndServe()
	if !stop() {
		<-shutdown
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
