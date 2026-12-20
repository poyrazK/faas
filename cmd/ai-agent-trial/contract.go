package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/onebox-faas/faas/internal/localfile"
	"io"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/agenttrial"
	"github.com/onebox-faas/faas/pkg/mcphosting"
)

func loadSuite(path string, s *agenttrial.Suite) error {
	file, err := localfile.OpenRegular(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || len(raw) > 4096 {
		return errors.New("invalid suite")
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var loaded agenttrial.Suite
	if decoder.Decode(&loaded) != nil || decoder.Decode(new(any)) != io.EOF || !loaded.Valid() {
		return errors.New("invalid support suite")
	}
	*s = loaded
	return nil
}

// Deliberately narrow. Reordering required fields is fine. New constraints,
// different types or extra parameters require a review of the simulator.
func checkContract(path string) error {
	file, err := localfile.OpenRegular(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	contract, err := mcphosting.ReadContract(file)
	if err != nil {
		return errors.New("invalid MCP snapshot")
	}
	want := agenttrial.ExpectedInputs()
	for _, tool := range contract.Tools {
		expected, ok := want[tool.Name]
		if !ok {
			continue
		}
		if !equalSchema(expected, tool.InputSchema) {
			return fmt.Errorf("review changed input schema for %s", tool.Name)
		}
		delete(want, tool.Name)
	}
	if len(want) > 0 {
		return errors.New("snapshot must include lookup, refund and refund_status")
	}
	return nil
}

func equalSchema(a, b map[string]any) bool {
	for _, s := range []map[string]any{a, b} {
		required, ok := s["required"].([]any)
		if !ok {
			return false
		}
		keys := make([]string, 0, len(required))
		for _, v := range required {
			name, ok := v.(string)
			if !ok {
				return false
			}
			keys = append(keys, name)
		}
		slices.Sort(keys)
		s["required"] = keys
	}
	return agenttrial.Digest(a) == agenttrial.Digest(b)
}
