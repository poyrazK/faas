package agentproxy

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
)

// NewSessionCA makes a session's broker CA (ADR-20261208174206 §5): ECDSA
// P-256, name-constrained to the credential hosts (a *. host permits its
// parent's subtree), valid from an hour before now for validity. It returns
// the certificate and the PKCS#8 key, both PEM.
func NewSessionCA(credentialSet string, hosts []string, now time.Time, validity time.Duration) (certPEM, keyPEM string, err error) {
	if credentialSet == "" || len(hosts) == 0 || validity <= 0 {
		return "", "", errors.New("agentproxy: a session CA needs a session, hosts and a validity")
	}
	var permitted []string
	for _, h := range hosts {
		if !ValidBrokerHost(h) {
			return "", "", fmt.Errorf("agentproxy: bad credential host %q", h)
		}
		d := strings.TrimPrefix(h, "*.")
		if !slices.Contains(permitted, d) {
			permitted = append(permitted, d)
		}
	}
	slices.Sort(permitted)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return "", "", err
	}
	tmpl := &x509.Certificate{
		SerialNumber:                serial,
		Subject:                     pkix.Name{CommonName: "Gregale sandbox egress " + credentialSet, Organization: []string{"Gregale"}},
		NotBefore:                   now.Add(-time.Hour),
		NotAfter:                    now.Add(validity),
		IsCA:                        true,
		BasicConstraintsValid:       true,
		MaxPathLenZero:              true,
		KeyUsage:                    x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         permitted,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk})), nil
}

// CASPKIHash is the base64 SHA-256 of a PEM certificate's public key, the
// form Chromium's --ignore-certificate-errors-spki-list takes
// (ADR-20261208174206 §5).
func CASPKIHash(certPEM string) (string, error) {
	b, _ := pem.Decode([]byte(certPEM))
	if b == nil || b.Type != "CERTIFICATE" {
		return "", errors.New("agentproxy: not a PEM certificate")
	}
	cert, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return base64.StdEncoding.EncodeToString(sum[:]), nil
}
