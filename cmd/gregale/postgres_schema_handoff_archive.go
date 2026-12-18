package main

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

var postgresSchemaHandoffArchiveDirs = []string{
	postgresSchemaHandoffApproved, postgresSchemaHandoffCandidate, postgresSchemaHandoffCandidate + "/" + postgresSchemaCandidateSnaps,
}

type postgresSchemaHandoffArchive struct {
	files       map[string]*zip.File
	receipt     postgresSchemaHandoffReceipt
	receiptBody []byte
}

func readPostgresSchemaHandoffArchive(contents *zip.Reader, expected string) (postgresSchemaHandoffArchive, error) {
	archive := postgresSchemaHandoffArchive{files: make(map[string]*zip.File)}
	if len(contents.File) > 2*api.MaxPromotionPostgresSchemaBaselines+3+len(postgresSchemaHandoffArchiveDirs) {
		return archive, invalidSchemaHandoffArtifact("The archive contains too many entries for a schema handoff.")
	}
	for _, file := range contents.File {
		if file.Mode().IsDir() && slices.Contains(postgresSchemaHandoffArchiveDirs, path.Dir(file.Name)) && file.Name == path.Dir(file.Name)+"/" {
			continue
		}
		if !file.Mode().IsRegular() || archive.files[file.Name] != nil {
			return archive, invalidSchemaHandoffArtifact("The archive contains an unexpected entry or a duplicate file.")
		}
		archive.files[file.Name] = file
	}
	body, err := readPostgresSchemaHandoffArchiveFile(archive.files[postgresSchemaHandoffReceiptFile], maxPostgresSchemaHandoffBytes)
	if err != nil {
		return archive, err
	}
	receipt, problem := decodePostgresSchemaHandoffReceipt(body, expected)
	if problem != nil {
		return archive, schemaHandoffArtifactProblem(http.StatusConflict, problem.code, problem.detail,
			"Retrieve the archive and checksum from the same trusted review job.")
	}
	archive.receipt, archive.receiptBody = receipt, body
	manifestName := path.Join(postgresSchemaHandoffCandidate, postgresSchemaCandidateManifest)
	manifestBody, err := archive.readEvidence(manifestName, api.MaxPromotionPostgresSchemaManifestBytes)
	if err != nil {
		return archive, err
	}
	manifest, err := decodePromotionPostgresSchemaManifest(string(manifestBody))
	if err != nil || manifest.Fingerprint() != receipt.CandidateManifestSHA256 || manifest.ProjectID != receipt.ProjectID ||
		manifest.EnvironmentID != receipt.EnvironmentID || !receipt.covers(*manifest) || len(archive.files) != len(receipt.Files)+1 {
		return archive, invalidSchemaHandoffArtifact("The archive manifest and evidence set do not match the handoff receipt.")
	}
	return archive, nil
}

func readPostgresSchemaHandoffArchiveFile(file *zip.File, limit int64) ([]byte, error) {
	if file == nil || file.UncompressedSize64 > uint64(limit) {
		return nil, invalidSchemaHandoffArtifact("The archive is missing a required file or contains an oversized file.")
	}
	reader, err := file.Open()
	if err != nil {
		return nil, invalidSchemaHandoffArtifact("A required archive file could not be opened.")
	}
	defer func() { _ = reader.Close() }()
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, invalidSchemaHandoffArtifact("A required archive file could not be read within its size limit.")
	}
	return body, nil
}

func (archive postgresSchemaHandoffArchive) readEvidence(name string, limit int64) ([]byte, error) {
	body, err := readPostgresSchemaHandoffArchiveFile(archive.files[name], limit)
	if err != nil {
		return nil, err
	}
	if postgresSchemaFileSHA256(body) != archive.receipt.Files[name] {
		return nil, schemaHandoffArtifactProblem(http.StatusConflict, "handoff_file_mismatch",
			"An archived evidence file differs from the pinned handoff receipt.", "Retrieve the exact handoff exported by the trusted review job.")
	}
	return body, nil
}

func publishPostgresSchemaHandoffArchive(ctx context.Context, output string, contents *zip.Reader, expected string) error {
	archive, err := readPostgresSchemaHandoffArchive(contents, expected)
	if err != nil {
		return err
	}
	err = publishPostgresSchemaBundle(ctx, output, func(dir *os.Root) ([]string, error) {
		return archive.write(ctx, dir)
	})
	var problem *api.APIError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &problem):
		return problem
	case errors.Is(err, os.ErrExist):
		return schemaHandoffArtifactProblem(http.StatusConflict, "handoff_directory_unavailable",
			"The selected output directory already exists.", "Choose a new output directory under a writable parent.")
	default:
		return schemaHandoffArtifactProblem(http.StatusServiceUnavailable, "handoff_artifact_write_failed",
			"Could not publish the private schema handoff directory.", "Check disk space, choose a writable destination, and retry retrieval.")
	}
}

func (archive postgresSchemaHandoffArchive) write(ctx context.Context, dir *os.Root) ([]string, error) {
	created := make([]string, 0, len(archive.files)+len(postgresSchemaHandoffArchiveDirs))
	for _, name := range postgresSchemaHandoffArchiveDirs {
		local := filepath.FromSlash(name)
		if err := dir.Mkdir(local, 0700); err != nil {
			return created, err
		}
		created = append(created, local)
	}
	// covers already restricted these names to the manifest, review, and exact snapshot paths.
	for name := range archive.receipt.Files {
		if err := ctx.Err(); err != nil {
			return created, err
		}
		limit := int64(maxPostgresSchemaBaselineBytes)
		switch name {
		case postgresSchemaHandoffCandidate + "/" + postgresSchemaCandidateManifest:
			limit = api.MaxPromotionPostgresSchemaManifestBytes
		case postgresSchemaHandoffCandidate + "/" + postgresSchemaCandidateReview:
			limit = maxPostgresSchemaReviewBytes
		}
		body, err := archive.readEvidence(name, limit)
		if err != nil {
			return created, err
		}
		local := filepath.FromSlash(name)
		if err := linkPrivateReceiptAt(dir, local, body); err != nil {
			return created, err
		}
		created = append(created, local)
	}
	for i := len(postgresSchemaHandoffArchiveDirs) - 1; i >= 0; i-- {
		child, err := dir.OpenRoot(filepath.FromSlash(postgresSchemaHandoffArchiveDirs[i]))
		if err != nil {
			return created, err
		}
		err = syncPrivateReceiptDirectory(child)
		_ = child.Close()
		if err != nil {
			return created, err
		}
	}
	if err := syncPrivateReceiptDirectory(dir); err != nil {
		return created, err
	}
	if err := ctx.Err(); err != nil {
		return created, err
	}
	if err := linkPrivateReceiptAt(dir, postgresSchemaHandoffReceiptFile, archive.receiptBody); err != nil {
		return created, err
	}
	return append(created, postgresSchemaHandoffReceiptFile), syncPrivateReceiptDirectory(dir)
}
