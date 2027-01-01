package vmmdgrpc

import (
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// claimVolumes has the node promise a session its workspace volume of gb and
// its named volumes at full size (ADR-20261230101742). release gives them
// back.
func (s *Server) claimVolumes(accountID, sandboxID string, gb int, named []*vmmdpb.RunSandboxNamedVolume) (release func(), err error) {
	if s.sandboxVolumes == nil {
		// Preparing them says that this vmmd keeps none.
		return func() {}, nil
	}
	release, err = s.sandboxVolumes.Claim(sessionVolumeClaims(accountID, sandboxID, gb, named))
	if err != nil {
		s.log.Warn("sandbox: no disk for the session's volumes", "sandbox_id", sandboxID, "err", err)
	}
	return release, err
}

// sessionVolumeClaims names the files a session's volumes are on this node.
func sessionVolumeClaims(accountID, sandboxID string, gb int, named []*vmmdpb.RunSandboxNamedVolume) []fcvm.SandboxVolumeClaim {
	claims := make([]fcvm.SandboxVolumeClaim, 0, len(named)+1)
	if gb > 0 {
		claims = append(claims, fcvm.SandboxVolumeClaim{AccountID: accountID, Key: sandboxID, SizeGB: gb})
	}
	for _, v := range named {
		key := v.GetVolumeId()
		if v.GetMode() == "ro" {
			key = namedVolumeReadKey(v)
		}
		claims = append(claims, fcvm.SandboxVolumeClaim{AccountID: accountID, Key: key, SizeGB: int(v.GetSizeGb())})
	}
	return claims
}

// claimAdoptedVolumes counts the volumes an adopted session's VM has open.
func (s *Server) claimAdoptedVolumes(wake fcvm.SandboxWakeRequest) (release func()) {
	if s.sandboxVolumes == nil {
		return func() {}
	}
	var paths []string
	if wake.Volume != "" {
		paths = append(paths, wake.Volume)
	}
	for _, v := range wake.NamedVolumes {
		paths = append(paths, v.Path)
	}
	return s.sandboxVolumes.ClaimRunning(paths)
}

// namedVolumeReadKey names the file of the version a reader attaches.
func namedVolumeReadKey(v *vmmdpb.RunSandboxNamedVolume) string {
	if v.GetVersionId() == "" {
		return namedVolumeReadPrefix + "empty-" + v.GetVolumeId()
	}
	return namedVolumeReadPrefix + v.GetVersionId()
}
