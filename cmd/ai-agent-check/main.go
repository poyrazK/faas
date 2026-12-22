// Private offline helper. This command never dispatches models or tools.
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/onebox-faas/faas/internal/localfile"
	"io"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcheck"
)

func read(path string, max int64) ([]byte, error) {
	f, err := localfile.OpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, errors.New("invalid or oversized input")
	}
	return b, nil
}
func decode(path string, value any) error {
	raw, err := read(path, 1<<20)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(value) != nil || d.Decode(new(any)) != io.EOF {
		return agentcheck.ErrInvalid
	}
	return nil
}

func run(args []string, out io.Writer) error {
	if os.Getenv("GREGALE_AI_AGENT_REHEARSALS") != "true" {
		return errors.New("agent checks disabled")
	}
	switch {
	case len(args) == 3 && args[0] == "check":
		var suite agentcheck.Suite
		var traces []agentcheck.Trace
		if err := decode(args[1], &suite); err != nil {
			return err
		}
		if err := decode(args[2], &traces); err != nil {
			return err
		}
		r, err := agentcheck.Replay(suite, traces)
		if err != nil {
			return err
		}
		if path := os.Getenv("GREGALE_TEST_BEHAVIOR_OUTPUT"); path != "" {
			doc, err := json.Marshal(r.Document())
			if err != nil {
				return err
			}
			if err = os.WriteFile(path, doc, 0600); err != nil {
				return err
			}
		}
		if err = json.NewEncoder(out).Encode(r); err != nil {
			return err
		}
		if r.Status != "passed" {
			return errors.New("agent check " + r.Status)
		}
		return nil
	case len(args) == 4 && args[0] == "sign":
		var p agentcheck.Pins
		if err := decode(args[2], &p); err != nil {
			return err
		}
		report, err := read(args[1], 16<<20)
		if err != nil {
			return err
		}
		key, err := read(args[3], 256)
		if err != nil {
			return err
		}
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(key)))
		if err != nil {
			return errors.New("invalid signing seed")
		}
		token, err := agentcheck.Sign(report, p, seed, time.Now())
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, token)
		return err
	default:
		return errors.New("usage: ai-agent-check check fixture.json traces.json | sign rehearsal.json pins.json seed-file")
	}
}
func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
