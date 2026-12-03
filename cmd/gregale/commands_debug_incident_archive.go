package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

const debugIncidentArchiveSchema = "gregale.debug.incident-archive/v1"
const debugIncidentTransferSchema = "gregale.debug.incident-transfer/v1"
const debugIncidentArchiveMaxContent = 64 << 20
const debugIncidentArchiveMaxFiles = 4096

// Account for base64 encoding and JSON metadata around the original bytes.
const debugIncidentArchiveMaxBytes = (debugIncidentArchiveMaxContent+2)/3*4 + debugIncidentArchiveMaxFiles*2048 + 4096

type debugIncidentArchive struct {
	SchemaVersion string                     `json:"schema_version"`
	Files         []debugIncidentArchiveFile `json:"files"`
}

type debugIncidentArchiveFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Data   []byte `json:"data"`
}

type debugIncidentTransfer struct {
	SchemaVersion string `json:"schema_version"`
	Action        string `json:"action"`
	Archive       string `json:"archive"`
	IncidentDir   string `json:"incident_dir"`
	App           string `json:"app"`
	Scope         string `json:"scope,omitempty"`
	FileCount     int    `json:"file_count"`
	debugIncidentReceiptStatus
}

func cmdDebugIncidentExport(args []string) int {
	fs := newFlagSet("debug incidents export", flag.ContinueOnError)
	selector := addDebugIncidentSelector(fs)
	output := fs.String("output", "", "write the incident archive to a new JSON file")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if err := selector.validate(fs); err != nil {
		return printErr("Invalid incident export options", err)
	}
	if *output == "" {
		return printErr("Invalid incident export options", errors.New("pass --output PATH"))
	}
	path, err := filepath.Abs(*output)
	if err != nil {
		return printErr("Could not resolve the archive path", err)
	}
	selected, err := selector.selectDirectory()
	if err != nil {
		return printErr("Could not select an incident directory", err)
	}
	dir, err := openDebugIncidentDirectory(selected.IncidentDir, false)
	if err != nil {
		return printErr("Could not open incident directory", err)
	}
	defer func() { _ = dir.root.Close() }()

	archive, err := dir.readIncidentArchive()
	if err != nil {
		return printErr("Could not export the incident", err)
	}
	report, err := archive.handoff()
	if err != nil {
		return printErr("Could not verify the incident archive", err)
	}
	incident := report.Incident
	if selector.latest && (incident.App != selected.App || incident.Scope != selected.Scope) {
		return printErr("Could not select the latest incident", errors.New("the saved app or environment changed during selection"))
	}
	if err := archive.write(path); err != nil {
		return printErr("Could not write the incident archive", err)
	}
	return renderDebugIncidentTransfer(debugIncidentTransfer{
		SchemaVersion: debugIncidentTransferSchema, Action: "exported", Archive: path, IncidentDir: dir.path,
		App: incident.App, Scope: incident.Scope, FileCount: len(archive.Files),
	})
}

func cmdDebugIncidentImport(args []string) int {
	fs := newFlagSet("debug incidents import", flag.ContinueOnError)
	directory := fs.String("incident-dir", "", "restore the incident to a new private directory")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" || *directory == "" {
		return printErr("Invalid incident import options", errors.New("pass an archive path and --incident-dir DIR"))
	}
	input, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		return printErr("Could not resolve the archive path", err)
	}
	path, err := filepath.Abs(*directory)
	if err != nil {
		return printErr("Could not resolve the incident directory", err)
	}
	archive, err := readDebugIncidentArchive(input)
	if err != nil {
		return printErr("Could not read the incident archive", err)
	}
	report, err := archive.handoff()
	if err != nil {
		return printErr("Could not verify the incident archive", err)
	}
	if err := archive.restore(path); err != nil {
		return printErr("Could not restore the incident", err)
	}
	return renderDebugIncidentTransfer(debugIncidentTransfer{
		SchemaVersion: debugIncidentTransferSchema, Action: "imported", Archive: input, IncidentDir: path,
		App: report.Incident.App, Scope: report.Incident.Scope, FileCount: len(archive.Files),
		debugIncidentReceiptStatus: makeDebugIncidentReceiptStatus(readDebugIncidentStatus(path)),
	})
}

func (archive debugIncidentArchive) write(path string) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return archive.writeAt(root, filepath.Base(path))
}

func (archive debugIncidentArchive) writeAt(root *os.Root, name string) error {
	data, err := json.Marshal(archive)
	if err != nil {
		return err
	}
	return writeNewDebugArtifact(root, name, append(data, '\n'))
}

func (d *debugIncidentDirectory) readIncidentArchive() (debugIncidentArchive, error) {
	archive := debugIncidentArchive{SchemaVersion: debugIncidentArchiveSchema}
	lock, err := d.lockArtifacts(syscall.LOCK_SH)
	if err != nil {
		return archive, err
	}
	defer func() { _ = lock.Close() }()
	captures, err := d.artifactNames(debugIncidentCapturePrefix)
	if err != nil {
		return archive, err
	}
	investigations, err := d.artifactNames(debugVerificationInvestigationPrefix)
	if err != nil {
		return archive, err
	}
	reports, err := d.reportNames()
	if err != nil {
		return archive, err
	}
	names := []string{debugIncidentBundleName}
	if _, err := d.root.Lstat(debugIncidentResumedBaseline); err == nil {
		names = append(names, debugIncidentResumedBaseline)
	} else if !errors.Is(err, os.ErrNotExist) {
		return archive, err
	}
	names = append(names, captures...)
	names = append(names, reports...)
	names = append(names, investigations...)
	if len(names) > debugIncidentArchiveMaxFiles {
		return archive, fmt.Errorf("an incident archive can contain at most %d files", debugIncidentArchiveMaxFiles)
	}
	var total int
	for _, name := range names {
		limit := min(debugIncidentArtifactLimit(name), debugIncidentArchiveMaxContent-total)
		data, err := d.readIncidentArtifact(name, limit)
		if err != nil {
			return archive, err
		}
		total += len(data)
		archive.Files = append(archive.Files, debugIncidentArchiveFile{Name: name, SHA256: debugVerificationIncidentDigest(data), Data: data})
	}
	return archive, nil
}

func (d *debugIncidentDirectory) readEvidence(name string) ([]byte, error) {
	return d.readIncidentArtifact(name, debugIncidentArtifactLimit(name))
}

func (d *debugIncidentDirectory) readIncidentArtifact(name string, limit int) ([]byte, error) {
	file, err := d.openFile(name)
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", name, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", name, err)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("incident artifact %q exceeds the size limit", name)
	}
	return data, nil
}

func debugIncidentArtifactLimit(name string) int {
	if strings.HasPrefix(name, debugIncidentVerificationPrefix) || strings.HasPrefix(name, debugVerificationInvestigationPrefix) {
		return debugVerifyReportMaxBytes
	}
	return debugBundleReviewMaxBytes
}

func readDebugIncidentArchive(path string) (debugIncidentArchive, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return debugIncidentArchive{}, err
	}
	defer func() { _ = file.Close() }()
	return decodeDebugIncidentArchive(file)
}

func decodeDebugIncidentArchive(reader io.Reader) (debugIncidentArchive, error) {
	var archive debugIncidentArchive
	data, err := io.ReadAll(io.LimitReader(reader, debugIncidentArchiveMaxBytes+1))
	if err != nil {
		return archive, err
	}
	if len(data) > debugIncidentArchiveMaxBytes {
		return archive, errors.New("the JSON file exceeds the incident archive size limit")
	}
	err = json.Unmarshal(data, &archive)
	return archive, err
}

func validDebugIncidentArtifactName(name string) bool {
	return filepath.IsLocal(name) && utf8.ValidString(name) && len(name) <= 255 &&
		!strings.ContainsAny(name, "/\\:<>|\"?*") && strings.IndexFunc(name, unicode.IsControl) < 0 && strings.HasSuffix(name, ".json")
}

type debugIncidentArtifactReader func(name string) (data []byte, expectedFingerprint string, err error)

type debugIncidentArtifact struct {
	debugVerificationArtifact
	data []byte
}

func loadDebugIncidentArtifact(name string, read debugIncidentArtifactReader) (debugIncidentArtifact, error) {
	file := debugIncidentArtifact{debugVerificationArtifact: debugVerificationArtifact{Artifact: name}}
	if !validDebugIncidentArtifactName(name) {
		return file, fmt.Errorf("invalid artifact name %q", name)
	}
	data, expected, err := read(name)
	file.SHA256 = expected
	if err != nil {
		return file, err
	}
	if len(data) == 0 || len(data) > debugIncidentArtifactLimit(name) {
		return file, fmt.Errorf("artifact %q has an invalid size", name)
	}
	digest := debugVerificationIncidentDigest(data)
	if expected != "" && digest != expected {
		return file, fmt.Errorf("fingerprint mismatch for %q", name)
	}
	file.SHA256, file.data = digest, data
	return file, nil
}

type debugIncidentArchiveIndex struct {
	files              map[string]debugIncidentArchiveFile
	captureNames       []string
	reportNames        []string
	investigationNames []string
}

func (index debugIncidentArchiveIndex) readArtifact(name string) ([]byte, string, error) {
	file, exists := index.files[name]
	if !exists {
		return nil, "", os.ErrNotExist
	}
	if len(file.SHA256) != 64 {
		return nil, file.SHA256, fmt.Errorf("invalid fingerprint for %q", name)
	}
	return file.Data, file.SHA256, nil
}

func (index debugIncidentArchiveIndex) captureHistory() ([]debugIncidentCapture, debugBundleReview, error) {
	return readDebugIncidentCaptureHistory(func(name string) (debugBundleReview, error) {
		file, err := loadDebugIncidentArtifact(name, index.readArtifact)
		if err != nil {
			return debugBundleReview{}, err
		}
		return decodeDebugBundleReview(bytes.NewReader(file.data), name)
	}, func() ([]string, error) { return index.captureNames, nil })
}

func (archive debugIncidentArchive) indexFiles() (debugIncidentArchiveIndex, error) {
	var index debugIncidentArchiveIndex
	if archive.SchemaVersion != debugIncidentArchiveSchema {
		return index, fmt.Errorf("expected an archive with schema %q", debugIncidentArchiveSchema)
	}
	if len(archive.Files) == 0 || len(archive.Files) > debugIncidentArchiveMaxFiles {
		return index, fmt.Errorf("an incident archive must contain between 1 and %d files", debugIncidentArchiveMaxFiles)
	}
	index.files = make(map[string]debugIncidentArchiveFile, len(archive.Files))
	names := make(map[string]bool, len(archive.Files))
	var total int
	for _, file := range archive.Files {
		name := file.Name
		if !validDebugIncidentArtifactName(name) {
			return index, fmt.Errorf("invalid incident artifact name %q", name)
		}
		switch {
		case name == debugIncidentBundleName, name == debugIncidentResumedBaseline:
		case strings.HasPrefix(name, debugIncidentCapturePrefix):
			index.captureNames = append(index.captureNames, name)
		case strings.HasPrefix(name, debugIncidentVerificationPrefix):
			index.reportNames = append(index.reportNames, name)
		case strings.HasPrefix(name, debugVerificationInvestigationPrefix):
			index.investigationNames = append(index.investigationNames, name)
		default:
			return index, fmt.Errorf("unexpected incident artifact %q", name)
		}
		key := strings.ToLower(name)
		if names[key] {
			return index, fmt.Errorf("duplicate incident artifact %q", name)
		}
		names[key] = true
		total += len(file.Data)
		if total > debugIncidentArchiveMaxContent {
			return index, errors.New("incident artifacts exceed the 64 MiB archive limit")
		}
		index.files[name] = file
	}
	if _, ok := index.files[debugIncidentBundleName]; !ok {
		return index, errors.New("the archive is missing the original incident bundle")
	}
	slices.Sort(index.captureNames)
	slices.Sort(index.reportNames)
	slices.Sort(index.investigationNames)
	return index, nil
}

func (archive debugIncidentArchive) handoff() (debugHandoffReport, error) {
	var report debugHandoffReport
	index, err := archive.indexFiles()
	if err != nil {
		return report, err
	}
	for _, file := range archive.Files {
		if len(file.Data) == 0 || len(file.Data) > debugIncidentArtifactLimit(file.Name) {
			return report, fmt.Errorf("artifact %q has an invalid size", file.Name)
		}
		if debugVerificationIncidentDigest(file.Data) != file.SHA256 {
			return report, fmt.Errorf("fingerprint mismatch for incident artifact %q", file.Name)
		}
	}
	captures, incident, err := readDebugIncidentCaptureHistory(func(name string) (debugBundleReview, error) {
		data := index.files[name].Data
		if data == nil {
			return debugBundleReview{}, os.ErrNotExist
		}
		return decodeDebugBundleReview(bytes.NewReader(data), name)
	}, func() ([]string, error) { return index.captureNames, nil })
	if err != nil {
		return report, err
	}
	if len(captures)+len(index.reportNames)+len(index.investigationNames) != len(index.files) {
		return report, errors.New("the archive contains captures outside the original incident history")
	}
	return assembleDebugHandoff(incident, captures, index.reportNames, func(name string) (debugVerificationReport, error) {
		return decodeDebugVerificationReportData(index.files[name].Data, index.files[name].SHA256)
	}, index.investigationNames, func(name string) ([]byte, error) { return index.files[name].Data, nil })
}

func (archive debugIncidentArchive) restore(path string) error {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	name := filepath.Base(path)
	if err := parent.Mkdir(name, 0o700); err != nil {
		return err
	}
	created, err := parent.Lstat(name)
	if err != nil {
		return err
	}
	if !created.IsDir() || created.Mode().Perm()&0o077 != 0 {
		return errors.New("the destination changed while creating the private incident directory")
	}
	var complete bool
	defer func() {
		if current, err := parent.Lstat(name); !complete && err == nil && os.SameFile(created, current) {
			_ = parent.Remove(name)
		}
	}()
	root, err := parent.OpenRoot(name)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(created, opened) || opened.Mode().Perm()&0o077 != 0 {
		return errors.New("the destination changed while opening the private incident directory")
	}
	var written []string
	defer func() {
		if complete {
			return
		}
		for _, file := range written {
			_ = root.Remove(file)
		}
	}()
	var bundle []byte
	for _, file := range archive.Files {
		if file.Name == debugIncidentBundleName {
			bundle = file.Data
			continue
		}
		if err := writeNewDebugArtifact(root, file.Name, file.Data); err != nil {
			return err
		}
		written = append(written, file.Name)
	}
	// Listing and status recognize the directory once the original bundle exists.
	if err := writeNewDebugArtifact(root, debugIncidentBundleName, bundle); err != nil {
		return err
	}
	complete = true
	return nil
}

func renderDebugIncidentTransfer(receipt debugIncidentTransfer) int {
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	message := fmt.Sprintf("Exported %d incident files to %q.\n", receipt.FileCount, receipt.Archive)
	if receipt.Action == "imported" {
		message = fmt.Sprintf("Restored %d incident files in %q.\n", receipt.FileCount, receipt.IncidentDir)
	}
	if _, err := fmt.Fprint(osStdout, mcpSafeTerminalText(message)+receipt.debugIncidentReceiptStatus.render()); err != nil {
		return printErr("Could not write the incident transfer result", err)
	}
	return 0
}
