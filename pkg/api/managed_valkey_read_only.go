package api

import "strings"

// A read-only `gregale redis connect` session (ADR-20261116192126 amendment
// 6) may send only the commands below; the service proxy answers every
// other command with -NOPERM before it reaches the cache. The set is
// Valkey's @read commands plus connection, transaction and pub/sub receive
// commands. Scripts are not, even _RO ones: a script can keep the cache busy
// for everyone and SCRIPT KILL is not read-only. Commands whose subcommands differ
// (CLIENT KILL against CLIENT GETNAME) are listed with the subcommands a
// read-only session may use.
var managedValkeyReadOnlyCommands = func() map[string]bool {
	out := map[string]bool{}
	for _, name := range strings.Fields(`
		PING ECHO HELLO AUTH SELECT QUIT RESET INFO TIME LASTSAVE
		READONLY READWRITE DBSIZE
		MULTI EXEC DISCARD WATCH UNWATCH
		SUBSCRIBE PSUBSCRIBE SSUBSCRIBE UNSUBSCRIBE PUNSUBSCRIBE SUNSUBSCRIBE
		GET GETRANGE SUBSTR MGET STRLEN LCS GETBIT BITCOUNT BITPOS BITFIELD_RO
		EXISTS TYPE TTL PTTL EXPIRETIME PEXPIRETIME KEYS SCAN RANDOMKEY DUMP TOUCH SORT_RO
		HGET HMGET HGETALL HKEYS HVALS HLEN HEXISTS HSTRLEN HRANDFIELD HSCAN
		LRANGE LINDEX LLEN LPOS
		SMEMBERS SISMEMBER SMISMEMBER SCARD SRANDMEMBER SINTER SINTERCARD SUNION SDIFF SSCAN
		ZRANGE ZRANGEBYSCORE ZREVRANGEBYSCORE ZRANGEBYLEX ZREVRANGEBYLEX ZREVRANGE
		ZRANK ZREVRANK ZSCORE ZMSCORE ZCARD ZCOUNT ZLEXCOUNT ZRANDMEMBER ZSCAN
		ZINTER ZUNION ZDIFF ZINTERCARD
		PFCOUNT
		GEOPOS GEODIST GEOHASH GEOSEARCH GEORADIUS_RO GEORADIUSBYMEMBER_RO
		XRANGE XREVRANGE XLEN XREAD XPENDING
		`) {
		out[name] = true
	}
	return out
}()

// managedValkeyReadOnlySubcommands are the commands a read-only session may
// send only with the listed subcommands. An empty list allows every
// subcommand: those commands only report.
var managedValkeyReadOnlySubcommands = map[string][]string{
	"CLIENT":   {"ID", "GETNAME", "SETNAME", "INFO", "SETINFO", "LIST", "TRACKING", "TRACKINGINFO", "CACHING", "GETREDIR", "NO-TOUCH"},
	"COMMAND":  nil,
	"OBJECT":   nil,
	"MEMORY":   {"USAGE", "STATS", "DOCTOR", "MALLOC-STATS", "HELP"},
	"XINFO":    nil,
	"PUBSUB":   nil,
	"SCRIPT":   {"EXISTS", "HELP"},
	"FUNCTION": {"LIST", "STATS", "DUMP", "HELP"},
}

// ManagedValkeyReadOnlyNeedsSubcommand reports whether a read-only session
// must see name's first argument before deciding.
func ManagedValkeyReadOnlyNeedsSubcommand(name string) bool {
	allowed, ok := managedValkeyReadOnlySubcommands[strings.ToUpper(name)]
	return ok && allowed != nil
}

// ManagedValkeyReadOnlyAllows reports whether a read-only session may send
// name with subcommand sub (its first argument; "" when there is none).
func ManagedValkeyReadOnlyAllows(name, sub string) bool {
	name = strings.ToUpper(name)
	if managedValkeyReadOnlyCommands[name] {
		return true
	}
	allowed, ok := managedValkeyReadOnlySubcommands[name]
	if !ok {
		return false
	}
	if allowed == nil {
		return true
	}
	sub = strings.ToUpper(sub)
	for _, candidate := range allowed {
		if candidate == sub {
			return true
		}
	}
	return false
}
