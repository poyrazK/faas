// adr: 20261231180000 — a Redis group's lag is counted when Redis does not
// know it, and a Kafka broker that cannot be reached fails the poll.

package sched

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestRedisCountsUnreadEntries(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	ids := make([]string, redisLagCountMax+50)
	for i := range ids {
		id, err := client.XAdd(ctx, &redis.XAddArgs{Stream: "orders", Values: []string{"payload", "x"}}).Result()
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	poller := &redisPoller{client: client, stream: "orders", group: "faas"}
	for _, tc := range []struct {
		position string
		want     int64
	}{
		{ids[len(ids)-1], 0},
		{ids[len(ids)-4], 3},
		{ids[0], redisLagCountMax},
		{"0-0", redisLagCountMax},
	} {
		if got, err := poller.countUnread(ctx, tc.position); err != nil || got != tc.want {
			t.Errorf("unread after %s = %d, %v; want %d", tc.position, got, err, tc.want)
		}
	}
}

func TestKafkaUnreachableBrokerFailsThePoll(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	poller, err := NewKafkaPollerWithoutEgressGuard(sqlc.Trigger{Config: []byte(`{"brokers":["` + addr + `"],"topic":"orders","group":"faas"}`)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = poller.Close() })
	var last error
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		if last = poller.Poll(context.Background(), sqlc.Trigger{}).Error; last != nil {
			break
		}
	}
	if last == nil || !strings.Contains(last.Error(), "connect to broker "+addr) {
		t.Fatalf("polls of an unreachable broker reported %v", last)
	}
}
