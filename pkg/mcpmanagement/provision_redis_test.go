package mcpmanagement

import "testing"

func TestRedisPlanFromArgs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    planRedisArgs
		want    redisPlan
		wantErr bool
	}{
		{"defaults", planRedisArgs{App: "web"}, redisPlan{Cache: "web-cache", EnvKey: "REDIS_URL"}, false},
		{"long app name fits", planRedisArgs{App: "a-very-long-application-name-for-tests-x"}, redisPlan{Cache: "a-very-long-application-name-for-t-cache", EnvKey: "REDIS_URL"}, false},
		{"explicit", planRedisArgs{App: "web", Cache: "sessions", MemoryMB: 256, EnvKey: "CACHE_URL"}, redisPlan{Cache: "sessions", MemoryMB: 256, EnvKey: "CACHE_URL"}, false},
		{"bad name", planRedisArgs{App: "web", Cache: "Sessions"}, redisPlan{}, true},
		{"bad memory", planRedisArgs{App: "web", MemoryMB: 100}, redisPlan{}, true},
		{"bad key", planRedisArgs{App: "web", EnvKey: "1URL"}, redisPlan{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := redisPlanFromArgs(tc.args)
			if (err != nil) != tc.wantErr || (!tc.wantErr && got != tc.want) {
				t.Fatalf("redisPlanFromArgs(%+v) = %+v, %v; want %+v (error %v)", tc.args, got, err, tc.want, tc.wantErr)
			}
		})
	}
}
