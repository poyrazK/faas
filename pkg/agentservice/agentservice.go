// Package agentservice reads what a service can do for a web agent: the tools
// of an MCP server, or the operations of an API that has an OpenAPI file
// (ADR-20261223163000 decision 18). It never calls an action.
package agentservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	titleMaxChars  = 80
	reasonMaxChars = 300
	urlMaxBytes    = 2048
	// keepNamesMax is how many skipped actions an offer names.
	keepNamesMax = 50
)

var (
	// ErrNeedsKey means the service answers only with a key.
	ErrNeedsKey = errors.New("the service needs a key")
	// ErrKeyRefused means it does not accept the one that was sent.
	ErrKeyRefused = errors.New("the service does not accept this key")
)

// Action is one thing a service does.
type Action struct {
	api.WebAgentServiceActionOffer
	Query []string
}

// Service is what was read of a service.
type Service struct {
	Kind, Title, URL string
	// Protocol is the MCP version the server speaks.
	Protocol string
	// NeedsKey is set when an OpenAPI file says that calls need a key.
	NeedsKey bool
	Actions  []Action
	Skipped  []api.WebAgentServiceSkip
}

// Offer is what the owner chooses from.
func (s *Service) Offer() api.WebAgentServiceOffer {
	out := api.WebAgentServiceOffer{Kind: s.Kind, Title: s.Title, URL: s.URL, NeedsKey: s.NeedsKey, Actions: make([]api.WebAgentServiceActionOffer, 0, len(s.Actions)), Skipped: s.Skipped}
	for _, action := range s.Actions {
		out.Actions = append(out.Actions, action.WebAgentServiceActionOffer)
	}
	return out
}

func (s *Service) skip(name string, err error) {
	if len(s.Skipped) < keepNamesMax {
		s.Skipped = append(s.Skipped, api.WebAgentServiceSkip{Name: line(name, titleMaxChars), Reason: line(err.Error(), reasonMaxChars)})
	}
}

// add takes an action unless it cannot be used.
func (s *Service) add(action Action, schema map[string]any) {
	raw, err := json.Marshal(schema)
	switch {
	case err != nil:
	case len(raw) > api.WebAgentServiceSchemaMaxBytes:
		err = fmt.Errorf("what it takes needs %d bytes to describe; the limit is %d", len(raw), api.WebAgentServiceSchemaMaxBytes)
	case len(s.Actions) >= api.WebAgentServiceOffersMax:
		err = fmt.Errorf("only the first %d actions are read", api.WebAgentServiceOffersMax)
	}
	if err != nil {
		s.skip(action.Name, err)
		return
	}
	action.InputSchema = raw
	s.Actions = append(s.Actions, action)
}

// Read reads the service that source names. client must reach only public
// addresses.
func Read(ctx context.Context, client *http.Client, source api.WebAgentServiceSource) (*Service, error) {
	ctx, cancel := context.WithTimeout(ctx, api.WebAgentServiceReadTimeout)
	defer cancel()
	switch {
	case source.MCP != "":
		return readMCP(ctx, client, source)
	case source.OpenAPIURL != "":
		document, at, err := fetchDocument(ctx, client, source.OpenAPIURL)
		if err != nil {
			return nil, err
		}
		return readOpenAPI(document, at, source.Server)
	}
	return readOpenAPI([]byte(source.OpenAPI), nil, source.Server)
}

// Address checks the address of a service. A key in an address would be stored
// where keys are not.
func Address(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || len(raw) > urlMaxBytes {
		return nil, fmt.Errorf("%q is not an address such as https://api.example.com", line(raw, titleMaxChars))
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("the address must have no user name, ? or #; give a key separately")
	}
	return u, nil
}

// fetchDocument gets an OpenAPI file. at is where it was found.
func fetchDocument(ctx context.Context, client *http.Client, address string) (document []byte, at *url.URL, err error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(address) > urlMaxBytes {
		return nil, nil, fmt.Errorf("%q is not an address such as https://api.example.com/openapi.json", line(address, titleMaxChars))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json, application/yaml;q=0.9, */*;q=0.5")
	req.Header.Set("User-Agent", "gregale-web-agent")
	res, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("get the OpenAPI file: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("the address of the OpenAPI file answered with status %d; if it is not public, send the file itself", res.StatusCode)
	}
	document, err = io.ReadAll(io.LimitReader(res.Body, api.WebAgentServiceDocumentMaxBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("get the OpenAPI file: %w", err)
	}
	return bytes.TrimSpace(document), res.Request.URL, nil
}

// line makes one printable line of a service's text.
func line(text string, limit int) string {
	printable := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(text, " "))
	return cut(strings.Join(strings.Fields(printable), " "), limit)
}

// prose keeps the lines of a service's text.
func prose(text string, limit int) string {
	printable := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, " "))
	return cut(strings.TrimSpace(printable), limit)
}

func cut(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return strings.TrimSpace(string(runes[:limit-1])) + "…"
	}
	return text
}
