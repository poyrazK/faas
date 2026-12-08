// adr: 20261027090013 §6
package api

import "testing"

func TestSandboxRegistryHostMatchesDomainsAndSubdomainsOnly(t *testing.T) {
	for name, want := range map[string]bool{
		"registry.npmjs.org": true, "registry.npmjs.org.": true, "PyPI.org": true, "github.com": true,
		"codeload.github.com": true, "raw.githubusercontent.com": true, "static.crates.io": true,
		"dl-cdn.alpinelinux.org": true, "deb.debian.org": true,
		// Container registries (ADR-20261207161113 §5).
		"registry-1.docker.io": true, "auth.docker.io": true, "production.cloudflare.docker.com": true,
		"docker-images-prod.s3.dualstack.us-east-1.amazonaws.com": true, "ghcr.io": true,
		"cdn01.quay.io": true, "us-docker.pkg.dev": true, "mirror.gcr.io": true,
		"eastus.data.mcr.microsoft.com": true, "public.ecr.aws": true, "d2glxqk2uabbnd.cloudfront.net": true,
		"s3.amazonaws.com": false, "evil.s3.dualstack.us-east-1.amazonaws.com": false, "cloudfront.net": false,
		"other.cloudfront.net": false, "microsoft.com": false, "ecr.aws": false,
		// Exact hosts: anyone can name a bucket "<x>.docker-images-prod" or
		// a subdomain under the distribution's shared parent.
		"exfil.docker-images-prod.s3.dualstack.us-east-1.amazonaws.com": false,
		"x.d2glxqk2uabbnd.cloudfront.net":                               false,
		"":                                                              false, "example.com": false, "evilgithub.com": false, "github.com.evil.net": false,
		"debian.org": false, "ubuntu.com": false, "golang.org": false, "svc.gregale": false,
	} {
		if got := SandboxRegistryHost(name); got != want {
			t.Errorf("SandboxRegistryHost(%q) = %v, want %v", name, got, want)
		}
	}
}
