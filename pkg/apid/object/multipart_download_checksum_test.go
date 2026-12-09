package object

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

type downloadAttributesFunc func(context.Context, string, objectstorage.ObjectAttributesRequest) (objectstorage.ObjectAttributes, error)

func (f downloadAttributesFunc) GetObjectAttributes(ctx context.Context, bucket string, req objectstorage.ObjectAttributesRequest) (objectstorage.ObjectAttributes, error) {
	return f(ctx, bucket, req)
}

func TestMultipartDownloadChecksumUsesOneRevisionAcrossPages(t *testing.T) {
	hash := func(body string) string {
		value := sha256.Sum256([]byte(body))
		return base64.StdEncoding.EncodeToString(value[:])
	}
	policy := objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}
	first, second := objectchecksum.Part{Number: 1, Size: 2, Value: hash("ab")}, objectchecksum.Part{Number: 2, Size: 1, Value: hash("c")}
	proof, err := objectchecksum.Build(policy, []objectchecksum.Part{first, second})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*objectstorage.ObjectAttributes)
		want error
	}{
		{"complete", nil, nil},
		{"ETag changed", func(a *objectstorage.ObjectAttributes) { a.ETag = "new" }, objectstorage.ErrPreconditionFailed},
		{"version changed", func(a *objectstorage.ObjectAttributes) { a.ProviderVersionID = "replacement" }, objectstorage.ErrPreconditionFailed},
		{"checksum changed", func(a *objectstorage.ObjectAttributes) { a.Checksums.SHA256 = hash("other") + "-2" }, objectstorage.ErrPreconditionFailed},
		{"part skipped", func(a *objectstorage.ObjectAttributes) { a.Parts.Parts[0].Number++ }, objectstorage.ErrUnavailable},
		{"wrong part size", func(a *objectstorage.ObjectAttributes) { a.Parts.Parts[0].Size++ }, objectstorage.ErrUnavailable},
		{"wrong part checksum", func(a *objectstorage.ObjectAttributes) { a.Parts.Parts[0].Checksums.SHA256 = hash("wrong") }, objectstorage.ErrUnavailable},
		{"nonadvancing marker", func(a *objectstorage.ObjectAttributes) { a.Parts.Truncated = true; a.Parts.NextMarker = 1 }, objectstorage.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			size := int64(3)
			requests, admissions := 0, 0
			provider := downloadAttributesFunc(func(_ context.Context, bucket string, req objectstorage.ObjectAttributesRequest) (objectstorage.ObjectAttributes, error) {
				if admissions != requests+1 || bucket != "physical" || req.Key != "asset" || req.PartNumberMarker != int32(requests) ||
					(requests == 0 && req.ProviderVersionID != "" || requests > 0 && req.ProviderVersionID != "immutable") {
					t.Fatalf("unexpected attributes lookup: %#v, requests=%d admissions=%d", req, requests, admissions)
				}
				part := first
				if requests != 0 {
					part = second
				}
				attributes := objectstorage.ObjectAttributes{
					ETag: "selected", ProviderVersionID: "immutable", Size: &size,
					Checksums: &objectstorage.ObjectChecksums{Type: objectchecksum.Composite, SHA256: proof.Value},
					Parts: &objectstorage.ObjectAttributeParts{Count: 2, Marker: req.PartNumberMarker,
						Parts: []objectstorage.ObjectAttributePart{
							{Number: part.Number, Size: part.Size, Checksums: objectstorage.ObjectChecksums{SHA256: part.Value}},
						}},
				}
				if requests == 0 {
					attributes.Parts.Truncated, attributes.Parts.NextMarker = true, 1
				} else if tc.edit != nil {
					tc.edit(&attributes)
				}
				requests++
				return attributes, nil
			})
			req := objectstorage.SignRequest{Method: http.MethodGet, Key: "asset", ChecksumMode: "ENABLED", IfMatch: `"selected"`, VerifyMultipart: true}
			layout, err := readMultipartDownloadLayout(t.Context(), provider, "physical", req, "", func(context.Context) error {
				admissions++
				return nil
			})
			if !errors.Is(err, tc.want) || requests != 2 {
				t.Fatalf("manifest=%+v err=%v requests=%d", layout, err, requests)
			}
			if err == nil && (layout.manifest == nil || layout.manifest.ChecksumSHA256 != proof.Value || len(layout.manifest.Parts) != 2 || layout.manifest.Parts[1].ChecksumSHA256 != second.Value || layout.manifest.Parts[1].SizeBytes != second.Size) {
				t.Fatalf("incomplete manifest: %+v", layout)
			}
		})
	}
}

func TestMultipartDownloadResumeUsesPartBoundary(t *testing.T) {
	manifest := &api.ObjectMultipartDownloadChecksum{Parts: []api.ObjectMultipartDownloadPart{
		{PartNumber: 1, SizeBytes: 3},
		{PartNumber: 2, SizeBytes: 4},
		{PartNumber: 3, SizeBytes: 5},
	}}
	for _, tc := range []struct {
		name         string
		offset, size int64
		want         bool
	}{
		{"after first part", 3, 12, true},
		{"after second part", 7, 12, true},
		{"zero needs a full request", 0, 12, false},
		{"middle of part", 4, 12, false},
		{"past last part", 12, 12, false},
		{"changed size", 7, 13, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if validMultipartDownloadResume(manifest, api.ObjectDownloadResumeRange{Offset: tc.offset, SizeBytes: tc.size}) != tc.want {
				t.Fatal("unexpected authorization for resume", tc)
			}
		})
	}
	if validMultipartDownloadResume(nil, api.ObjectDownloadResumeRange{Offset: 3, SizeBytes: 12}) {
		t.Fatal("issued a range without a multipart manifest")
	}
}
