// Package secretsync is the provider side of ongoing secret sync
// (ADR-20261218082208): it reads a Doppler config with a stored service
// token and plans what one sync run writes, updates and removes. It never
// writes; apid applies the plan through its sealed write paths.
//
// adr: 20261218082208
package secretsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/secretimport"
)

// Error codes a failed run reports (ADR-20261218082208 §6). They are stable:
// the API, the CLI and the bus event carry them.
const (
	CodeProviderAuthFailed  = "provider_auth_failed"
	CodeProviderNotFound    = "provider_not_found"
	CodeProviderRateLimited = "provider_rate_limited"
	CodeProviderUnavailable = "provider_unavailable"
	CodeSourceInvalid       = "source_invalid"
	CodeTargetLimit         = "target_limit"
)

// FetchError is a failed provider read. Code is one of the Code* values;
// Err never carries a token or a value.
type FetchError struct {
	Code string
	Err  error
}

func (e *FetchError) Error() string { return e.Code + ": " + e.Err.Error() }
func (e *FetchError) Unwrap() error { return e.Err }

// ErrorCode is the stable code for err: a FetchError's own code, otherwise
// provider_unavailable.
func ErrorCode(err error) string {
	var fe *FetchError
	if errors.As(err, &fe) {
		return fe.Code
	}
	return CodeProviderUnavailable
}

// DopplerBaseURL is Doppler's API. Only this fixed host is called: a sync
// never takes a customer-supplied address (ADR-20261218082208 §1).
const DopplerBaseURL = "https://api.doppler.com"

const (
	// RequestTimeout bounds one provider read.
	RequestTimeout = 30 * time.Second
	// dopplerServiceTokenPrefix marks a Doppler service token: bound to one
	// config. Personal (dp.pt.) and CLI (dp.ct.) tokens reach every project
	// their user can, so a sync refuses them.
	dopplerServiceTokenPrefix = "dp.st."
	maxTokenBytes             = 1024
)

// ValidateDopplerToken refuses anything but a Doppler service token.
func ValidateDopplerToken(token string) error {
	switch {
	case token == "":
		return errors.New("a Doppler service token is required")
	case len(token) > maxTokenBytes || strings.ContainsAny(token, " \t\r\n"):
		return errors.New("the token is not a Doppler token")
	case !strings.HasPrefix(token, dopplerServiceTokenPrefix):
		return errors.New("use a Doppler service token (dp.st.…) made for this one config with read access; personal and CLI tokens reach every project and are refused")
	}
	return nil
}

// Doppler reads one config through Doppler's API.
type Doppler struct {
	HTTP    *http.Client
	BaseURL string // DopplerBaseURL when empty; tests point it at a fake
}

// NewDoppler returns a reader whose client follows no redirects and gives up
// after RequestTimeout.
func NewDoppler(client *http.Client) Doppler {
	if client == nil {
		client = &http.Client{}
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if c.Timeout == 0 || c.Timeout > RequestTimeout {
		c.Timeout = RequestTimeout
	}
	return Doppler{HTTP: &c}
}

// Fetch downloads the config the service token is bound to and returns its
// pairs, sorted by key, with Doppler's own DOPPLER_* descriptors left out
// (the same parser as `env import`). source is the sync's
// doppler:<project>/<config>: a service token names its own config, so the
// download's DOPPLER_PROJECT and DOPPLER_CONFIG must match it, or a token for
// another config would sync that config's values under this label.
func (d Doppler) Fetch(ctx context.Context, token, source string) ([]secretimport.Pair, error) {
	project, config, ok := strings.Cut(strings.TrimPrefix(source, "doppler:"), "/")
	if !strings.HasPrefix(source, "doppler:") || !ok || project == "" || config == "" {
		return nil, &FetchError{Code: CodeSourceInvalid, Err: errors.New("source must be doppler:<project>/<config>")}
	}
	if err := ValidateDopplerToken(token); err != nil {
		return nil, &FetchError{Code: CodeProviderAuthFailed, Err: err}
	}
	base := d.BaseURL
	if base == "" {
		base = DopplerBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v3/configs/config/secrets/download?format=json&include_dynamic_secrets=false", nil)
	if err != nil {
		return nil, &FetchError{Code: CodeProviderUnavailable, Err: err}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gregale-secret-sync")
	client := d.HTTP
	if client == nil {
		client = NewDoppler(nil).HTTP
	}
	resp, err := client.Do(req)
	if err != nil {
		// The URL carries no secret; the error is safe to keep.
		return nil, &FetchError{Code: CodeProviderUnavailable, Err: fmt.Errorf("read Doppler: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, secretimport.MaxOutputBytes+1))
	if err != nil {
		return nil, &FetchError{Code: CodeProviderUnavailable, Err: fmt.Errorf("read Doppler response: %w", err)}
	}
	if code := statusCode(resp.StatusCode); code != "" {
		// Never echo the body: an error page may quote the request.
		return nil, &FetchError{Code: code, Err: fmt.Errorf("Doppler answered %d", resp.StatusCode)}
	}
	if len(body) > secretimport.MaxOutputBytes {
		return nil, &FetchError{Code: CodeSourceInvalid, Err: fmt.Errorf("Doppler answered more than %d bytes", secretimport.MaxOutputBytes)}
	}
	if err := checkDopplerConfig(body, project, config); err != nil {
		return nil, err
	}
	pairs, err := secretimport.Parse(secretimport.Doppler, body, "")
	if err != nil {
		return nil, &FetchError{Code: CodeSourceInvalid, Err: fmt.Errorf("could not read Doppler output: %w", err)}
	}
	// An empty answer (`{}`, `null`, or only Doppler's own DOPPLER_* keys)
	// is never read as "every key was removed": it fails the run and the
	// target keeps its last good values (ADR-20261218082208 §3).
	if len(pairs) == 0 {
		return nil, &FetchError{Code: CodeSourceInvalid, Err: errors.New("Doppler answered with no secrets")}
	}
	return pairs, nil
}

func statusCode(status int) string {
	switch {
	case status >= 200 && status < 300:
		return ""
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return CodeProviderAuthFailed
	case status == http.StatusNotFound:
		return CodeProviderNotFound
	case status == http.StatusTooManyRequests:
		return CodeProviderRateLimited
	default:
		return CodeProviderUnavailable
	}
}

// checkDopplerConfig compares the download's own DOPPLER_PROJECT and
// DOPPLER_CONFIG with the sync's source. A download without them is refused:
// the token's config cannot be confirmed.
func checkDopplerConfig(body []byte, project, config string) error {
	var descriptors struct {
		Project *string `json:"DOPPLER_PROJECT"`
		Config  *string `json:"DOPPLER_CONFIG"`
	}
	if json.Unmarshal(body, &descriptors) != nil {
		return &FetchError{Code: CodeSourceInvalid, Err: errors.New("could not read Doppler output")}
	}
	if descriptors.Project == nil || descriptors.Config == nil {
		return &FetchError{Code: CodeSourceInvalid, Err: errors.New("Doppler did not name the token's project and config")}
	}
	if *descriptors.Project != project || *descriptors.Config != config {
		return &FetchError{Code: CodeSourceInvalid, Err: fmt.Errorf("the token reads doppler:%s/%s, not doppler:%s/%s", *descriptors.Project, *descriptors.Config, project, config)}
	}
	return nil
}
