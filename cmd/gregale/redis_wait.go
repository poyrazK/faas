package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// redisCreateWait bounds how long `redis create` waits for the cache's VM.
// Tests shorten it.
var redisCreateWait = 5 * time.Minute

// redisCreatePoll is the poll interval of waitRedisCacheReady.
var redisCreatePoll = 2 * time.Second

// waitRedisCacheReady waits until the cache's first deployment is live.
// `redis create` returned while the image was still being prepared, and
// every command answered "ERR cache unavailable" for 30 s or more (prod hunt
// 2026-11-28).
func waitRedisCacheReady(client *api.Client, name string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStderr, "Starting Redis cache %s...\n", name)
	}
	status := ""
	for {
		page, err := client.ListAppDeployments(ctx, name, "", 1)
		if err == nil && len(page.Items) > 0 {
			status = page.Items[0].Status
			switch status {
			case "live":
				return nil
			case "failed", "cancelled", "superseded":
				return fmt.Errorf("the cache's deployment %s is %s; check gregale logs %s, then delete it with gregale redis delete %s and create it again", page.Items[0].ID, status, name, name)
			}
		}
		select {
		case <-ctx.Done():
			if status == "" {
				status = "unknown"
			}
			return fmt.Errorf("the cache did not start within %s (deployment %s); it keeps starting, check gregale redis get %s", timeout, status, name)
		case <-time.After(redisCreatePoll):
		}
	}
}

// redisExplicitZero refuses a size or timeout flag set to 0. The API reads 0
// as "use the default", so `--memory 0` silently created a 128 MB cache
// (prod hunt 2026-11-28).
func redisExplicitZero(fs *flag.FlagSet, names ...string) error {
	var err error
	fs.Visit(func(f *flag.Flag) {
		for _, name := range names {
			if f.Name == name && f.Value.String() == "0" && err == nil {
				err = errors.New("--" + name + " 0 is not a valid value; leave the flag out for the default")
			}
		}
	})
	return err
}
