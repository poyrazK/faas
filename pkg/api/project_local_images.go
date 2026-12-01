package api

// project_local_images.go is the client side of Compose local images
// (ADR-20261130140000): `gregale deploy --local-images` names the services it
// supplies as local images on the scan, uploads each image to a session
// staged for the project, and names each upload on the apply.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
)

// PlanImageSourceLocalUpload marks a plan workload whose image the CLI
// uploads from local Docker instead of Gregale building or pulling it.
const PlanImageSourceLocalUpload = "local_upload"

// ProjectLocalImagesField is the multipart field that carries the
// local-image services on a project scan and apply.
const ProjectLocalImagesField = "local_images"

// MaxProjectLocalImages bounds how many services one deploy may supply as
// local images.
const MaxProjectLocalImages = 32

type projectLocalImagesContextKey struct{}

// ContextWithProjectLocalImages makes the next project scan or apply send
// local_images: each workload name maps to its staged upload ID. A scan sends
// empty IDs, because nothing is uploaded until the plan confirms the server
// supports local images; the apply sends the IDs.
func ContextWithProjectLocalImages(ctx context.Context, uploads map[string]string) context.Context {
	if len(uploads) == 0 {
		return ctx
	}
	clone := make(map[string]string, len(uploads))
	for name, id := range uploads {
		clone[name] = id
	}
	return context.WithValue(ctx, projectLocalImagesContextKey{}, clone)
}

func writeProjectLocalImages(ctx context.Context, w *multipart.Writer) error {
	uploads, _ := ctx.Value(projectLocalImagesContextKey{}).(map[string]string)
	if len(uploads) == 0 {
		return nil
	}
	raw, err := json.Marshal(uploads)
	if err != nil {
		return err
	}
	return w.WriteField(ProjectLocalImagesField, string(raw))
}

// ProjectImageUploadRequest opens an upload session staged for one service
// of a project. The project apply commits it.
type ProjectImageUploadRequest struct {
	ProjectSlug string `json:"project_slug"`
	Workload    string `json:"workload"`
	TotalSize   int64  `json:"total_size"`
	Sha256Hex   string `json:"sha256_hex,omitempty"`
	// ImageName is the local repository tag, informational only.
	ImageName string `json:"image_name,omitempty"`
	// ReuseImageBase marks a thin archive that leaves out layers of the
	// service app's image base (GET /v1/apps/{app}/image-base); the apply
	// rebuilds the full archive from it.
	ReuseImageBase bool `json:"reuse_image_base,omitempty"`
}

const projectImageUploadsPath = "/v1/projects/image-uploads"

// ErrProjectImageUploadsUnsupported means the API server has no staged
// project image uploads.
var ErrProjectImageUploadsUnsupported = errors.New("api: this Gregale server does not support Compose local images yet")

// StartProjectImageUpload opens a staged project image upload session.
func (c *Client) StartProjectImageUpload(ctx context.Context, req ProjectImageUploadRequest) (ResumableUploadSession, error) {
	path, err := c.projectRoute(projectImageUploadsPath)
	if err != nil {
		return ResumableUploadSession{}, err
	}
	var out resumableUploadStartResponse
	if _, _, err := c.doResumableUpload(ctx, http.MethodPost, path, req, "application/json", nil, &out, true); err != nil {
		if errors.Is(err, ErrResumableUploadUnsupported) {
			return ResumableUploadSession{}, ErrProjectImageUploadsUnsupported
		}
		return ResumableUploadSession{}, err
	}
	return ResumableUploadSession{
		UploadID: out.UploadID, ChunkSize: out.ChunkSize, TotalSize: out.TotalSize, ExpiresAt: out.ExpiresAt,
	}, nil
}

func (c *Client) projectImageUploadPath(uploadID string) (string, error) {
	return c.projectRoute(projectImageUploadsPath + "?upload_id=" + url.QueryEscape(uploadID))
}

// GetProjectImageUpload reads a staged project image upload's offset and state.
func (c *Client) GetProjectImageUpload(ctx context.Context, uploadID string) (UploadSessionResponse, error) {
	var out UploadSessionResponse
	path, err := c.projectImageUploadPath(uploadID)
	if err != nil {
		return out, err
	}
	_, _, err = c.doResumableUpload(ctx, http.MethodGet, path, nil, "", nil, &out, false)
	return out, err
}

// AppendProjectImageUpload appends one chunk at offset and returns the new
// server offset.
func (c *Client) AppendProjectImageUpload(ctx context.Context, uploadID string, offset int64, chunk []byte) (int64, error) {
	path, err := c.projectImageUploadPath(uploadID)
	if err != nil {
		return 0, err
	}
	headers := make(http.Header)
	headers.Set("Upload-Offset", strconv.FormatInt(offset, 10))
	respHeaders, _, err := c.doResumableUpload(ctx, http.MethodPatch, path, bytes.NewReader(chunk),
		"application/offset+octet-stream", headers, nil, false)
	if err != nil {
		return 0, err
	}
	next, err := strconv.ParseInt(respHeaders.Get("Upload-Offset"), 10, 64)
	if err != nil || next != offset+int64(len(chunk)) {
		return 0, fmt.Errorf("api: staged image upload did not advance to %d", offset+int64(len(chunk)))
	}
	return next, nil
}

// CancelProjectImageUpload cancels a staged project image upload.
func (c *Client) CancelProjectImageUpload(ctx context.Context, uploadID string) error {
	path, err := c.projectImageUploadPath(uploadID)
	if err != nil {
		return err
	}
	_, _, err = c.doResumableUpload(ctx, http.MethodDelete, path, nil, "", nil, nil, false)
	return err
}
