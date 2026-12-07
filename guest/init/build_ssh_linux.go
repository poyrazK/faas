package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// buildSSHKeyDir holds the private keys a Dockerfile build forwards through
// build.ssh (ADR-20261207173000). Like buildDockerConfigDir it is on the
// guest's RAM-backed /tmp, so a key never reaches the exported build drive,
// and BuildKit's SSH forwarding keeps it out of layers, history and cache.
const buildSSHKeyDir = "/tmp/gregale-build-ssh"

// buildSSHKeyPath is where the key of build.ssh entry i is written; buildArgv
// names it in --ssh.
func buildSSHKeyPath(i int) string {
	return filepath.Join(buildSSHKeyDir, strconv.Itoa(i))
}

// writeBuildSSHKeys writes each build.ssh key from the delivered secret
// values under dir, readable by root alone. A key that was not delivered, is
// not a PEM private key, or is protected by a passphrase fails the build with
// the id and secret name, never the key.
func writeBuildSSHKeys(keys []api.DockerfileBuildSSH, values map[string]string, dir string) error {
	if len(keys) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("stage build SSH keys: %w", err)
	}
	for i, key := range keys {
		value, ok := values[key.Secret]
		if !ok {
			return fmt.Errorf("build.ssh %s (app secret %s) was not delivered to the builder; set it with `gregale secrets set %s`", key.ID, key.Secret, key.Secret)
		}
		if problem := buildSSHKeyProblem(value); problem != "" {
			return fmt.Errorf("build.ssh %s (app secret %s) %s", key.ID, key.Secret, problem)
		}
		if !strings.HasSuffix(value, "\n") {
			value += "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)), []byte(value), 0o600); err != nil {
			return fmt.Errorf("stage build SSH key %s: %w", key.ID, err)
		}
	}
	return nil
}

// buildSSHKeyProblem says why value cannot be forwarded, or "" when it is an
// unencrypted PEM private key BuildKit can load.
func buildSSHKeyProblem(value string) string {
	block, _ := pem.Decode([]byte(strings.TrimSpace(value) + "\n"))
	if block == nil || !strings.HasSuffix(block.Type, "PRIVATE KEY") {
		return "is not a PEM private key; store the whole key file, from -----BEGIN to -----END"
	}
	if block.Type == "ENCRYPTED PRIVATE KEY" || strings.Contains(block.Headers["Proc-Type"], "ENCRYPTED") {
		return "is protected by a passphrase; use a key without one, such as a deploy key"
	}
	if block.Type == "OPENSSH PRIVATE KEY" {
		encrypted, err := openSSHKeyEncrypted(block.Bytes)
		if err != nil {
			return "is not a valid OpenSSH private key"
		}
		if encrypted {
			return "is protected by a passphrase; use a key without one, such as a deploy key"
		}
	}
	return ""
}

// openSSHKeyEncrypted reads the cipher name of an openssh-key-v1 key: "none"
// means the key needs no passphrase.
func openSSHKeyEncrypted(raw []byte) (bool, error) {
	const magic = "openssh-key-v1\x00"
	if !bytes.HasPrefix(raw, []byte(magic)) {
		// Some tools hand over the base64 body without decoding it.
		decoded, err := base64.StdEncoding.DecodeString(string(raw))
		if err != nil || !bytes.HasPrefix(decoded, []byte(magic)) {
			return false, errors.New("not an openssh-key-v1 key")
		}
		raw = decoded
	}
	rest := raw[len(magic):]
	if len(rest) < 4 {
		return false, errors.New("truncated key")
	}
	n := binary.BigEndian.Uint32(rest)
	if uint64(n) > uint64(len(rest)-4) {
		return false, errors.New("truncated key")
	}
	return string(rest[4:4+n]) != "none", nil
}
