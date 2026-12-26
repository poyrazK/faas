package sandboxtransfer

// Comparing forks before one is chosen (ADR-20261218140941 amendment 19):
// what a transfer of each fork would bring to the session they came from, and
// which paths more than one of them changed. Nothing is changed anywhere.

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// compareAtOnce is how many forks are read at the same time.
const compareAtOnce = 4

// ForkChanges is what one fork changed, as a transfer would bring it.
type ForkChanges struct {
	SandboxID string `json:"sandbox_id"`
	// First is a fork with no known common state with the source: a file
	// that differs is then a conflict.
	First     bool       `json:"first,omitempty"`
	Changes   []Change   `json:"changes"`
	Conflicts []Conflict `json:"conflicts,omitempty"`
	// HeldDeletes are deletes a transfer needs allow-deletes for.
	HeldDeletes *wsync.BulkDelete `json:"held_deletes,omitempty"`
	// Bytes is the size of the files it would write.
	Bytes int64 `json:"bytes"`
	// Totals counts every entry of a list Capped cut.
	Totals map[string]int `json:"totals,omitempty"`
	// Err is why the fork could not be compared.
	Err error `json:"-"`
}

// Overlap is a path that several forks changed.
type Overlap struct {
	Path  string   `json:"path"`
	Forks []string `json:"forks"`
	// Same is true when they all hold the same version of it.
	Same bool `json:"same,omitempty"`
}

// Comparison is the forks' changes side by side, in the order asked.
type Comparison struct {
	Source   string         `json:"source"`
	Forks    []ForkChanges  `json:"forks"`
	Overlaps []Overlap      `json:"overlaps"`
	Totals   map[string]int `json:"totals,omitempty"`
}

// Compare reports what each fork changed since it and the source last had the
// same files. A fork that cannot be read has its Err set; the others answer.
func Compare(ctx context.Context, client *api.Client, source End, forks []End, maxEntries int) (Comparison, error) {
	seen := map[string]bool{source.SandboxID: true}
	for _, f := range forks {
		if seen[f.SandboxID] {
			return Comparison{}, refused("name each session once, and the source only first")
		}
		seen[f.SandboxID] = true
	}
	if len(forks) == 0 || len(forks) > api.SandboxCompareForksMax {
		return Comparison{}, refused("choose 1 to %d forks", api.SandboxCompareForksMax)
	}
	out := Comparison{Source: source.SandboxID, Forks: make([]ForkChanges, len(forks))}
	slots := make(chan struct{}, compareAtOnce)
	var wg sync.WaitGroup
	for i, fork := range forks {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			res, err := Run(ctx, client, Options{From: fork, To: source, DryRun: true, MaxEntries: maxEntries})
			out.Forks[i] = ForkChanges{SandboxID: fork.SandboxID, First: res.First, Changes: res.Changes, Conflicts: res.Conflicts,
				HeldDeletes: res.HeldDeletes, Bytes: res.Bytes, Err: err}
			if res.Changes == nil {
				out.Forks[i].Changes = []Change{}
			}
		})
	}
	wg.Wait()
	out.Overlaps = overlaps(out.Forks)
	return out, ctx.Err()
}

// overlaps are the files that more than one fork changed, by path.
func overlaps(forks []ForkChanges) []Overlap {
	type held struct {
		Overlap
		version string
	}
	paths := map[string]*held{}
	add := func(id, p, version string) {
		h, ok := paths[p]
		if !ok {
			h = &held{Overlap: Overlap{Path: p, Same: true}, version: version}
			paths[p] = h
		}
		h.Forks = append(h.Forks, id)
		h.Same = h.Same && h.version == version
	}
	for _, f := range forks {
		for _, c := range f.Changes {
			if c.Version != "" { // not an empty directory
				add(f.SandboxID, c.Path, c.Version)
			}
		}
		for _, c := range f.Conflicts {
			add(f.SandboxID, c.Path, c.From)
		}
	}
	out := []Overlap{}
	for _, h := range paths {
		if len(h.Forks) > 1 {
			out = append(out, h.Overlap)
		}
	}
	slices.SortFunc(out, func(a, b Overlap) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// Capped cuts each list of paths to n and counts what it had.
func (c Comparison) Capped(n int) Comparison {
	c.Forks = slices.Clone(c.Forks)
	for i := range c.Forks {
		f := &c.Forks[i]
		f.Totals = nil
		f.Changes = capList(&f.Totals, "changes", f.Changes, n)
		f.Conflicts = capList(&f.Totals, "conflicts", f.Conflicts, n)
		f.HeldDeletes = capHeld(&f.Totals, f.HeldDeletes, n)
	}
	c.Totals = nil
	c.Overlaps = capList(&c.Totals, "overlaps", c.Overlaps, n)
	return c
}

// LiveForks lists the running forks of a session, oldest first. Of the
// account's running sessions it looks at the newest 1,000.
func LiveForks(ctx context.Context, client *api.Client, source string) ([]string, error) {
	var forks []api.Sandbox
	for _, state := range []string{"ready", "frozen"} {
		before := ""
		for page := 0; page < 10; page++ {
			list, err := client.ListSandboxes(ctx, state, before, 100)
			if err != nil {
				return nil, err
			}
			for _, sb := range list.Items {
				if sb.ForkedFrom == source {
					forks = append(forks, sb)
				}
			}
			if before = list.NextBefore; before == "" {
				break
			}
		}
	}
	slices.SortFunc(forks, func(a, b api.Sandbox) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	var out []string
	for _, sb := range forks { // one that froze in between is listed twice
		if !slices.Contains(out, sb.ID) {
			out = append(out, sb.ID)
		}
	}
	return out, nil
}
