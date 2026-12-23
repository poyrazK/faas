package main

import (
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxRegistryCredentialsFlag parses --registry-credentials
// PROJECT=REGISTRY[,REGISTRY] (ADR-20261207161113 §12): the project whose
// stored registry credentials a Docker session pulls with. A registry may
// keep the https:// that gregale registry set takes.
func sandboxRegistryCredentialsFlag(raw string) (*api.SandboxRegistryCredentials, error) {
	if raw == "" {
		return nil, nil
	}
	project, list, ok := strings.Cut(raw, "=")
	project = strings.TrimSpace(project)
	if !ok || project == "" || strings.TrimSpace(list) == "" {
		return nil, fmt.Errorf("--registry-credentials takes PROJECT=REGISTRY[,REGISTRY], such as shop=ghcr.io,docker.io")
	}
	out := &api.SandboxRegistryCredentials{Project: project}
	for _, r := range strings.Split(list, ",") {
		r = strings.TrimSpace(r)
		if len(r) >= len("https://") && strings.EqualFold(r[:len("https://")], "https://") {
			r = r[len("https://"):]
		}
		r = strings.ToLower(strings.TrimRight(r, "/"))
		if r == "" {
			return nil, fmt.Errorf("--registry-credentials %q names an empty registry", raw)
		}
		out.Registries = append(out.Registries, r)
	}
	return out, nil
}
