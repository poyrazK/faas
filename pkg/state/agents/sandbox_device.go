package agents

import (
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
)

// SessionDevice is the device a browser session's pages render as
// (ADR-20261205144118 §1), a preset already resolved. Device is the
// preset's name, for display; an empty value and a nil Viewport are unset:
// the guest keeps 1280×800 desktop Chrome.
type SessionDevice struct {
	Device    string
	Viewport  *api.SandboxViewport
	UserAgent string
}

// IsZero reports whether nothing is set.
func (d SessionDevice) IsZero() bool { return d.Device == "" && d.Viewport == nil && d.UserAgent == "" }

func deviceFromRow(device string, w, h pgtype.Int4, scale pgtype.Float8, mobile pgtype.Bool, ua string) SessionDevice {
	out := SessionDevice{Device: device, UserAgent: ua}
	if w.Valid && h.Valid && scale.Valid && mobile.Valid {
		out.Viewport = &api.SandboxViewport{Width: int(w.Int32), Height: int(h.Int32), Scale: scale.Float64, Mobile: mobile.Bool}
	}
	return out
}

// viewportParams is d's viewport as stored: all NULL when unset.
func (d SessionDevice) viewportParams() (w, h pgtype.Int4, scale pgtype.Float8, mobile pgtype.Bool) {
	v := d.Viewport
	if v == nil {
		return w, h, scale, mobile
	}
	return pgtype.Int4{Int32: int32(v.Width), Valid: true}, pgtype.Int4{Int32: int32(v.Height), Valid: true}, //nolint:gosec // G115: apid bounds both to 3840.
		pgtype.Float8{Float64: v.Scale, Valid: true}, pgtype.Bool{Bool: v.Mobile, Valid: true}
}
