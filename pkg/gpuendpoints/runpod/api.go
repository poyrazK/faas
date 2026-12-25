package runpod

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	gpu "github.com/onebox-faas/faas/pkg/gpuendpoints"
)

const maxAnswer = 32 << 20

// apiError carries the status only. Runpod's explanation can quote the
// request, which holds a customer's environment values.
type apiError struct {
	method, path string
	status       int
}

func (e *apiError) Error() string {
	return fmt.Sprintf("runpod: %s %s answered %d", e.method, e.path, e.status)
}

// Unwrap marks the answers that repeating the same request cannot change.
func (e *apiError) Unwrap() error {
	if e.status == http.StatusBadRequest || e.status == http.StatusUnprocessableEntity {
		return gpu.ErrRejected
	}
	return nil
}

func hasStatus(err error, status int) bool {
	var answer *apiError
	return errors.As(err, &answer) && answer.status == status
}

type call struct {
	method, path   string
	query          url.Values
	body, into     any
	idempotencyKey string
}

func (p *Provider) do(ctx context.Context, c call) error {
	if p.apiKey == "" {
		return fmt.Errorf("%w: this daemon has no Runpod API key", gpu.ErrUnavailable)
	}
	var body io.Reader
	if c.body != nil {
		encoded, err := json.Marshal(c.body)
		if err != nil {
			return errors.New("runpod: encode request")
		}
		body = bytes.NewReader(encoded)
	}
	target := p.api + c.path
	if len(c.query) > 0 {
		target += "?" + c.query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, c.method, target, body)
	if err != nil {
		return errors.New("runpod: build request")
	}
	request.Header.Set("Authorization", "Bearer "+p.apiKey)
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", c.idempotencyKey)
	}
	response, err := p.client.Do(request)
	if err != nil {
		return fmt.Errorf("runpod: %s %s: %w", c.method, c.path, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &apiError{method: c.method, path: c.path, status: response.StatusCode}
	}
	if c.into == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswer)).Decode(c.into); err != nil {
		return fmt.Errorf("runpod: %s %s: unreadable answer", c.method, c.path)
	}
	return nil
}

// endpoint is the part of a Runpod serverless endpoint this adapter manages.
type endpoint struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	CreatedAt     time.Time         `json:"createdAt"`
	Image         string            `json:"image"`
	Env           map[string]string `json:"env"`
	GPU           *gpuSelection     `json:"gpu"`
	DataCenterIDs []string          `json:"dataCenterIds"`
	Workers       workers           `json:"workers"`
	Scaling       scaling           `json:"scaling"`
	Timeout       int               `json:"timeout"`
}

type gpuSelection struct {
	Pools []string `json:"pools"`
	Count int      `json:"count"`
}

type workers struct {
	Min         int `json:"min"`
	Max         int `json:"max"`
	IdleTimeout int `json:"idleTimeout"`
	InitTimeout int `json:"initTimeout"`
}

type scaling struct {
	Type         string `json:"type"`
	RequestCount int    `json:"requestCount"`
}

// capacity settings take effect without replacing workers.
type capacity struct {
	Workers workers `json:"workers"`
	Scaling scaling `json:"scaling"`
	Timeout int     `json:"timeout"`
}

// container settings make a new release, which replaces workers.
type container struct {
	Image         string            `json:"image"`
	Env           map[string]string `json:"env"`
	Ports         []string          `json:"ports"`
	Disk          int               `json:"disk"`
	Registry      *string           `json:"registry"`
	GPU           gpuSelection      `json:"gpu"`
	DataCenterIDs []string          `json:"dataCenterIds"`
}

type createRequest struct {
	Name string `json:"name"`
	Type string `json:"type"`
	capacity
	container
}

func (p *Provider) get(ctx context.Context, id string) (endpoint, error) {
	var found endpoint
	err := p.do(ctx, call{method: http.MethodGet, path: "/serverless/" + id, into: &found})
	return found, err
}

// named lists the endpoints that carry one of our names, oldest first. A lost
// create answer can leave more than one.
func (p *Provider) named(ctx context.Context, name string) ([]endpoint, error) {
	var found []endpoint
	cursor := ""
	for {
		var page struct {
			Endpoints  []endpoint `json:"endpoints"`
			Pagination struct {
				NextCursor  string `json:"nextCursor"`
				HasNextPage bool   `json:"hasNextPage"`
			} `json:"pagination"`
		}
		query := url.Values{}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		if err := p.do(ctx, call{method: http.MethodGet, path: "/serverless", query: query, into: &page}); err != nil {
			return nil, err
		}
		for _, candidate := range page.Endpoints {
			if candidate.Name == name {
				// The list is newest first.
				found = append([]endpoint{candidate}, found...)
			}
		}
		next := page.Pagination.NextCursor
		if !page.Pagination.HasNextPage {
			return found, nil
		}
		if next == "" || next == cursor {
			return nil, errors.New("runpod: the endpoint list does not advance")
		}
		cursor = next
	}
}

type workerList struct {
	Workers []struct {
		IsStale bool `json:"isStale"`
	} `json:"workers"`
}

func (p *Provider) workers(ctx context.Context, id string) (workerList, error) {
	var list workerList
	err := p.do(ctx, call{method: http.MethodGet, path: "/serverless/" + id + "/workers", into: &list})
	return list, err
}

// registryLogin returns the ID of the stored login with this name, or "".
func (p *Provider) registryLogin(ctx context.Context, name string) (string, error) {
	var list struct {
		Registries []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"registries"`
	}
	if err := p.do(ctx, call{method: http.MethodGet, path: "/registries", into: &list}); err != nil {
		return "", err
	}
	for _, registry := range list.Registries {
		if registry.Name == name {
			return checkedID(registry.ID)
		}
	}
	return "", nil
}

func (p *Provider) storeRegistryLogin(ctx context.Context, name string, auth gpu.RegistryAuth) (string, error) {
	id, err := p.registryLogin(ctx, name)
	if err != nil {
		return "", err
	}
	body := map[string]string{"username": auth.Username, "password": auth.Password}
	if id != "" {
		return id, p.do(ctx, call{method: http.MethodPatch, path: "/registries/" + id, body: body})
	}
	body["name"] = name
	var made struct {
		ID string `json:"id"`
	}
	if err := p.do(ctx, call{method: http.MethodPost, path: "/registries", body: body, into: &made}); err != nil {
		return "", err
	}
	return checkedID(made.ID)
}

func (p *Provider) removeRegistryLogin(ctx context.Context, name string) error {
	id, err := p.registryLogin(ctx, name)
	if err != nil || id == "" {
		return err
	}
	return p.remove(ctx, "/registries/"+id)
}

// remove treats something already gone as removed.
func (p *Provider) remove(ctx context.Context, path string) error {
	err := p.do(ctx, call{method: http.MethodDelete, path: path})
	if hasStatus(err, http.StatusNotFound) {
		return nil
	}
	return err
}
