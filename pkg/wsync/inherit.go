package wsync

import (
	"net/http"
	"os"
	"strconv"
	"time"
)

// inheritMaxDepth bounds the walk up a tree of forks.
const inheritMaxDepth = 16

// Source is the session another one was started from, and when its workspace
// was taken, on this computer's clock.
type Source struct {
	ID string
	At time.Time
}

// InheritedFrom finds the record a session never synced here starts from
// (ADR-20261218140941 amendment 13): the nearest session above it that was
// synced here. up answers a session's source, and savedAt when that session's
// record was saved on this computer's clock (zero when the record does not
// say), or false when there is none.
//
// exact reports that the record was saved before the workspace was taken, so
// the new session holds everything the record says, or an edit of it. A later
// record may name versions the session never had: use InheritIndex.
func InheritedFrom(id string, up func(id string) (Source, bool), savedAt func(id string) (time.Time, bool)) (from string, exact, ok bool) {
	for range inheritMaxDepth {
		src, found := up(id)
		if !found || src.ID == "" {
			return "", false, false
		}
		if at, synced := savedAt(src.ID); synced {
			return src.ID, !at.IsZero() && !at.After(src.At), true
		}
		id = src.ID
	}
	return "", false, false
}

// InheritIndex is what a session may take from a record saved after its
// workspace was taken: the entries it holds as recorded. For any other path
// the session's version may be the older one, which a plan on the record
// would bring back here, so the path has no base.
func InheritIndex(base, remote Index) Index {
	out := Index{}
	for p, e := range base {
		if r, ok := remote[p]; ok && r.Version() == e.Version() {
			out[p] = e
		}
	}
	return out
}

// InheritDirs is InheritIndex for the recorded empty directories.
func InheritDirs(base []string, remote Dirs) []string {
	var out []string
	for _, d := range base {
		if _, ok := remote[d]; ok {
			out = append(out, d)
		}
	}
	return out
}

// ClockOffset is how far a server's clock is ahead of this one, from an
// answer's Date header and when its request was sent and answered: zero when
// the header, which counts whole seconds, does not contradict this clock.
func ClockOffset(sent, received time.Time, date string) time.Duration {
	at, err := http.ParseTime(date)
	if err != nil {
		return 0
	}
	if ahead := at.Sub(received); ahead > 0 {
		return ahead
	}
	return min(0, at.Add(time.Second).Sub(sent))
}

// DirID identifies the directory open as root wherever it is moved on its
// file system, or is "" where the platform does not say.
func DirID(root *os.Root) string {
	info, err := root.Stat(".")
	if err != nil {
		return ""
	}
	if ino := statKey(".", info).Ino; ino != 0 {
		return strconv.FormatUint(ino, 10)
	}
	return ""
}

// MovedBase is what a directory may take from the record of one that is gone
// and had its DirID. A file system may give a new directory the ID of a
// deleted one, so the record holds only when most of its files are here as
// recorded, and a file missing here has no base: the sync brings it back
// rather than deleting it on the other side.
func MovedBase(base, local Index) (Index, bool) {
	out, same := Index{}, 0
	for p, e := range base {
		if l, ok := local[p]; ok {
			out[p] = e
			if l.Version() == e.Version() {
				same++
			}
		}
	}
	return out, len(base) > 0 && 2*same > len(base)
}
