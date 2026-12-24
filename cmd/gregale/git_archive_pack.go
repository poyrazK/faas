package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/secretscan"
)

const (
	maxGitignoreBytes = 1 << 20
)

// packGitArchive filters the committed archive produced by git archive. Git
// gives us a faithful snapshot of HEAD, but it does not apply the deploy
// packer's build-artifact exclusions, .gregaleignore, or secret scan. This
// pass keeps the HEAD-only guarantee while bringing those policies to the
// Git-origin zero-config path. buildOnly contains trusted generated files that
// exist only in the transport archive, such as a marker-free Go function's
// build-time go.mod.
//
// The archive is streamed entry-by-entry. Only files small enough for the
// source-tree scanner are held in memory; all other regular files are copied
// directly through the tar writer.
//
// dockerfile selects the Dockerfile file-selection defaults (packRules). The
// packed archive may not exceed capMB and the expanded source may not exceed
// api.SourceArchiveMaxExpandedBytes, the limits apid enforces.
func packGitArchive(srcPath string, capMB int, mode secretScanMode, buildOnly map[string][]byte, dockerfile bool, excludes ...string) (outPath string, regularFileCount int, findings []secretscan.Finding, err error) {
	return packGitArchiveReported(srcPath, capMB, mode, buildOnly, dockerfile, nil, excludes...)
}

func packGitArchiveReported(srcPath string, capMB int, mode secretScanMode, buildOnly map[string][]byte, dockerfile bool, report *deploySourceFilesReport, excludes ...string) (outPath string, regularFileCount int, findings []secretscan.Finding, err error) {
	if capMB <= 0 {
		return "", 0, nil, fmt.Errorf("invalid source cap %d MB", capMB)
	}
	excluded := make(map[string]bool, len(excludes))
	for _, name := range excludes {
		excluded[filepath.ToSlash(filepath.Clean(name))] = true
	}
	rules, err := readGitArchiveRules(srcPath, dockerfile)
	if err != nil {
		return "", 0, nil, err
	}
	if report != nil {
		report.generated = buildOnly
	}

	in, err := openCustomerFile(srcPath)
	if err != nil {
		return "", 0, nil, fmt.Errorf("open git archive: %w", err)
	}
	defer func() { _ = in.Close() }()
	gzIn, err := gzip.NewReader(in)
	if err != nil {
		return "", 0, nil, fmt.Errorf("open git archive gzip: %w", err)
	}
	defer func() { _ = gzIn.Close() }()

	out, err := os.CreateTemp("", "gregale-filtered-*.tar.gz")
	if err != nil {
		return "", 0, nil, fmt.Errorf("create filtered archive: %w", err)
	}
	outPath = out.Name()
	success := false
	defer func() {
		if !success {
			_ = out.Close()
			_ = os.Remove(outPath)
			outPath = ""
		}
	}()

	capBytes := int64(capMB) * 1024 * 1024
	expandedCap := api.SourceArchiveMaxExpandedBytes
	gzOut := gzip.NewWriter(&capWriter{w: out, limit: capBytes})
	tw := tar.NewWriter(gzOut)
	defer func() {
		_ = tw.Close()
		_ = gzOut.Close()
		_ = out.Close()
	}()

	var totalUncompressed int64
	archiveEntryCount := 0
	var envFilesLeft []string
	existingEntries := make(map[string]bool)
	tr := tar.NewReader(gzIn)
	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return "", 0, findings, fmt.Errorf("read git archive: %w", nextErr)
		}
		if !gitArchiveEntrySafe(hdr.Name) {
			return "", 0, findings, fmt.Errorf("unsafe git archive entry %q", hdr.Name)
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			// git archive emits a PAX global-header record before
			// the actual tree. tar.Reader exposes it as metadata; it
			// is not a deployable archive entry.
			continue
		}

		isDir := hdr.Typeflag == tar.TypeDir
		name := strings.TrimSuffix(hdr.Name, "/")
		if name == "" {
			continue
		}
		decision := gitArchiveSelection(name, isDir, rules)
		if excluded[name] {
			decision = packSelection{excluded: true, reason: "command-scoped exclusion"}
		}
		// A committed .env stays local too, as in local-files deploys and
		// `gregale dev` (prod finding #42): runtime values belong in sealed
		// env, and upstream repositories commit test fixtures there. A
		// negated rule such as `!.env` in .gregaleignore still ships one.
		if !isDir && !decision.excluded && localEnvFileName(name) && decision.reason != "negated ignore rule" {
			decision = packSelection{excluded: true, reason: "local env file"}
			envFilesLeft = append(envFilesLeft, name)
		}
		if err := report.observe(name, isDir, hdr.Size, decision, false); err != nil {
			return "", 0, findings, err
		}
		if decision.excluded {
			continue
		}
		if hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeReg {
			return "", 0, findings, fmt.Errorf("git archive entry %q has unsupported type %d", name, hdr.Typeflag)
		}
		archiveEntryCount++
		if archiveEntryCount > api.SourceArchiveMaxEntries {
			return "", 0, findings, sourceArchiveEntryLimitError(archiveEntryCount)
		}
		existingEntries[name] = true

		inputSize := hdr.Size
		var (
			body     []byte
			scanThis bool
		)
		switch hdr.Typeflag {
		case tar.TypeDir:
			hdr.Name = name + "/"
			hdr.Size = 0
		case tar.TypeReg:
			if inputSize < 0 || inputSize > expandedCap-totalUncompressed {
				return "", 0, findings, sourceExpandedLimitError()
			}
			hdr.Name = name
			body, scanThis = readGitArchiveEntryForScan(name, inputSize, mode)
			if scanThis {
				n, readErr := io.ReadFull(tr, body)
				if readErr != nil {
					return "", 0, findings, fmt.Errorf("read git archive entry %q: %w", name, readErr)
				}
				if int64(n) != inputSize {
					return "", 0, findings, fmt.Errorf("short git archive entry %q", name)
				}
				var entryFindings []secretscan.Finding
				body, entryFindings = scanGitArchiveEntry(name, body, mode)
				findings = append(findings, entryFindings...)
				if report != nil && len(entryFindings) > 0 {
					report.redacted[name] = true
				}
				hdr.Size = int64(len(body))
				if hdr.Size > expandedCap-totalUncompressed {
					return "", 0, findings, sourceExpandedLimitError()
				}
			}
		}

		hdr.ModTime = packEpoch
		hdr.AccessTime = time.Time{}
		hdr.ChangeTime = time.Time{}
		hdr.PAXRecords = nil
		if err := tw.WriteHeader(hdr); err != nil {
			return "", 0, findings, packWriteError(capMB, name, err)
		}
		if isDir {
			continue
		}

		if scanThis {
			if n, writeErr := tw.Write(body); writeErr != nil {
				return "", 0, findings, packWriteError(capMB, name, writeErr)
			} else if n != len(body) {
				return "", 0, findings, fmt.Errorf("short write for git archive entry %q: wrote %d of %d bytes", name, n, len(body))
			}
		} else if _, copyErr := io.CopyN(tw, tr, hdr.Size); copyErr != nil {
			return "", 0, findings, packWriteError(capMB, name, copyErr)
		}
		totalUncompressed += hdr.Size
		regularFileCount++
	}
	if len(buildOnly) > 0 {
		added, addErr := writeGitArchiveBuildOnlyFiles(tw, buildOnly, existingEntries, expandedCap-totalUncompressed, archiveEntryCount)
		if addErr != nil {
			return "", 0, findings, addErr
		}
		regularFileCount += added
	}
	if mode.isStrict() && len(findings) > 0 {
		return "", 0, findings, &StrictSecretScanError{
			Findings: findings,
			Hint:     "move detected secrets to gregale env set (see " + cliDocsURL + ")",
		}
	}
	if err := tw.Close(); err != nil {
		return "", 0, findings, packWriteError(capMB, "tar trailer", err)
	}
	if err := gzOut.Close(); err != nil {
		return "", 0, findings, packWriteError(capMB, "gzip trailer", err)
	}
	if err := out.Close(); err != nil {
		return "", 0, findings, fmt.Errorf("close filtered archive: %w", err)
	}
	st, err := os.Stat(outPath)
	if err != nil {
		return "", 0, findings, fmt.Errorf("stat filtered archive: %w", err)
	}
	if st.Size() > capBytes {
		return "", 0, findings, sourceUploadLimitError(capMB)
	}
	success = true
	if len(envFilesLeft) > 0 {
		PrintWarn(osStderr, "%s", committedEnvFilesNote(envFilesLeft))
	}
	return outPath, regularFileCount, findings, nil
}

// committedEnvFilesNote names the committed .env files a HEAD deploy left
// out and how to set their values or ship one anyway.
func committedEnvFilesNote(names []string) string {
	shown := names
	if len(shown) > maxCredentialWarningNames {
		shown = append(append([]string(nil), shown[:maxCredentialWarningNames]...), fmt.Sprintf("and %d more", len(names)-maxCredentialWarningNames))
	}
	return fmt.Sprintf("not uploading committed env file(s) %s; set runtime values with `gregale env push`, or add a negated rule such as !%s to .gregaleignore to upload one", strings.Join(shown, ", "), path.Base(names[0]))
}

func writeGitArchiveBuildOnlyFiles(tw *tar.Writer, files map[string][]byte, existing map[string]bool, remaining int64, existingEntryCount int) (int, error) {
	type virtualFile struct {
		name string
		body []byte
	}
	virtual := make([]virtualFile, 0, len(files))
	for name, body := range files {
		name = filepath.ToSlash(name)
		if !gitArchiveEntrySafe(name) || strings.HasSuffix(name, "/") {
			return 0, fmt.Errorf("invalid build-only archive path %q", name)
		}
		if existing[name] {
			return 0, fmt.Errorf("build-only archive path %q collides with committed source", name)
		}
		virtual = append(virtual, virtualFile{name: name, body: body})
	}
	sort.Slice(virtual, func(i, j int) bool { return virtual[i].name < virtual[j].name })
	if total := existingEntryCount + len(virtual); total > api.SourceArchiveMaxEntries {
		return 0, sourceArchiveEntryLimitError(total)
	}
	var writtenBytes int64
	for _, file := range virtual {
		size := int64(len(file.body))
		if size > remaining-writtenBytes {
			return 0, sourceExpandedLimitError()
		}
		hdr := &tar.Header{Name: file.name, Mode: 0o644, Size: size, Typeflag: tar.TypeReg, ModTime: packEpoch}
		if err := tw.WriteHeader(hdr); err != nil {
			return 0, fmt.Errorf("write build-only git archive header %q: %w", file.name, err)
		}
		if n, err := tw.Write(file.body); err != nil {
			return 0, fmt.Errorf("write build-only git archive entry %q: %w", file.name, err)
		} else if n != len(file.body) {
			return 0, fmt.Errorf("short write for build-only git archive entry %q: wrote %d of %d bytes", file.name, n, len(file.body))
		}
		writtenBytes += size
	}
	return len(virtual), nil
}

func gitArchiveGoBuildOnlyFiles(srcPath, sourceRoot string, deployShape shape, runtime string) (map[string][]byte, error) {
	if deployShape != shapeFunction || (runtime != runtimeGo124 && runtime != "go124-alpine") {
		return nil, nil
	}
	modulePath := "go.mod"
	if sourceRoot != "" {
		modulePath = strings.TrimSuffix(filepath.ToSlash(sourceRoot), "/") + "/go.mod"
	}
	present, err := gitArchiveHasRegularFile(srcPath, modulePath)
	if err != nil {
		return nil, err
	}
	if present {
		return nil, nil
	}
	return map[string][]byte{modulePath: []byte(functionGoBuildModule)}, nil
}

func gitArchiveHasRegularFile(srcPath, wanted string) (bool, error) {
	if !gitArchiveEntrySafe(wanted) || strings.HasSuffix(wanted, "/") {
		return false, fmt.Errorf("invalid committed archive path %q", wanted)
	}
	f, err := openCustomerFile(srcPath)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false, err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			return false, nil
		}
		if nextErr != nil {
			return false, nextErr
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name == wanted && hdr.FileInfo().Mode().IsRegular() {
			return true, nil
		}
	}
}

// detectGitArchiveShape applies the zero-config source-root detector to the
// committed archive. The default Git-origin path must classify the exact HEAD
// bytes it uploads; consulting the working tree would let dirty files change
// the app type while the archive still contains the committed version.
func detectGitArchiveShape(srcPath, sourceRoot string) (shape, string, string, error) {
	root := strings.Trim(filepath.ToSlash(sourceRoot), "/")
	if root == "." {
		root = ""
	}
	if root != "" && !gitArchiveEntrySafe(root) {
		return shapeUnknown, "", "", fmt.Errorf("invalid archive source root %q", sourceRoot)
	}
	f, err := openCustomerFile(srcPath)
	if err != nil {
		return shapeUnknown, "", "", err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return shapeUnknown, "", "", err
	}
	defer func() { _ = gz.Close() }()

	var appMarker bool
	var handler string
	tr := tar.NewReader(gz)
	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return shapeUnknown, "", "", nextErr
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimSuffix(hdr.Name, "/")
		if !gitArchiveEntrySafe(name) {
			return shapeUnknown, "", "", fmt.Errorf("unsafe git archive entry %q", hdr.Name)
		}
		rel := name
		if root != "" {
			prefix := root + "/"
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			rel = strings.TrimPrefix(name, prefix)
		}
		if strings.Contains(rel, "/") {
			continue
		}
		lower := strings.ToLower(rel)
		if defaultExcludeFiles[rel] || strings.HasPrefix(rel, ".") || strings.HasPrefix(lower, "readme") {
			continue
		}
		switch lower {
		case "package.json", "requirements.txt", "pyproject.toml", "pipfile", "setup.py", "go.mod", "dockerfile":
			appMarker = true
		case "gregale.yaml", "gregale.toml":
			if agentsOnlyManifest(rel, tr) {
				return shapeApp, "", "", nil
			}
		}
		if functionHandlerFiles[lower] {
			if handler != "" {
				appMarker = true
			} else {
				handler = lower
			}
		}
	}
	if appMarker {
		return shapeApp, "", "", nil
	}
	switch handler {
	case "handler.js", "handler.ts":
		return shapeFunction, runtimeNode22, defaultTemplateHandler, nil
	case "handler.py":
		return shapeFunction, runtimePython312, defaultTemplateHandler, nil
	case "handler.go":
		return shapeFunction, runtimeGo124, defaultTemplateHandler, nil
	default:
		return shapeUnknown, "", "", nil
	}
}

// agentsOnlyManifest reports whether the archived manifest releases agents and
// no app. One that does not parse is refused by the deploy itself.
func agentsOnlyManifest(name string, body io.Reader) bool {
	b, err := io.ReadAll(io.LimitReader(body, api.SourceManifestMaxBytes+1))
	if err != nil || len(b) > api.SourceManifestMaxBytes {
		return false
	}
	parse := gregalemanifest.ParseBytes
	if strings.HasSuffix(name, ".toml") {
		parse = gregalemanifest.ParseTOMLBytes
	}
	m, err := parse(b)
	return err == nil && m != nil && m.AgentsOnly
}

// readGitArchiveRules builds the file-selection policy from the archive
// before the second pass: the root .gregaleignore (and, for a Dockerfile
// build, .dockerignore) and the Go vendor directories (vendor/modules.txt).
// Bounded reads keep a tracked configuration file from turning the pack into
// an unbounded allocation.
func readGitArchiveRules(srcPath string, dockerfile bool) (packRules, error) {
	rules := packRules{dockerfile: dockerfile}
	goVendor := map[string]bool{}
	var ignore, dockerignore []byte
	// Compose files and service .dockerignore files, for
	// composeServiceDockerignorePatterns. Bounded like the root files.
	composeInputs := map[string][]byte{}
	err := forEachArchiveEntry(srcPath, func(hdr *tar.Header, body io.Reader) error {
		name := strings.TrimSuffix(hdr.Name, "/")
		if path.Base(name) == "modules.txt" && path.Base(path.Dir(name)) == "vendor" && hdr.Typeflag == tar.TypeReg {
			goVendor[path.Dir(name)] = true
		}
		var dst *[]byte
		switch {
		case name == gregaleignoreFile:
			dst = &ignore
		case name == dockerignoreFile && dockerfile:
			dst = &dockerignore
		case hdr.Typeflag == tar.TypeReg && len(composeInputs) < 256 &&
			(slices.Contains(composeFileNames, name) || (path.Base(name) == dockerignoreFile && name != dockerignoreFile)):
			data, err := io.ReadAll(io.LimitReader(body, maxGitignoreBytes+1))
			if err != nil {
				return err
			}
			if len(data) <= maxGitignoreBytes {
				composeInputs[name] = data
			}
			return nil
		default:
			return nil
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("%s is not a regular file", name)
		}
		data, err := io.ReadAll(io.LimitReader(body, maxGitignoreBytes+1))
		if err != nil {
			return err
		}
		if len(data) > maxGitignoreBytes {
			return fmt.Errorf("%s exceeds %d bytes", name, maxGitignoreBytes)
		}
		*dst = data
		return nil
	})
	if err != nil {
		return rules, fmt.Errorf("read deploy ignore files: %w", err)
	}
	rules.patterns = rootDockerignorePatterns(dockerignore)
	rules.patterns = append(rules.patterns, composeServiceDockerignorePatterns(func(rel string) ([]byte, bool) {
		data, ok := composeInputs[rel]
		return data, ok
	})...)
	rules.patterns = append(rules.patterns, parseGregaleignore(ignore)...)
	rules.goVendor = func(rel string) bool { return goVendor[rel] }
	return rules, nil
}

func gitArchiveEntrySafe(name string) bool {
	// Directory headers conventionally carry one trailing slash. Strip
	// exactly that slash before checking components, while still rejecting
	// empty interior components such as "a//b".
	name = strings.TrimSuffix(name, "/")
	if name == "" || strings.Contains(name, "\\") || strings.ContainsRune(name, 0) || strings.HasPrefix(name, "/") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func readGitArchiveEntryForScan(name string, size int64, mode secretScanMode) ([]byte, bool) {
	if !mode.isScanEnabled() || size > treeScanMaxBytes {
		return nil, false
	}
	if isEnvFileBase(name) || mode.isSourceTree() {
		return make([]byte, size), true
	}
	return nil, false
}

func scanGitArchiveEntry(name string, data []byte, mode secretScanMode) ([]byte, []secretscan.Finding) {
	if isEnvFileBase(name) {
		findings := secretscan.ScanEnvContent(name, data)
		if len(findings) > 0 {
			return redactEnvContent(data, findings), findings
		}
		return data, nil
	}
	if mode.isSourceTree() && secretscan.IsTextFile(name, data) {
		findings := secretscan.ScanFile(name, data)
		if len(findings) > 0 {
			return redactFileContent(data, findings), findings
		}
	}
	return data, nil
}
