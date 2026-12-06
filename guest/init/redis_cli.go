package main

// `gregale redis cli` (ADR-20261116192126): guest-init sends one command to a
// managed cache from inside the app's network and prints the reply the way
// redis-cli does on a terminal. The portable parts (RESP request encoding, a bounded
// reply reader and the reply formatting) live in pkg/rediscli.

import (
	"fmt"
	"io"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/rediscli"
)

var errRedisCLIReplyTooLarge = rediscli.ErrReplyTooLarge

// redisCLIReply is one parsed reply.
type redisCLIReply = rediscli.Reply

// redisCLIRequest encodes args as one RESP array of bulk strings.
func redisCLIRequest(args []string) []byte { return rediscli.Request(args) }

// readRedisCLIReply reads one reply of at most maxBytes.
func readRedisCLIReply(r io.Reader, maxBytes int) (redisCLIReply, error) {
	return rediscli.ReadReply(r, maxBytes)
}

// formatRedisCLIReply prints a reply as redis-cli does on a terminal.
func formatRedisCLIReply(reply redisCLIReply) string { return rediscli.Format(reply) }

// redisCLIReplyTooLargeMessage names the reply cap, which the shared reader's
// error does not.
func redisCLIReplyTooLargeMessage() string {
	return fmt.Sprintf("the reply is larger than the %d MiB the command can print; "+
		"read it in parts (SCAN, HSCAN, GETRANGE, LRANGE with a range) or use gregale redis connect",
		api.ManagedValkeyCLIMaxReplyBytes>>20)
}

// redisCLIConnectionHint explains a cache connection that failed before any
// reply: the proxy closes connections it does not authorize.
func redisCLIConnectionHint(target string, err error) string {
	cache, _, _ := strings.Cut(target, ".")
	return fmt.Sprintf("could not get a reply from %s: %v\n"+
		"The cache refused or dropped the connection. Check that this app is bound to it "+
		"(gregale redis bind %s --app APP) and that the cache exists (gregale redis get %s).\n",
		target, err, cache, cache)
}

// redisCLIErrorMessageMax keeps the failure message inside schedd's bound.
const redisCLIErrorMessageMax = 4096

// redisCLIErrorMessage is the Redis error reply as the failure message:
// without redis-cli's "(error) " prefix, bounded, never empty.
func redisCLIErrorMessage(formatted string) string {
	message := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(formatted), "(error)"))
	if len(message) > redisCLIErrorMessageMax {
		message = strings.ToValidUTF8(message[:redisCLIErrorMessageMax], "")
	}
	if message == "" {
		return "the cache answered with an error"
	}
	return message
}
