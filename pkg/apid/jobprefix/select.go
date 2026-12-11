package jobprefix

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// Object is one current object a Source lists.
type Object struct {
	Key          string
	VersionID    string // set on a versioned bucket
	ETag         string
	Size         int64
	LastModified time.Time
}

// Page is one page of a listing.
type Page struct {
	Objects []Object
	// Next continues the listing; empty on the last page.
	Next string
}

// Source lists a bucket's current objects under a prefix, in key order.
type Source interface {
	List(ctx context.Context, prefix, cursor string) (Page, error)
}

// TooLargeError reports a selection over the plan's object cap.
type TooLargeError struct{ Limit, Observed int }

func (e TooLargeError) Error() string {
	return fmt.Sprintf("the prefix selects more than %d objects (the plan's limit); narrow it with include, size or modified_after", e.Limit)
}

// TooManyTasksError reports a selection whose tasks exceed the plan's cap.
type TooManyTasksError struct{ Limit, Observed, PerTaskNeeded int }

func (e TooManyTasksError) Error() string {
	return fmt.Sprintf("%d tasks exceed the plan's %d tasks per run; set per_task to at least %d", e.Observed, e.Limit, e.PerTaskNeeded)
}

// ErrCancelled stops a listing whose run was cancelled.
var ErrCancelled = errors.New("listing cancelled")

// ScanLimitError reports a prefix that holds more objects than a listing
// reads, before any filter.
type ScanLimitError struct{ Limit int }

func (e ScanLimitError) Error() string {
	return fmt.Sprintf("the prefix holds more than %d objects to scan; use a narrower prefix", e.Limit)
}

// Limits caps one listing.
type Limits struct {
	MaxObjects int
	MaxTasks   int
	// MaxListed bounds how many objects a listing reads before it gives up,
	// so a huge prefix with a narrow filter cannot list forever.
	MaxListed int
}

// Selection is a listing's outcome.
type Selection struct {
	Objects         []state.JobRunObject
	Listed          int
	SkippedExisting int
	Tasks           int
}

// Select lists spec's prefix from src, filters it, removes objects whose
// output exists (listing the template's literal prefix once) and assigns
// tasks. since is the incremental checkpoint (zero for none). alive is
// called between pages and stops the listing when it returns false.
func Select(ctx context.Context, src Source, spec state.JobPrefixSpec, since time.Time, limits Limits, alive func(context.Context) bool) (Selection, error) {
	globs := make([]Glob, 0, len(spec.Include))
	for _, g := range spec.Include {
		compiled, err := CompileGlob(g)
		if err != nil {
			return Selection{}, err
		}
		globs = append(globs, compiled)
	}
	var template *Template
	if spec.SkipIfExists != "" {
		t, err := ParseTemplate(spec.SkipIfExists)
		if err != nil {
			return Selection{}, err
		}
		template = &t
	}
	var sel Selection
	// Outputs are listed first, so inputs are filtered as they stream and
	// the selection never holds more than the cap.
	existing := map[string]bool{}
	if template != nil {
		err := each(ctx, src, template.LiteralPrefix(), limits.MaxListed, alive, func(o Object) error {
			existing[o.Key] = true
			return nil
		})
		if err != nil {
			return Selection{}, err
		}
	}
	var picked []Object
	err := each(ctx, src, spec.Prefix, limits.MaxListed, alive, func(o Object) error {
		sel.Listed++
		if !accept(spec, globs, since, o) {
			return nil
		}
		if template != nil && existing[template.Render(strings.TrimPrefix(o.Key, spec.Prefix))] {
			sel.SkippedExisting++
			return nil
		}
		picked = append(picked, o)
		if len(picked) > limits.MaxObjects {
			return TooLargeError{Limit: limits.MaxObjects, Observed: len(picked)}
		}
		return nil
	})
	if err != nil {
		return Selection{}, err
	}
	if len(picked) > limits.MaxObjects {
		return Selection{}, TooLargeError{Limit: limits.MaxObjects, Observed: len(picked)}
	}
	sort.Slice(picked, func(i, j int) bool { return picked[i].Key < picked[j].Key })
	perTask := max(spec.PerTask, 1)
	sel.Tasks = (len(picked) + perTask - 1) / perTask
	if sel.Tasks > limits.MaxTasks {
		return Selection{}, TooManyTasksError{Limit: limits.MaxTasks, Observed: sel.Tasks, PerTaskNeeded: (len(picked) + limits.MaxTasks - 1) / limits.MaxTasks}
	}
	sel.Objects = make([]state.JobRunObject, 0, len(picked))
	for i, o := range picked {
		modified := o.LastModified.UTC()
		sel.Objects = append(sel.Objects, state.JobRunObject{Ordinal: i, TaskIndex: i / perTask, Key: o.Key, VersionID: o.VersionID,
			Size: o.Size, ETag: o.ETag, LastModified: &modified})
	}
	return sel, nil
}

func accept(spec state.JobPrefixSpec, globs []Glob, since time.Time, o Object) bool {
	if !strings.HasPrefix(o.Key, spec.Prefix) || o.Key == spec.Prefix || strings.HasSuffix(o.Key, "/") && o.Size == 0 {
		return false // the prefix itself and folder markers are not inputs
	}
	if spec.OutputPrefix != "" && spec.SkipIfExists != "" && strings.HasPrefix(o.Key, spec.OutputPrefix) {
		return false // a run never takes its own outputs as inputs
	}
	if len(globs) > 0 {
		rel := strings.TrimPrefix(o.Key, spec.Prefix)
		matched := false
		for _, g := range globs {
			if g.Match(rel) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if spec.MinSize != nil && o.Size < *spec.MinSize || spec.MaxSize != nil && o.Size > *spec.MaxSize {
		return false
	}
	if spec.ModifiedAfter != nil && !o.LastModified.After(*spec.ModifiedAfter) {
		return false
	}
	if !since.IsZero() && o.LastModified.Before(since) {
		return false
	}
	return true
}

func each(ctx context.Context, src Source, prefix string, maxListed int, alive func(context.Context) bool, visit func(Object) error) error {
	cursor, listed := "", 0
	for {
		if alive != nil && !alive(ctx) {
			return ErrCancelled
		}
		page, err := src.List(ctx, prefix, cursor)
		if err != nil {
			return err
		}
		for _, o := range page.Objects {
			listed++
			if maxListed > 0 && listed > maxListed {
				return ScanLimitError{Limit: maxListed}
			}
			if err := visit(o); err != nil {
				return err
			}
		}
		if page.Next == "" || page.Next == cursor {
			return nil
		}
		cursor = page.Next
	}
}
