package reposcan

import (
	"math"
	"strconv"
	"strings"
)

// composeRedisSettings reads a redis service's cache size and eviction policy
// from its command (`redis-server --maxmemory 256mb --maxmemory-policy
// allkeys-lru`) and, for the size, its memory limit. Values it cannot read
// are left unset, and the cache gets its defaults.
func composeRedisSettings(s composeCandidate, command []string) (int, string) {
	var args []string
	for _, part := range command {
		args = append(args, strings.Fields(part)...)
	}
	memoryMB, policy := 0, ""
	for i, arg := range args {
		name, value, inline := strings.Cut(arg, "=")
		if !inline {
			if i+1 >= len(args) {
				continue
			}
			value = args[i+1]
		}
		switch strings.ToLower(name) {
		case "--maxmemory":
			if mb, ok := redisSizeMB(value); ok {
				memoryMB = mb
			}
		case "--maxmemory-policy":
			policy = strings.ToLower(strings.Trim(value, `"'`))
		}
	}
	if memoryMB == 0 {
		if resources, _, err := composeResources(s); err == nil && resources != nil {
			memoryMB = resources.MemoryMB
		}
	}
	return memoryMB, policy
}

// redisSizeMB reads a Redis memory size (bytes, or k/kb/m/mb/g/gb: k, m and
// g are powers of 1000, kb, mb and gb of 1024, as redis.conf reads them)
// rounded up to whole MiB. Zero (no limit) reads as unset.
func redisSizeMB(raw string) (int, bool) {
	value := strings.ToLower(strings.Trim(strings.TrimSpace(raw), `"'`))
	units := []struct {
		suffix string
		bytes  float64
	}{{"gb", 1 << 30}, {"mb", 1 << 20}, {"kb", 1 << 10}, {"g", 1e9}, {"m", 1e6}, {"k", 1e3}, {"b", 1}}
	multiplier := 1.0
	for _, unit := range units {
		if strings.HasSuffix(value, unit.suffix) {
			value, multiplier = strings.TrimSuffix(value, unit.suffix), unit.bytes
			break
		}
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || n <= 0 || math.IsInf(n, 0) || math.IsNaN(n) {
		return 0, false
	}
	mb := math.Ceil(n * multiplier / (1 << 20))
	if mb > math.MaxInt32 {
		return 0, false
	}
	return int(mb), true
}
