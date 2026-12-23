// Package agentinbox defines the wire IDs shared by RAP and the realtime store.
package agentinbox

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	ResultPrefix = "rap-tool-result-"
	SleepPrefix  = "agent-sleep-"
)

// ValidID reports whether id is a thread or message ID: 1 to max
// bytes of ASCII letters, digits, '.', '_', ':' and '-'.
func ValidID(id string, max int) bool {
	if id == "" || len(id) > max {
		return false
	}
	for _, c := range []byte(id) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == ':', c == '-':
		default:
			return false
		}
	}
	return true
}

// MessageID is prefix+id when that is a valid message ID, and otherwise
// prefix plus a digest of id, so any tool call ID maps to one message ID.
func MessageID(prefix, id string) string {
	if ValidID(prefix+id, api.AgentCallbackMessageIDMaxBytes) {
		return prefix + id
	}
	sum := sha256.Sum256([]byte(id))
	return prefix + "h" + hex.EncodeToString(sum[:16])
}

// Key makes a repeated post of one message land once in
// the thread; the realtime limit on keys is 128 bytes. Both IDs may carry
// ':', so the thread's ':' become '~', which no ID carries: the first ':'
// after the prefix then ends the thread, and thread "a:b" with message "c"
// never shares a key with thread "a" and message "b:c". A thread without
// ':' keeps the key it always had, so a retry across the upgrade lands once.
func Key(threadID, messageID string) string {
	return "callback:" + strings.ReplaceAll(threadID, ":", "~") + ":" + messageID
}

// ReplyKey is the key to reserve before accepting a parked call.
func ReplyKey(thread, call string) string {
	return Key(thread, MessageID(ResultPrefix, call))
}

// SplitReplyKey reads the stored key, independently of caller-provided metadata.
// A digest can also be a literal ID. Compare both forms with ReplyKey.
func SplitReplyKey(key string) (thread, suffix string, digest bool) {
	raw, ok := strings.CutPrefix(key, "callback:")
	if !ok {
		return "", "", false
	}
	lane, id, ok := strings.Cut(raw, ":")
	if !ok || lane == "" || !strings.HasPrefix(id, ResultPrefix) {
		return "", "", false
	}
	suffix = strings.TrimPrefix(id, ResultPrefix)
	return strings.ReplaceAll(lane, "~", ":"), suffix, len(suffix) == 33 && suffix[0] == 'h'
}

// SleepID identifies the persisted one-shot wake for an admitted call.
func SleepID(threadID, callID string) string {
	sum := sha256.Sum256([]byte(threadID + "\x00" + callID))
	return SleepPrefix + hex.EncodeToString(sum[:16])
}
