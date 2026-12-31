package outcomecheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

// Method is the method an HTTP check sends, GET by default.
func Method(c api.AgentOutcomeHTTPCheck) string {
	return verifycontract.HTTPCheck{Method: c.Method}.EffectiveMethod()
}

func validateHTTP(c api.AgentOutcomeHTTPCheck) error {
	method := Method(c)
	if method != http.MethodGet && method != http.MethodHead {
		return errors.New("method must be GET or HEAD, because a check only reads")
	}
	if len(c.Path) > verifycontract.MaxPathBytes {
		return fmt.Errorf("path must be at most %d bytes", verifycontract.MaxPathBytes)
	}
	path, err := sample(c.Path)
	if err != nil {
		return fmt.Errorf("path: %w", err)
	}
	expect, err := expected(c.Expect)
	if err != nil {
		return err
	}
	if err := (verifycontract.HTTPCheck{Method: method, Path: path, Expect: expect}).Validate(); err != nil {
		return err
	}
	if err := validPath(path); err != nil {
		return fmt.Errorf("path %w", err)
	}
	if method == http.MethodHead && (len(expect.BodyContains) > 0 || len(expect.JSON) > 0) {
		return errors.New("a HEAD response has no body: remove expect.body_contains and expect.json, or use GET")
	}
	for name := range c.Expect.Headers {
		if http.CanonicalHeaderKey(name) == "Cache-Control" {
			return errors.New("expect.headers cannot name Cache-Control, which Gregale sets itself on the answer to a check")
		}
	}
	raw, err := json.Marshal(c.Expect)
	if err != nil {
		return fmt.Errorf("expect: %w", err)
	}
	for _, found := range placeholder.FindAllString(string(raw), -1) {
		if reference.MatchString(found) {
			return fmt.Errorf("expect cannot hold %s: only the path takes a value of the run", found)
		}
	}
	return nil
}

func validPath(path string) error {
	target, err := url.ParseRequestURI(path)
	if err != nil {
		return errors.New("is not a valid URL path")
	}
	if dotSegment(target.Path) {
		return errors.New("cannot have a . or .. segment")
	}
	return nil
}

// httpParams is the path with each value percent-encoded. A value before the
// ? also stays inside its segment: many servers read %2F as a slash.
func httpParams(c api.AgentOutcomeHTTPCheck, r run) ([]string, error) {
	encode := func(value string) string { return strings.ReplaceAll(url.QueryEscape(value), "+", "%20") }
	path, query, hasQuery := strings.Cut(c.Path, "?")
	path, err := r.fill(path, func(value string) (string, error) { return encode(value), segment(value) })
	if err != nil {
		return nil, err
	}
	if hasQuery {
		query, err = r.fill(query, func(value string) (string, error) {
			if value == "" {
				return "", errors.New("is empty")
			}
			return encode(value), nil
		})
		if err != nil {
			return nil, err
		}
		path += "?" + query
	}
	if err := validPath(path); err != nil {
		return nil, fmt.Errorf("the path with the run's values %w", err)
	}
	if len(path) > verifycontract.MaxPathBytes {
		return nil, fmt.Errorf("the path is longer than %d bytes with the run's values", verifycontract.MaxPathBytes)
	}
	return []string{path}, nil
}

// expected is e as a verification contract asserts it.
func expected(e api.AgentOutcomeHTTPExpect) (verifycontract.HTTPExpect, error) {
	out := verifycontract.HTTPExpect{Status: e.Status, Headers: e.Headers, BodyContains: e.BodyContains}
	for pointer, raw := range e.JSON {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var value any
		if err := decoder.Decode(&value); err != nil {
			return out, fmt.Errorf("expect.json %q must be a JSON value", pointer)
		}
		if out.JSON == nil {
			out.JSON = map[string]any{}
		}
		out.JSON[pointer] = value
	}
	return out, nil
}

// EvaluateHTTP returns why a response does not hold; nil when it does. It
// quotes the status, numbers and booleans, never response text.
func EvaluateHTTP(c api.AgentOutcomeHTTPCheck, response verifycontract.HTTPResponse) []string {
	expect, err := expected(c.Expect)
	if err != nil {
		return []string{err.Error()}
	}
	return verifycontract.EvaluateHTTP(expect, response)
}
