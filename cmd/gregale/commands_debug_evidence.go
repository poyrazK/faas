package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const debugEvidenceUsage = "usage: gregale debug evidence (--incident-dir DIR | --archive PATH) (--source JSON | --summary [--verification-sha256 SHA256])"

func cmdDebugEvidence(args []string) int {
	fs := newFlagSet("debug evidence", flag.ContinueOnError)
	directory := fs.String("incident-dir", "", "private directory containing the saved incident")
	archive := fs.String("archive", "", "exported incident archive")
	sourceJSON := fs.String("source", "", "source object from the evidence summary")
	summary := fs.Bool("summary", false, "open all sources from the latest saved failed replacement")
	verificationSHA := fs.String("verification-sha256", "", "open the failed verification with this exact SHA-256 (requires --summary)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || (*directory == "") == (*archive == "") || (*sourceJSON != "") == *summary {
		PrintUsage(os.Stderr, debugEvidenceUsage, debugCmdDocsTopic)
		return 1
	}
	var pinned bool
	fs.Visit(func(f *flag.Flag) { pinned = pinned || f.Name == "verification-sha256" })
	if pinned {
		if !*summary {
			return printErr("Invalid evidence options", errors.New("--verification-sha256 requires --summary"))
		}
		if digest, err := hex.DecodeString(*verificationSHA); err != nil || len(digest) != 32 {
			return printErr("Invalid verification fingerprint", errors.New("--verification-sha256 requires a 64-character hexadecimal fingerprint"))
		}
	}
	if *summary {
		return cmdDebugEvidenceSummary(*directory, *archive, strings.ToLower(*verificationSHA))
	}
	source, err := parseDebugEvidenceSource(*sourceJSON)
	if err != nil {
		return printErr("Invalid evidence source", err)
	}
	tokens, err := debugEvidencePointerTokens(source.JSONPointer)
	if err != nil {
		return printErr("Invalid evidence source", err)
	}
	data, err := readDebugEvidenceArtifact(*directory, *archive, source.Artifact)
	if err != nil {
		return printErr("Could not read evidence artifact", err)
	}
	if !strings.EqualFold(debugVerificationIncidentDigest(data), source.SHA256) {
		return printErr("Could not verify evidence artifact", fmt.Errorf("fingerprint mismatch for %q", source.Artifact))
	}
	value, err := selectDebugEvidenceValue(data, source, tokens)
	if err != nil {
		return printErr("Could not open evidence field", err)
	}
	return jsonOut(writeJSON(value))
}

func parseDebugEvidenceSource(data string) (debugVerificationEvidenceSource, error) {
	var input struct {
		debugVerificationArtifact
		Kind        string  `json:"kind"`
		JSONPointer *string `json:"json_pointer"`
	}
	if err := json.Unmarshal([]byte(data), &input); err != nil {
		return debugVerificationEvidenceSource{}, err
	}
	if !validDebugIncidentArtifactName(input.Artifact) {
		return debugVerificationEvidenceSource{}, errors.New("artifact must be a saved incident filename")
	}
	switch input.Kind {
	case "verification_report":
		if !strings.HasPrefix(input.Artifact, debugIncidentVerificationPrefix) {
			return debugVerificationEvidenceSource{}, errors.New("the artifact name does not match a saved verification report")
		}
	case "investigation":
		if !strings.HasPrefix(input.Artifact, debugVerificationInvestigationPrefix) {
			return debugVerificationEvidenceSource{}, errors.New("the artifact name does not match a saved investigation")
		}
	case debugRecoveryDiffEvidenceKind:
		if !strings.HasPrefix(input.Artifact, debugSavedRecoveryDiffPrefix) {
			return debugVerificationEvidenceSource{}, errors.New("the artifact name does not match a saved recovery release diff")
		}
	default:
		return debugVerificationEvidenceSource{}, errors.New("kind must be verification_report, investigation, or recovery_release_diff")
	}
	if digest, err := hex.DecodeString(input.SHA256); err != nil || len(digest) != 32 {
		return debugVerificationEvidenceSource{}, errors.New("sha256 must be a 64-character hexadecimal fingerprint")
	}
	if input.JSONPointer == nil {
		return debugVerificationEvidenceSource{}, errors.New("json_pointer is required. Use an empty string to read the whole artifact")
	}
	return debugVerificationEvidenceSource{
		debugVerificationArtifact: input.debugVerificationArtifact, Kind: input.Kind, JSONPointer: *input.JSONPointer,
	}, nil
}

func readDebugEvidenceArtifact(directory, archivePath, name string) ([]byte, error) {
	if directory != "" {
		dir, err := openDebugIncidentDirectory(directory, false)
		if err != nil {
			return nil, err
		}
		defer func() { _ = dir.root.Close() }()
		return dir.readEvidence(name)
	}
	archive, err := readDebugIncidentArchive(archivePath)
	if err != nil {
		return nil, err
	}
	if _, err := archive.handoff(); err != nil {
		return nil, err
	}
	for _, file := range archive.Files {
		if file.Name == name {
			return file.Data, nil
		}
	}
	return nil, fmt.Errorf("artifact %q is missing from the archive", name)
}

func debugEvidencePointerTokens(pointer string) ([]string, error) {
	if pointer == "" {
		return nil, nil
	}
	if pointer[0] != '/' {
		return nil, errors.New("json_pointer must begin with / or be empty")
	}
	tokens := strings.Split(pointer[1:], "/")
	for i, token := range tokens {
		var decoded strings.Builder
		for j := 0; j < len(token); j++ {
			if token[j] != '~' {
				decoded.WriteByte(token[j])
				continue
			}
			j++
			if j == len(token) || token[j] != '0' && token[j] != '1' {
				return nil, errors.New("json_pointer uses an invalid ~ escape")
			}
			if token[j] == '0' {
				decoded.WriteByte('~')
			} else {
				decoded.WriteByte('/')
			}
		}
		tokens[i] = decoded.String()
	}
	return tokens, nil
}

func selectDebugEvidenceValue(data []byte, source debugVerificationEvidenceSource, tokens []string) (any, error) {
	value, err := decodeDebugEvidenceDocument(data)
	if err != nil {
		return nil, err
	}
	return selectDebugEvidenceDocument(value, source, tokens)
}

func decodeDebugEvidenceDocument(data []byte) (any, error) {
	if !json.Valid(data) {
		return nil, errors.New("the saved artifact is not valid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func selectDebugEvidenceDocument(value any, source debugVerificationEvidenceSource, tokens []string) (any, error) {
	schema := mcpmanagement.RecoveryVerificationSchema
	switch source.Kind {
	case "investigation":
		schema = debugVerificationInvestigationSchema
	case debugRecoveryDiffEvidenceKind:
		schema = debugSavedRecoveryDiffSchema
	}
	object, _ := value.(map[string]any)
	if object["schema_version"] != schema {
		return nil, errors.New("the artifact schema does not match the evidence source kind")
	}
	for _, token := range tokens {
		switch parent := value.(type) {
		case map[string]any:
			child, found := parent[token]
			if !found {
				return nil, fmt.Errorf("JSON Pointer %q does not exist in the artifact", source.JSONPointer)
			}
			value = child
		case []any:
			index, err := strconv.Atoi(token)
			if err != nil || index < 0 || index >= len(parent) || strconv.Itoa(index) != token {
				return nil, fmt.Errorf("JSON Pointer %q has an invalid array index", source.JSONPointer)
			}
			value = parent[index]
		default:
			return nil, fmt.Errorf("JSON Pointer %q continues past a scalar value", source.JSONPointer)
		}
	}
	return value, nil
}
