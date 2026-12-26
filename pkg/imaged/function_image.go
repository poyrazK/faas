package imaged

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	pathpkg "path"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/rootfs"
)

// errFunctionImageMissing fails a deploy whose build does not hold the image
// its function declares, rather than shipping the function without its
// packages (ADR-20261225170000).
var errFunctionImageMissing = errors.New("the build does not contain the function's image packages and commands; deploy the function again")

// splitFunctionImageLayers separates what the function's image added to the
// runtime base from the function's own layers above it. The builder's marker
// file is in the last layer of the image, however many layers its commands
// made. A build without the marker made no image.
func splitFunctionImageLayers(layers []io.ReadCloser, image *api.FunctionImage) (additions, own []io.ReadCloser, err error) {
	if image.IsZero() {
		return nil, layers, nil
	}
	for i, layer := range layers {
		found, err := layerHolds(layer, api.FunctionImageMarkerPath)
		if err != nil {
			return nil, nil, fmt.Errorf("read function image layer %d: %w", i, err)
		}
		if found {
			return layers[:i+1], layers[i+1:], rewindLayers(layers[:i+1])
		}
	}
	return nil, nil, errFunctionImageMissing
}

// layerHolds reports whether a compressed layer has a regular file at name.
func layerHolds(layer io.Reader, name string) (bool, error) {
	zr, err := rootfs.OpenCompressedLayer(layer)
	if err != nil {
		return false, err
	}
	defer func() { _ = zr.Close() }()
	for tr := tar.NewReader(zr); ; {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if hdr.Typeflag == tar.TypeReg && pathpkg.Clean(hdr.Name) == name {
			return true, nil
		}
	}
}

// rewindLayers makes layers that were read readable from the start again.
func rewindLayers(layers []io.ReadCloser) error {
	for i, layer := range layers {
		file, ok := layer.(io.Seeker)
		if !ok {
			return fmt.Errorf("function image layer %d cannot be read twice", i)
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("rewind function image layer %d: %w", i, err)
		}
	}
	return nil
}
