package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	signedSnapshotFormat = "gregale-s3-snapshot-ed25519-v1"
	maxSnapshotKeyBytes  = 16 << 10
)

type signedSnapshotManifest struct {
	Format    string          `json:"format"`
	Manifest  json.RawMessage `json:"manifest"`
	Signature []byte          `json:"signature"`
}

func readSnapshotKey(path, blockType string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, maxSnapshotKeyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxSnapshotKeyBytes {
		return nil, errors.New("snapshot key file exceeds the size limit")
	}
	key, rest := pem.Decode(body)
	if key == nil || key.Type != blockType || len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("expected a single PEM %s block", blockType)
	}
	return key.Bytes, nil
}

func readSnapshotSigningKey(path string) (ed25519.PrivateKey, error) {
	der, err := readSnapshotKey(path, "PRIVATE KEY")
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("parse PKCS#8 snapshot signing key: %w", err)
	}
	signer, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("snapshot signing key must use Ed25519")
	}
	return signer, nil
}

func readSnapshotPublicKey(path string) (ed25519.PublicKey, error) {
	der, err := readSnapshotKey(path, "PUBLIC KEY")
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("parse PKIX snapshot verification key: %w", err)
	}
	trustedKey, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("snapshot verification key must use Ed25519")
	}
	return trustedKey, nil
}

func encodeSnapshotManifest(manifest snapshotManifest, signer ed25519.PrivateKey) ([]byte, error) {
	body, err := json.Marshal(manifest)
	if err != nil || signer == nil {
		return body, err
	}
	// The compact JSON payload is embedded as-is and verified before decoding.
	return json.Marshal(signedSnapshotManifest{
		Format: signedSnapshotFormat, Manifest: body, Signature: ed25519.Sign(signer, body),
	})
}

func decodeSnapshotManifest(body []byte, trustedKey ed25519.PublicKey) (snapshotManifest, error) {
	var manifest snapshotManifest
	var signed signedSnapshotManifest
	if err := json.Unmarshal(body, &signed); err != nil {
		return manifest, err
	}
	if signed.Format != "" || signed.Manifest != nil || signed.Signature != nil {
		if signed.Format != signedSnapshotFormat || len(signed.Manifest) == 0 || len(signed.Signature) != ed25519.SignatureSize {
			return manifest, errors.New("invalid signed snapshot manifest format or signature")
		}
		if trustedKey != nil && !ed25519.Verify(trustedKey, signed.Manifest, signed.Signature) {
			return manifest, errors.New("snapshot manifest signature verification failed")
		}
		body = signed.Manifest
	} else if trustedKey != nil {
		return manifest, errors.New("snapshot manifest signature is required")
	}
	err := json.Unmarshal(body, &manifest)
	return manifest, err
}
