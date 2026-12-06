package reposcan

import "testing"

func TestRedisSizeMB(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
		ok   bool
	}{
		{"256mb", 256, true},
		{"1gb", 1024, true},
		{"100m", 96, true}, // 100e6 bytes rounds up to 96 MiB
		{"1048576", 1, true},
		{"512KB", 1, true},
		{"0", 0, false},
		{"lots", 0, false},
	} {
		got, ok := redisSizeMB(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("redisSizeMB(%q) = %d, %v; want %d, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestComposeRedisSettings(t *testing.T) {
	for _, tc := range []struct {
		name       string
		candidate  composeCandidate
		command    []string
		wantMB     int
		wantPolicy string
	}{
		{"string command", composeCandidate{}, []string{"redis-server --maxmemory 256mb --maxmemory-policy allkeys-lfu"}, 256, "allkeys-lfu"},
		{"list command", composeCandidate{}, []string{"valkey-server", "--maxmemory", "1gb"}, 1024, ""},
		{"inline value", composeCandidate{}, []string{"redis-server", "--maxmemory=64mb"}, 64, ""},
		{"memory limit", composeCandidate{MemLimit: "512m"}, nil, 512, ""},
		{"command wins", composeCandidate{MemLimit: "512m"}, []string{"redis-server --maxmemory 128mb"}, 128, ""},
		{"none", composeCandidate{}, nil, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mb, policy := composeRedisSettings(tc.candidate, tc.command)
			if mb != tc.wantMB || policy != tc.wantPolicy {
				t.Fatalf("composeRedisSettings = %d, %q; want %d, %q", mb, policy, tc.wantMB, tc.wantPolicy)
			}
		})
	}
}
