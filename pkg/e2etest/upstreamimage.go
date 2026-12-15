// upstreamimage.go — copies a real public image into the FakeRegistry and
// derives a customer image FROM it, for the shared upstream base acceptance
// (ADR-20261205152258). Pulls go through the Docker Hub mirror imaged uses.

package e2etest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/onebox-faas/faas/pkg/oci"
)

// UpstreamImageCopy is a real image's amd64 manifest, config and layers as
// the FakeRegistry serves them.
type UpstreamImageCopy struct {
	config []byte
	layers []blobEntry
	// DiffIDs is the copied image's chain.
	DiffIDs []string
}

// CopyUpstreamImage pulls ref's linux/amd64 image (manifest, raw config and
// every layer) from its registry through the given Docker Hub mirrors.
func CopyUpstreamImage(ctx context.Context, ref string, mirrors []string) (UpstreamImageCopy, error) {
	client := oci.NewRegistryClient(oci.WithHTTPClient(oci.NewEgressHTTPClient()), oci.WithDockerHubMirrors(mirrors, nil))
	manifest, err := client.PullManifest(ctx, ref)
	if err != nil {
		return UpstreamImageCopy{}, fmt.Errorf("e2etest: upstream manifest %s: %w", ref, err)
	}
	pull := func(digest string) ([]byte, error) {
		rc, err := client.PullBlob(ctx, ref, digest)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rc.Close() }()
		return io.ReadAll(rc)
	}
	config, err := pull(manifest.Config.Digest)
	if err != nil {
		return UpstreamImageCopy{}, fmt.Errorf("e2etest: upstream config %s: %w", ref, err)
	}
	var doc struct {
		RootFS struct {
			DiffIDs []string `json:"diff_ids"`
		} `json:"rootfs"`
	}
	if err := json.Unmarshal(config, &doc); err != nil {
		return UpstreamImageCopy{}, fmt.Errorf("e2etest: upstream config %s: %w", ref, err)
	}
	if len(doc.RootFS.DiffIDs) != len(manifest.Layers) {
		return UpstreamImageCopy{}, fmt.Errorf("e2etest: upstream config %s: %d diff_ids for %d layers", ref, len(doc.RootFS.DiffIDs), len(manifest.Layers))
	}
	out := UpstreamImageCopy{config: config, DiffIDs: doc.RootFS.DiffIDs}
	for _, layer := range manifest.Layers {
		blob, err := pull(layer.Digest)
		if err != nil {
			return UpstreamImageCopy{}, fmt.Errorf("e2etest: upstream layer %s: %w", layer.Digest, err)
		}
		out.layers = append(out.layers, blobEntry{digest: layer.Digest, bytes: blob})
	}
	return out, nil
}

// Image serves the copy unchanged (config bytes and layers as pulled).
func (u UpstreamImageCopy) Image() fakeImage {
	return assembleImage(u.config, u.layers)
}

// Derive returns a customer image FROM the copy: one more layer holding
// files, and cmd as its CMD. Everything else in the config is the upstream's.
func (u UpstreamImageCopy) Derive(files map[string]string, cmd []string) (fakeImage, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			return fakeImage{}, err
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			return fakeImage{}, err
		}
	}
	if err := tw.Close(); err != nil {
		return fakeImage{}, err
	}
	if err := zw.Close(); err != nil {
		return fakeImage{}, err
	}
	layer := buf.Bytes()
	var config map[string]any
	if err := json.Unmarshal(u.config, &config); err != nil {
		return fakeImage{}, err
	}
	rootfs, _ := config["rootfs"].(map[string]any)
	inner, _ := config["config"].(map[string]any)
	if rootfs == nil || inner == nil {
		return fakeImage{}, fmt.Errorf("e2etest: upstream config lacks rootfs or config")
	}
	diffIDs := append(append([]string(nil), u.DiffIDs...), fixtureLayerDiffID(layer))
	rootfs["diff_ids"] = diffIDs
	inner["Cmd"] = cmd
	delete(config, "history") // its entry count would no longer match
	configBytes, err := json.Marshal(config)
	if err != nil {
		return fakeImage{}, err
	}
	sum := sha256.Sum256(layer)
	layers := append(append([]blobEntry(nil), u.layers...), blobEntry{digest: "sha256:" + hex.EncodeToString(sum[:]), bytes: layer})
	return assembleImage(configBytes, layers), nil
}

func assembleImage(config []byte, layers []blobEntry) fakeImage {
	cfgSum := sha256.Sum256(config)
	cfgDigest := "sha256:" + hex.EncodeToString(cfgSum[:])
	descriptors := make([]map[string]any, 0, len(layers))
	for _, l := range layers {
		descriptors = append(descriptors, map[string]any{
			"mediaType": "application/vnd.oci.image.layer.v1.tar+gzip",
			"digest":    l.digest,
			"size":      len(l.bytes),
		})
	}
	manifest, _ := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.manifest.v1+json",
		"config":        map[string]any{"mediaType": "application/vnd.oci.image.config.v1+json", "digest": cfgDigest, "size": len(config)},
		"layers":        descriptors,
	})
	mSum := sha256.Sum256(manifest)
	return fakeImage{
		configDigest:   cfgDigest,
		configBytes:    config,
		layerBlobs:     layers,
		manifestDigest: "sha256:" + hex.EncodeToString(mSum[:]),
		manifestBytes:  manifest,
		manifestMT:     "application/vnd.oci.image.manifest.v1+json",
	}
}
