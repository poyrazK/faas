// Package runpod runs GPU endpoints on Runpod Serverless load-balancing
// endpoints (ADR-20261224103256), through Runpod's REST API v2.
//
// One Gregale endpoint is one Runpod endpoint whose name holds our ID. Runpod
// names are not unique, so a create whose answer was lost can leave a second
// one. It gets no requests, so it never starts a GPU, and Delete removes it.
package runpod

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	gpu "github.com/onebox-faas/faas/pkg/gpuendpoints"
)

const (
	apiURL      = "https://api.runpod.io/v2"
	callTimeout = 20 * time.Second

	// Runpod ends a load-balanced request after 5.5 minutes.
	maxRequestSeconds = 330
	// minExecutionMillis is the shortest execution timeout Runpod accepts.
	minExecutionMillis = 5_000
	// initSeconds is how long a worker may load its model. Runpod bills it.
	initSeconds = 900
	// requestsPerWorker is how many requests in progress add a worker.
	requestsPerWorker = 4

	defaultMaxWorkers = 8 // the GPU limit of a new Runpod account
	defaultDiskGB     = 50

	// specVariable holds a hash of the container settings. Sending unchanged
	// settings again would make a release and replace running workers.
	specVariable = "GREGALE_SPEC"
)

// pools maps each class to one Runpod pool, because a class has one price.
var pools = map[gpu.GPUClass]string{
	gpu.GPU16GB: "AMPERE_16",
	gpu.GPU24GB: "AMPERE_24",
	gpu.GPU48GB: "AMPERE_48",
	gpu.GPU80GB: "AMPERE_80",
}

var (
	idPattern         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	hostPattern       = regexp.MustCompile(`^[a-z0-9]{1,63}$`)
	dataCenterPattern = regexp.MustCompile(`^[A-Z]{2,4}(-[A-Z0-9]{1,4}){1,3}$`)
	// Runpod replaces this with a secret stored in our account.
	secretReference = regexp.MustCompile(`\{\{\s*RUNPOD_SECRET_`)
)

// Provider is one Runpod account and set of data centers.
type Provider struct {
	namespace   string
	dataCenters []string
	maxWorkers  int
	diskGB      int
	apiKey      string
	requestKey  string

	api    string
	target func(id string) string
	client *http.Client
	now    func() time.Time
	usage  usageCache
}

// New reads a backend entry. Settings are data-centers (required, comma
// separated), max-workers and disk-gb. secret_env names two keys: api-key
// manages endpoints, request-key only calls them. A daemon without the keys
// can place endpoints but not run them.
func New(config gpu.BackendConfig, getenv func(string) string) (gpu.Provider, error) {
	p := &Provider{
		namespace: config.Namespace, maxWorkers: defaultMaxWorkers, diskGB: defaultDiskGB,
		apiKey: getenv(config.SecretEnv["api-key"]), requestKey: getenv(config.SecretEnv["request-key"]),
		api: apiURL, target: func(id string) string { return "https://" + id + ".api.runpod.ai" },
		client: &http.Client{Timeout: callTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		now:    time.Now,
	}
	if config.SecretEnv["api-key"] == "" || config.SecretEnv["request-key"] == "" || len(config.SecretEnv) != 2 {
		return nil, errors.New("runpod: secret_env must name api-key and request-key")
	}
	// A container may see the key a request carries, so that key must not be
	// able to manage the account.
	if p.apiKey != "" && p.apiKey == p.requestKey {
		return nil, errors.New("runpod: api-key and request-key must be different keys")
	}
	for key, value := range config.Settings {
		if err := p.set(key, value); err != nil {
			return nil, err
		}
	}
	if len(p.dataCenters) == 0 {
		return nil, errors.New("runpod: the data-centers setting is required")
	}
	return p, nil
}

func (p *Provider) set(key, value string) (err error) {
	switch key {
	case "data-centers":
		for _, id := range strings.Split(value, ",") {
			if !dataCenterPattern.MatchString(id) {
				return fmt.Errorf("runpod: data center %q", id)
			}
			p.dataCenters = append(p.dataCenters, id)
		}
		slices.Sort(p.dataCenters)
		return nil
	case "max-workers":
		p.maxWorkers, err = strconv.Atoi(value)
	case "disk-gb":
		p.diskGB, err = strconv.Atoi(value)
	default:
		return fmt.Errorf("runpod: unknown setting %q", key)
	}
	if err != nil || p.maxWorkers < 1 || p.diskGB < 1 {
		return fmt.Errorf("runpod: setting %s must be a positive number", key)
	}
	return nil
}

func (p *Provider) Capabilities() gpu.Capabilities {
	return gpu.Capabilities{
		GPUClasses: slices.Sorted(maps.Keys(pools)), MaxWorkers: p.maxWorkers, HTTPIngress: true, UsageAfterDelete: true,
		PrivateImages: true, MaxRequestTimeoutSeconds: maxRequestSeconds,
	}
}

func (p *Provider) name(endpointID string) string { return p.namespace + "-" + endpointID }

func checkedID(id string) (string, error) {
	if !idPattern.MatchString(id) {
		return "", errors.New("runpod: answered with an unusable ID")
	}
	return id, nil
}

func (p *Provider) Apply(ctx context.Context, request gpu.ApplyRequest) (gpu.Observation, error) {
	for name, value := range request.Secrets.Env {
		if secretReference.MatchString(value) {
			return gpu.Observation{}, fmt.Errorf("%w: environment value %s refers to a provider secret", gpu.ErrRejected, name)
		}
	}
	current, err := p.current(ctx, request)
	if err != nil {
		return gpu.Observation{}, err
	}
	id := current.ID
	if id == "" {
		id, err = p.create(ctx, request)
	} else {
		err = p.update(ctx, current, request)
	}
	if err != nil {
		return gpu.Observation{}, err
	}
	seen := gpu.Observation{ResourceID: id, Status: gpu.ProviderPending}
	done, err := p.settled(ctx, id, request.Suspended)
	if err != nil {
		return gpu.Observation{}, err
	}
	if done {
		seen.Status, seen.Generation = gpu.ProviderReady, request.Generation
	}
	return seen, nil
}

// current finds the endpoint, or returns an empty one when none exists yet.
func (p *Provider) current(ctx context.Context, request gpu.ApplyRequest) (endpoint, error) {
	name := p.name(request.EndpointID)
	if request.ResourceID == "" {
		found, err := p.named(ctx, name)
		if err != nil || len(found) == 0 {
			return endpoint{}, err
		}
		_, err = checkedID(found[0].ID)
		return found[0], err
	}
	id, err := checkedID(request.ResourceID)
	if err != nil {
		return endpoint{}, err
	}
	found, err := p.get(ctx, id)
	if hasStatus(err, http.StatusNotFound) {
		return endpoint{}, gpu.ErrGone
	}
	if err == nil && (found.Name != name || found.ID != id) {
		return endpoint{}, fmt.Errorf("%w: runpod endpoint %s is not ours", gpu.ErrConflict, id)
	}
	return found, err
}

func (p *Provider) create(ctx context.Context, request gpu.ApplyRequest) (string, error) {
	name := p.name(request.EndpointID)
	want, err := p.withLogin(ctx, name, p.container(request), request)
	if err != nil {
		return "", err
	}
	body := createRequest{Name: name, Type: "LOAD_BALANCER", capacity: p.capacity(request), container: want}
	key := request.EndpointID + "-" + digest(body)[:16]
	var made endpoint
	create := call{method: http.MethodPost, path: "/serverless", body: body, into: &made, idempotencyKey: key}
	err = p.do(ctx, create)
	if hasStatus(err, http.StatusConflict) {
		// The key belongs to an endpoint that was deleted within a day.
		create.idempotencyKey = key + "-" + strconv.FormatInt(p.now().Unix()/600, 10)
		err = p.do(ctx, create)
	}
	if err != nil {
		return "", err
	}
	return checkedID(made.ID)
}

// update sends only what differs.
func (p *Provider) update(ctx context.Context, current endpoint, request gpu.ApplyRequest) error {
	path := "/serverless/" + current.ID
	if limits := p.capacity(request); limits != (capacity{Workers: current.Workers, Scaling: current.Scaling, Timeout: current.Timeout}) {
		// First and alone, so a rejected image cannot hold up a stop.
		if err := p.do(ctx, call{method: http.MethodPatch, path: path, body: limits}); err != nil {
			return err
		}
	}
	want := p.container(request)
	if sameContainer(current, want) {
		return nil
	}
	want, err := p.withLogin(ctx, current.Name, want, request)
	if err != nil {
		return err
	}
	if err := p.do(ctx, call{method: http.MethodPatch, path: path, body: want}); err != nil {
		return err
	}
	if request.Secrets.Registry == nil {
		return p.removeRegistryLogin(ctx, current.Name)
	}
	return nil
}

// withLogin stores the image's registry login and refers to it.
func (p *Provider) withLogin(ctx context.Context, name string, want container, request gpu.ApplyRequest) (container, error) {
	if request.Secrets.Registry == nil {
		return want, nil
	}
	id, err := p.storeRegistryLogin(ctx, name, *request.Secrets.Registry)
	want.Registry = &id
	return want, err
}

func (p *Provider) capacity(request gpu.ApplyRequest) capacity {
	limits := capacity{
		Workers: workers{Max: request.Spec.MaxWorkers, IdleTimeout: request.Spec.IdleTimeoutSeconds, InitTimeout: initSeconds},
		Scaling: scaling{Type: "REQUEST_COUNT", RequestCount: requestsPerWorker},
		Timeout: max(request.Spec.RequestTimeoutSeconds*1000, minExecutionMillis),
	}
	if request.Suspended {
		limits.Workers.Max, limits.Workers.IdleTimeout = 0, 1
	}
	return limits
}

func (p *Provider) container(request gpu.ApplyRequest) container {
	port := strconv.Itoa(request.Spec.Port)
	want := container{
		Image: request.Spec.Image, Env: map[string]string{}, Ports: []string{port + "/http"}, Disk: p.diskGB,
		GPU: gpuSelection{Pools: []string{pools[request.Spec.GPUClass]}, Count: 1}, DataCenterIDs: p.dataCenters,
	}
	maps.Copy(want.Env, request.Secrets.Env)
	want.Env["PORT"], want.Env["PORT_HEALTH"], want.Env["HEALTH_CHECK_PATH"] = port, port, request.Spec.HealthPath
	delete(want.Env, specVariable)
	want.Env[specVariable] = digest([]any{want, request.Secrets.Registry})
	return want
}

// sameContainer also compares what an operator could change by hand.
func sameContainer(current endpoint, want container) bool {
	dataCenters := slices.Sorted(slices.Values(current.DataCenterIDs))
	return current.Image == want.Image && current.Env[specVariable] == want.Env[specVariable] && current.GPU != nil &&
		slices.Equal(current.GPU.Pools, want.GPU.Pools) && current.GPU.Count == want.GPU.Count && slices.Equal(dataCenters, want.DataCenterIDs)
}

func digest(value any) string {
	encoded, _ := json.Marshal(value) // plain strings, numbers and maps
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// settled reports whether the workers match the settings: none at all when
// suspended, otherwise none that run an older release.
func (p *Provider) settled(ctx context.Context, id string, suspended bool) (bool, error) {
	list, err := p.workers(ctx, id)
	if err != nil {
		return false, err
	}
	if suspended {
		return len(list.Workers) == 0, nil
	}
	for _, worker := range list.Workers {
		if worker.IsStale {
			return false, nil
		}
	}
	return true, nil
}

// Delete removes every endpoint with our name. It answers Gone only on a call
// that finds none.
func (p *Provider) Delete(ctx context.Context, request gpu.DeleteRequest) (gpu.DeleteResult, error) {
	name := p.name(request.EndpointID)
	found, err := p.named(ctx, name)
	if err != nil {
		return gpu.DeleteResult{}, err
	}
	if len(found) == 0 {
		return gpu.DeleteResult{Gone: true}, p.removeRegistryLogin(ctx, name)
	}
	for _, resource := range found {
		id, err := checkedID(resource.ID)
		if err != nil {
			return gpu.DeleteResult{}, err
		}
		if err := p.remove(ctx, "/serverless/"+id); err != nil {
			return gpu.DeleteResult{}, err
		}
	}
	return gpu.DeleteResult{}, nil
}

func (p *Provider) Target(_ context.Context, request gpu.TargetRequest) (gpu.Target, error) {
	if p.requestKey == "" {
		return gpu.Target{}, fmt.Errorf("%w: this daemon has no Runpod request key", gpu.ErrUnavailable)
	}
	if !hostPattern.MatchString(request.ResourceID) {
		return gpu.Target{}, fmt.Errorf("%w: runpod endpoint ID", gpu.ErrInvalid)
	}
	return gpu.Target{URL: p.target(request.ResourceID), Authorization: "Bearer " + p.requestKey, PrivateHeaders: "X-Runpod-"}, nil
}
