package main

// egress_trust (ADR-20261208174206 §5): a session with brokered credentials
// trusts its own broker CA, so the agent egress gateway's proxy can
// terminate TLS for the credentials' hosts, and its commands see each
// credential's placeholder, never its value.

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	// sandboxEgressTrustDir holds the CA and its SPKI hash, which the
	// browser and the desktop's Chromium read.
	sandboxEgressTrustDir = "/etc/gregale"
	sandboxEgressCAFile   = "egress-ca.pem"
	sandboxEgressSPKIFile = "egress-ca.spki"
)

// sandboxEgressBundles are the system bundles the CA is appended to, when
// they exist: Debian/Ubuntu/Alpine, Fedora/RHEL, and Alpine's cert.pem.
var sandboxEgressBundles = []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/ssl/cert.pem"}

// egressTrust installs the CA and keeps the placeholders as the platform
// environment, beneath the session's own.
func (s *sandboxServer) egressTrust(req sandboxproto.Request) (any, error) {
	caPEM, spki, err := egressCA(req.EgressCA)
	if err != nil {
		return nil, sandboxError(sandboxproto.CodeInvalidRequest, "%v", err)
	}
	env, bundles, err := installEgressTrust(s.fsRoot, caPEM, spki, req.Env)
	if err != nil {
		return nil, sandboxError(sandboxproto.CodeInternal, "egress trust: %v", err)
	}
	if err := s.installDockerAuths(req.DockerAuths, caPEM); err != nil {
		return nil, sandboxError(sandboxproto.CodeInternal, "egress trust: docker registry logins: %v", err)
	}
	s.envMu.Lock()
	s.platformEnv = env
	s.envMu.Unlock()
	s.log.Info("sandbox: egress trust installed", "bundles", bundles, "placeholders", len(req.Env), "registry_logins", len(req.DockerAuths))
	return sandboxproto.EgressTrustResult{Bundles: bundles}, nil
}

// egressCA checks a broker's CA and returns it as canonical PEM, with its
// SPKI hash.
func egressCA(text string) (caPEM []byte, spki string, err error) {
	block, rest := pem.Decode([]byte(text))
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) > 0 {
		return nil, "", errors.New("egress_ca must be one PEM certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !cert.IsCA {
		return nil, "", errors.New("egress_ca is not a CA certificate")
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: block.Bytes}), base64.StdEncoding.EncodeToString(sum[:]), nil
}

// installEgressTrust writes the CA under root and appends it to the system
// bundles it finds there. It returns the placeholders with the variables that
// point programs at the CA, and the bundles it changed.
func installEgressTrust(root string, caPEM []byte, spki string, placeholders map[string]string) (env map[string]string, bundles []string, err error) {
	dir := filepath.Join(root, sandboxEgressTrustDir)
	//nolint:forbidigo // a fixed guest path guest-init owns
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, err
	}
	//nolint:forbidigo // a fixed guest path guest-init owns
	if err := os.WriteFile(filepath.Join(dir, sandboxEgressCAFile), caPEM, 0o644); err != nil {
		return nil, nil, err
	}
	//nolint:forbidigo // a fixed guest path guest-init owns
	if err := os.WriteFile(filepath.Join(dir, sandboxEgressSPKIFile), []byte(spki+"\n"), 0o644); err != nil {
		return nil, nil, err
	}
	bundles = []string{}
	done := map[string]bool{}
	for _, b := range sandboxEgressBundles {
		real, err := filepath.EvalSymlinks(filepath.Join(root, b))
		if err != nil || done[real] {
			continue
		}
		done[real] = true
		ok, err := appendOnce(real, caPEM)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", b, err)
		}
		if ok {
			bundles = append(bundles, b)
		}
	}
	env = maps.Clone(placeholders)
	if env == nil {
		env = map[string]string{}
	}
	env["NODE_EXTRA_CA_CERTS"] = filepath.Join(sandboxEgressTrustDir, sandboxEgressCAFile)
	if len(bundles) > 0 {
		for _, k := range []string{"SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE", "DENO_CERT"} {
			env[k] = bundles[0]
		}
	}
	return env, bundles, nil
}

// appendOnce appends pemBytes to a regular file that does not hold them
// yet; it reports whether the file holds them after.
func appendOnce(path string, pemBytes []byte) (bool, error) {
	//nolint:forbidigo // a system trust bundle in the guest
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() {
		return false, nil
	}
	//nolint:forbidigo // a system trust bundle in the guest
	cur, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Contains(cur, pemBytes) {
		return true, nil
	}
	//nolint:forbidigo // a system trust bundle in the guest
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	if len(cur) > 0 && cur[len(cur)-1] != '\n' {
		if _, err := f.Write([]byte("\n")); err != nil {
			return false, err
		}
	}
	if _, err := f.Write(pemBytes); err != nil {
		return false, err
	}
	return true, nil
}
