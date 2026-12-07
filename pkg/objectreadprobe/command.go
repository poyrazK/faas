// Package objectreadprobe defines the reserved task for checking a restored S3 object.
package objectreadprobe

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"strings"
	"unicode/utf8"
)

const (
	// Use the listing canary marker with a different argument count. Older
	// guests reject it as an invalid canary even if dispatched over v1.
	Command        = "__gregale_object_storage_binding_probe_v1__"
	MaxBytes int64 = 64 << 10
)

type Spec struct {
	Prefix, Endpoint, Region, Bucket, Key, SHA256 string
}

func (s Spec) Args() []string {
	return []string{Command, s.Prefix, s.Endpoint, s.Region, s.Bucket, s.Key, s.SHA256}
}

// Fingerprint identifies the approved object and destination without exposing
// the key or endpoint in policy or inventory output.
func (s Spec) Fingerprint() string {
	fields := []string{s.Prefix, origin(s.Endpoint), s.Region, s.Bucket, s.Key, s.SHA256}
	sum := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(sum[:])
}

func IsCommand(args []string) bool {
	return len(args) > 2 && args[0] == Command
}

func Parse(args []string, shell bool) (Spec, bool) {
	if shell || len(args) != 7 || !IsCommand(args) {
		return Spec{}, false
	}
	spec := Spec{Prefix: args[1], Endpoint: args[2], Region: args[3], Bucket: args[4], Key: args[5], SHA256: args[6]}
	digest, err := base64.StdEncoding.DecodeString(spec.SHA256)
	if err != nil || len(digest) != sha256.Size || base64.StdEncoding.EncodeToString(digest) != spec.SHA256 ||
		!validComponent(spec.Region) || !validComponent(spec.Bucket) || origin(spec.Endpoint) == "" ||
		spec.Key == "" || len(spec.Key) > 1024 || !utf8.ValidString(spec.Key) || strings.ContainsRune(spec.Key, 0) {
		return Spec{}, false
	}
	for _, segment := range strings.Split(spec.Key, "/") {
		if segment == "." || segment == ".." {
			return Spec{}, false
		}
	}
	return spec, true
}

func (s Spec) MatchesDestination(endpoint, region, bucket string) bool {
	actual := origin(endpoint)
	return actual != "" && actual == origin(s.Endpoint) && region == s.Region && bucket == s.Bucket
}

func validComponent(value string) bool {
	if len(value) < 1 || len(value) > 255 {
		return false
	}
	return !strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.')
	})
}

func origin(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") ||
		len(endpoint) > 512 {
		return ""
	}
	return "https://" + strings.ToLower(u.Host)
}
