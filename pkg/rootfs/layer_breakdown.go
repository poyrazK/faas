package rootfs

import (
	"cmp"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// layerBreakdownParts is how many parts an app_layer_too_large refusal
// names. The CLI caps the explanation at 512 bytes.
const layerBreakdownParts = 5

// LayerTooLargeError is an app_layer_too_large refusal with the layer's
// breakdown (ADR-20261130120000). It unwraps to the *api.Problem, so
// api.AsProblem and every caller that branches on the code still see it.
type LayerTooLargeError struct {
	Problem   *api.Problem
	Breakdown api.AppLayerBreakdown
}

func (e *LayerTooLargeError) Error() string { return e.Problem.Error() }
func (e *LayerTooLargeError) Unwrap() error { return e.Problem }

// AppLayerBreakdownOf returns the breakdown an app_layer_too_large refusal
// carries, if any.
func AppLayerBreakdownOf(err error) (api.AppLayerBreakdown, bool) {
	var e *LayerTooLargeError
	if errors.As(err, &e) {
		return e.Breakdown, true
	}
	return api.AppLayerBreakdown{}, false
}

// withLayerBreakdown wraps a refusal of the staged tree at root with the
// tree's largest parts and the smallest plan that holds it. A tree that
// cannot be walked keeps the bare refusal: the breakdown only explains it.
func withLayerBreakdown(problem error, limits api.Limits, root string, requiredMB int, contentBytes int64, fullRootfs bool) error {
	p := api.AsProblem(problem)
	if p == nil || p.Code != api.CodeAppLayerTooBig {
		return problem
	}
	parts, err := LargestParts(root, layerBreakdownParts)
	if err != nil {
		return problem
	}
	b := api.AppLayerBreakdown{Plan: limits.Plan, CapMB: limits.EphemeralDiskMaxMB(), RequiredMB: requiredMB, FullRootfs: fullRootfs, Parts: parts}
	if plan, capMB, ok := api.SmallestPlanForAppLayer(requiredMB, contentBytes, fullRootfs); ok {
		b.FitsPlan, b.FitsCapMB = plan, capMB
	}
	return &LayerTooLargeError{Problem: p, Breakdown: b}
}

// withCeilingBreakdown is withLayerBreakdown for a full-rootfs image over
// its plan's ceiling on file bytes (api.MaxFullRootfsLayerBytes), which
// refuses an image whose filesystem would fit.
func withCeilingBreakdown(problem error, limits api.Limits, root string, requiredMB int, contentBytes, ceilingBytes int64) error {
	err := withLayerBreakdown(problem, limits, root, requiredMB, contentBytes, true)
	var e *LayerTooLargeError
	if errors.As(err, &e) {
		e.Breakdown.Ceiling = true
		e.Breakdown.CapMB = int(ceilingBytes / mib)
		e.Breakdown.RequiredMB = int((contentBytes + mib - 1) / mib)
	}
	return err
}

// LargestParts walks the staged tree at root and returns its n largest
// parts by the bytes of their regular files, largest first. A file belongs
// to the package after the last node_modules, site-packages or
// dist-packages directory in its path (`@prisma/engines`, `numpy`), else to
// its first two path components (`app/.next`, `usr/lib`).
func LargestParts(root string, n int) ([]api.AppLayerPart, error) {
	sizes := map[string]int64{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sizes[layerPartName(filepath.ToSlash(rel))] += info.Size()
		return nil
	})
	if err != nil {
		return nil, err
	}
	parts := make([]api.AppLayerPart, 0, len(sizes))
	for name, bytes := range sizes {
		parts = append(parts, api.AppLayerPart{Name: name, Bytes: bytes})
	}
	slices.SortFunc(parts, func(a, b api.AppLayerPart) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Name, b.Name))
	})
	if len(parts) > n {
		parts = parts[:n]
	}
	return parts, nil
}

// layerPartName names the part a file at rel, a slash-separated path in the
// staged tree, belongs to. Image paths may be any bytes; the name is valid
// UTF-8, since it ends up in a Postgres text column.
func layerPartName(rel string) string {
	return strings.ToValidUTF8(layerPartPath(rel), "?")
}

func layerPartPath(rel string) string {
	rel = strings.TrimPrefix(rel, "upper/")
	parts := strings.Split(rel, "/")
	dirs := parts[:len(parts)-1]
	for i := len(dirs) - 1; i >= 0; i-- {
		switch dirs[i] {
		case "node_modules":
			if i+1 >= len(dirs) {
				return strings.Join(dirs[:i+1], "/")
			}
			name := dirs[i+1]
			if strings.HasPrefix(name, "@") && i+2 < len(dirs) {
				name += "/" + dirs[i+2]
			}
			return name
		case "site-packages", "dist-packages":
			if i+1 >= len(dirs) {
				return strings.Join(dirs[:i+1], "/")
			}
			// numpy-2.1.0.dist-info and numpy.libs (its vendored shared
			// libraries) belong with numpy.
			name, _, _ := strings.Cut(dirs[i+1], "-")
			return strings.TrimSuffix(name, ".libs")
		}
	}
	if len(dirs) < 2 {
		return strings.Join(parts[:min(2, len(parts))], "/")
	}
	return dirs[0] + "/" + dirs[1]
}
