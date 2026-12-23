package sandboxes

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// SDKArchiveName is the signed release's support file that carries the
// sandbox SDK package files (make sandbox-sdk-pack): npm tarballs, Python
// wheels and SANDBOX_SDK_VERSION, flat. apid serves them to accounts the
// agents capability is on for while the packages are on no public registry
// (ADR-20261027090013 §12, amendment 2026-12-17).
const SDKArchiveName = "sandbox-sdk.tar"

// sdkVersionMember names the archive member that holds the beta version.
const sdkVersionMember = "SANDBOX_SDK_VERSION"

// sdkArchiveMaxBytes bounds a member; the packages are a few hundred KB.
const sdkArchiveMaxBytes = 64 << 20

// errNoSDKFiles is an archive without a version or without package files.
var errNoSDKFiles = errors.New("no SANDBOX_SDK_VERSION or no package files")

type sdkMember struct {
	name string
	size int64
	sum  string
}

// SDK lists the sandbox SDK package files this control plane serves.
func (h *Handler) SDK(w http.ResponseWriter, r *http.Request, _ state.Account) {
	version, members, err := readSDKArchive(h.SDKArchive)
	if err != nil {
		api.WriteProblem(w, sdkProblem(err))
		return
	}
	out := api.SandboxSDK{Version: version, Files: make([]api.SandboxSDKFile, 0, len(members))}
	for _, m := range members {
		out.Files = append(out.Files, api.SandboxSDKFile{Name: m.name, Kind: sdkKind(m.name), SizeBytes: m.size, SHA256: m.sum})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// SDKFile streams one sandbox SDK package file.
func (h *Handler) SDKFile(w http.ResponseWriter, r *http.Request, _ state.Account) {
	name := r.PathValue("file")
	if sdkKind(name) == "" {
		httpkit.NotFound(w, "no such sandbox SDK file")
		return
	}
	// The signed release's own support file beside apid, never a customer path.
	f, err := os.Open(h.SDKArchive) //nolint:forbidigo // release support file, not customer input
	if err != nil {
		api.WriteProblem(w, sdkProblem(err))
		return
	}
	defer func() { _ = f.Close() }()
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			httpkit.NotFound(w, "no such sandbox SDK file")
			return
		}
		if err != nil {
			api.WriteProblem(w, sdkProblem(err))
			return
		}
		if sdkMemberName(hdr) != name {
			continue
		}
		if hdr.Size > sdkArchiveMaxBytes {
			api.WriteProblem(w, sdkProblem(fmt.Errorf("member %s is %d bytes", name, hdr.Size)))
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(hdr.Size, 10))
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Cache-Control", "private, no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, io.LimitReader(tr, hdr.Size))
		return
	}
}

// readSDKArchive reads the archive's version and package files, hashing each.
func readSDKArchive(archive string) (string, []sdkMember, error) {
	if archive == "" {
		return "", nil, os.ErrNotExist
	}
	// The signed release's own support file beside apid, never a customer path.
	f, err := os.Open(archive) //nolint:forbidigo // release support file, not customer input
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = f.Close() }()
	var version string
	var members []sdkMember
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, fmt.Errorf("read %s: %w", archive, err)
		}
		name := sdkMemberName(hdr)
		if hdr.Size > sdkArchiveMaxBytes {
			return "", nil, fmt.Errorf("read %s: member %s is %d bytes", archive, name, hdr.Size)
		}
		switch {
		case name == sdkVersionMember:
			raw, err := io.ReadAll(io.LimitReader(tr, 64))
			if err != nil {
				return "", nil, fmt.Errorf("read %s: %w", archive, err)
			}
			version = strings.TrimSpace(string(raw))
		case sdkKind(name) != "":
			sum := sha256.New()
			if _, err := io.CopyN(sum, tr, hdr.Size); err != nil {
				return "", nil, fmt.Errorf("read %s: %w", archive, err)
			}
			members = append(members, sdkMember{name: name, size: hdr.Size, sum: hex.EncodeToString(sum.Sum(nil))})
		}
	}
	if version == "" || len(members) == 0 {
		return "", nil, fmt.Errorf("read %s: %w", archive, errNoSDKFiles)
	}
	return version, members, nil
}

// sdkMemberName is a regular member's flat name, "" for anything else.
func sdkMemberName(hdr *tar.Header) string {
	if hdr.Typeflag != tar.TypeReg {
		return ""
	}
	name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
	if strings.Contains(name, "/") {
		return ""
	}
	return name
}

// sdkKind is "npm" for a package tarball, "python" for a wheel, "" else.
func sdkKind(name string) string {
	if name == "" || strings.ContainsAny(name, `/\"`) || strings.HasPrefix(name, ".") {
		return ""
	}
	switch {
	case strings.HasSuffix(name, ".tgz"):
		return "npm"
	case strings.HasSuffix(name, ".whl"):
		return "python"
	}
	return ""
}

func sdkProblem(err error) *api.Problem {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errNoSDKFiles) {
		return api.ErrSandboxUnsupported("sdk", "this release of the platform carries no sandbox SDK files")
	}
	return api.ErrCapacity("could not read the sandbox SDK files")
}
