package guestdisk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
)

// adr: 20261228053000 amendment 1 — a volume's files are also deleted, moved
// and its directories made without mounting it.

var (
	// ErrMissing reports that nothing is at a path.
	ErrMissing = errors.New("no such file or directory")
	// ErrExists reports an entry where a new one was to go.
	ErrExists = errors.New("already exists")
	// ErrNotEmpty reports a directory that holds something.
	ErrNotEmpty = errors.New("directory is not empty")
	// ErrMoveDirectory reports a directory that would get another parent: its
	// ".." entry and both parents' link counts would have to change with it,
	// which debugfs cannot do.
	ErrMoveDirectory = errors.New("a directory cannot move to another parent")
	// ErrTree reports a directory whose contents cannot be removed in one go.
	ErrTree = errors.New("directory is too large to remove, or holds a path that cannot be written")
)

// Remove removes what is at p, a symlink itself and not its target. A
// directory that holds something needs recursive.
func (s *Session) Remove(ctx context.Context, p string, recursive bool) error {
	state, err := s.inspectPaths(ctx, p)
	if err != nil {
		return err
	}
	if err := present(state, p); err != nil {
		return err
	}
	if state[p].Kind == Directory && !recursive {
		held, err := s.List(ctx, []string{p}, maxRemoveTotals)
		if errors.Is(err, errListTooLong) || err == nil && len(held[p]) > 0 {
			return &PathError{Path: p, Err: ErrNotEmpty}
		}
		if err != nil {
			return err
		}
	}
	return s.RemoveAll(ctx, []string{p})
}

// Mkdir makes a directory at p, and its parents, with mode 0755 and the owner
// uid:gid. One that is there already stays as it is.
func (s *Session) Mkdir(ctx context.Context, p string, uid, gid int) error {
	state, err := s.inspectPaths(ctx, p)
	if err != nil {
		return err
	}
	var script bytes.Buffer
	comps := components(p)
	// The parents first: beneath a file p itself is only unreadable.
	made, err := planDirs(&script, state, comps[:len(comps)-1], uid, gid)
	if k := state[p].Kind; err == nil && (k == Regular || k == Symlink || k == Other) {
		err = ErrExists
	}
	if err != nil {
		return &PathError{Path: p, Err: err}
	}
	last, err := planDirs(&script, state, []string{p}, uid, gid)
	if err != nil {
		return &PathError{Path: p, Err: err}
	}
	made = append(made, last...)
	return s.applyDirs(ctx, &script, made)
}

// Move renames what is at from to to, making to's parents as Mkdir does.
// Nothing may be at to. A directory only gets another name in its parent.
func (s *Session) Move(ctx context.Context, from, to string, uid, gid int) error {
	state, err := s.inspectPaths(ctx, from, to)
	if err != nil {
		return err
	}
	if err := present(state, from); err != nil {
		return err
	}
	var script bytes.Buffer
	parents := components(to)
	made, err := planDirs(&script, state, parents[:len(parents)-1], uid, gid)
	if err != nil {
		return &PathError{Path: to, Err: err}
	}
	switch {
	case state[to].Kind == Unknown:
		return &PathError{Path: to, Err: ErrUnreadable}
	case state[to].Kind != Missing:
		return &PathError{Path: to, Err: ErrExists}
	case state[from].Kind == Directory && path.Dir(from) != path.Dir(to):
		return &PathError{Path: from, Err: ErrMoveDirectory}
	}
	if err := s.applyDirs(ctx, &script, made); err != nil {
		return err
	}
	// debugfs's ln and unlink change the names alone and no link count. The
	// old name goes once the new one is seen to be there.
	link := fmt.Sprintf("ln %s %s\n", from, to)
	err = s.applyName(ctx, link, to, state[from])
	if err != nil && strings.Contains(err.Error(), "No free space in the directory") {
		err = s.applyName(ctx, fmt.Sprintf("expand_dir %s\n%s", path.Dir(to), link), to, state[from])
	}
	if err != nil {
		return err
	}
	return s.applyName(ctx, fmt.Sprintf("unlink %s\n", from), from, Entry{Kind: Missing})
}

// inspectPaths looks at the paths and their parents.
func (s *Session) inspectPaths(ctx context.Context, paths ...string) (map[string]Entry, error) {
	var probe []string
	for _, p := range paths {
		if err := CheckPath(p); err != nil {
			return nil, &PathError{Path: p, Err: err}
		}
		probe = append(probe, components(p)...)
	}
	return s.Inspect(ctx, probe, nil)
}

// present checks that something is at p, reached through directories alone.
func present(state map[string]Entry, p string) error {
	comps := components(p)
	for i, c := range comps {
		switch k := state[c].Kind; {
		case k == Unknown:
			return &PathError{Path: p, Err: fmt.Errorf("%s: %w", c, ErrUnreadable)}
		case k == Missing, i < len(comps)-1 && k != Directory:
			return &PathError{Path: p, Err: ErrMissing}
		}
	}
	return nil
}

// planDirs writes the commands that make the missing ones of dirs, shallowest
// first, and returns those.
func planDirs(script *bytes.Buffer, state map[string]Entry, dirs []string, uid, gid int) (made []string, err error) {
	for _, dir := range dirs {
		switch e := state[dir]; e.Kind {
		case Directory:
		case Missing:
			fmt.Fprintf(script, "mkdir %s\nsif %s mode 040%o\nsif %s uid %d\nsif %s gid %d\n", dir, dir, newDirMode, dir, uid, dir, gid)
			state[dir] = Entry{Kind: Directory, Mode: newDirMode, UID: uid, GID: gid}
			made = append(made, dir)
		case Unknown:
			return nil, fmt.Errorf("%s: %w", dir, ErrUnreadable)
		default:
			return nil, fmt.Errorf("%s is a %s: %w", dir, e.Kind, ErrNotDirectory)
		}
	}
	return made, nil
}

// applyDirs runs planDirs's commands and checks what they made.
func (s *Session) applyDirs(ctx context.Context, script *bytes.Buffer, made []string) error {
	if len(made) == 0 {
		return nil
	}
	probes, err := s.newProbes(made, nil)
	if err != nil {
		return err
	}
	script.Write(probes.script)
	got, err := s.applyScript(ctx, script.Bytes(), probes, nil, nil)
	if err != nil {
		return err
	}
	return checkDirs(got, made)
}

func checkDirs(got map[string]Entry, made []string) error {
	for _, d := range made {
		if got[d].Kind != Directory {
			return &PathError{Path: d, Err: errors.New("directory was not created")}
		}
	}
	return nil
}

// applyName runs a command that changes one name and checks what p names then.
func (s *Session) applyName(ctx context.Context, command, p string, want Entry) error {
	probes, err := s.newProbes([]string{p}, nil)
	if err != nil {
		return err
	}
	got, err := s.applyScript(ctx, append([]byte(command), probes.script...), probes, map[string]bool{p: want.Kind == Missing}, nil)
	if err != nil {
		return err
	}
	if e := got[p]; e.Kind != want.Kind || e.Mode != want.Mode || e.UID != want.UID || e.GID != want.GID || e.Size != want.Size {
		return &PathError{Path: p, Err: fmt.Errorf("the change did not take effect (found %s)", e.Kind)}
	}
	return nil
}
