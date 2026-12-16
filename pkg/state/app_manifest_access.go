package state

import "errors"

// ErrAppManifestAccessChanged means the app's access no longer matches the
// state reviewed by the source deployment.
var ErrAppManifestAccessChanged = errors.New("app manifest access changed")

// AppManifestAccess is the subset of app access managed by gregale.yaml.
type AppManifestAccess struct {
	RequireAuthn   bool
	PublicAuthMode string
	DeclaredAccess string
}

func (a App) ManifestAccess() AppManifestAccess {
	return AppManifestAccess{a.RequireAuthn, a.PublicAuthMode, a.Manifest.DeclaredAccess}
}

// AppManifestAccessUpdate changes access only while the original settings
// still match, under the app configuration write lock.
type AppManifestAccessUpdate struct {
	Expected AppManifestAccess
	Desired  AppManifestAccess
}

func prepareAppManifestAccessUpdate(app App, p UpdateAppParams) (UpdateAppParams, error) {
	change := p.ManifestAccessUpdate
	if change == nil {
		return p, nil
	}
	current := app.ManifestAccess()
	if current != change.Expected {
		return p, ErrAppManifestAccessChanged
	}
	desired := change.Desired
	if desired.RequireAuthn != current.RequireAuthn {
		p.RequireAuthn, p.SetRequireAuthn = &desired.RequireAuthn, true
	}
	if desired.PublicAuthMode != current.PublicAuthMode {
		p.PublicAuth, p.SetPublicAuth = &AppPublicAuthUpdate{Mode: desired.PublicAuthMode}, true
	}
	if desired.DeclaredAccess != current.DeclaredAccess {
		manifest := app.Manifest
		manifest.DeclaredAccess = desired.DeclaredAccess
		p.Manifest = &manifest
	}
	p.ManifestAccessUpdate = nil
	return p, nil
}
