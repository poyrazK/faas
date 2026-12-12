package api

// AppLayerBreakdown explains an app_layer_too_large refusal: how much the
// layer needs, what takes the room, and the smallest plan it fits
// (ADR-20261130120000). It travels from the layer build to the deployment's
// failure copy (whycopy's observed value); it is not a wire type.
type AppLayerBreakdown struct {
	// Plan and CapMB are the plan that refused the layer and its app
	// filesystem capacity.
	Plan  Plan
	CapMB int
	// RequiredMB is the filesystem size the layer needs, overhead included.
	RequiredMB int
	// Ceiling: the plan's full-rootfs ceiling on file bytes
	// (MaxFullRootfsLayerBytes) refused the image, not its filesystem.
	// CapMB is then that ceiling and RequiredMB the image's file bytes.
	Ceiling bool
	// FullRootfs: the layer is a whole image not built on Gregale's
	// runtime base (a Dockerfile's or registry image's own base), so the
	// base image's files count toward the cap too.
	FullRootfs bool
	// Parts are the largest parts of the layer, largest first.
	Parts []AppLayerPart
	// FitsPlan is the smallest plan whose app filesystem holds the layer,
	// or "" when none does. FitsCapMB is its capacity.
	FitsPlan  Plan
	FitsCapMB int
}

// AppLayerPart is one part of an app layer: a dependency (`@prisma/client`,
// `numpy`) or a top-level directory (`app/.next`), with its files' bytes.
type AppLayerPart struct {
	Name  string
	Bytes int64
}

// SmallestPlanForAppLayer returns the first plan, in Plans order, whose app
// filesystem holds a layer that needs requiredMB. A full-rootfs layer must
// also keep its contentBytes within MaxFullRootfsLayerBytes. ok is false
// when no plan holds it.
func SmallestPlanForAppLayer(requiredMB int, contentBytes int64, fullRootfs bool) (plan Plan, capMB int, ok bool) {
	for _, p := range Plans {
		l, known := LimitsFor(p)
		if !known || l.EphemeralDiskMaxMB() < requiredMB {
			continue
		}
		if max, capped := MaxFullRootfsLayerBytes[p]; fullRootfs && capped && max > 0 && contentBytes > max {
			continue
		}
		return p, l.EphemeralDiskMaxMB(), true
	}
	return "", 0, false
}
