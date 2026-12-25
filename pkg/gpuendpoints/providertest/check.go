// Package providertest checks that a GPU endpoint adapter keeps the promises
// the lifecycle relies on. Check runs against a fake in unit tests and against
// a real account when a provider is qualified, where it costs GPU time.
package providertest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	gpu "github.com/onebox-faas/faas/pkg/gpuendpoints"
)

// Options tune Check for the provider under test.
type Options struct {
	Spec gpu.Spec
	// Ready, Stop and Usage bound each wait. Usage is the lifecycle's own
	// limit: an adapter slower than it would have its endpoints suspended.
	Ready, Stop, Usage time.Duration
	Poll               time.Duration
	Client             *http.Client
	Sleep              func(time.Duration)
	Now                func() time.Time
}

// Report holds what a qualification measures.
type Report struct {
	ColdStart  time.Duration
	Stop       time.Duration
	UsageDelay time.Duration
	Usage      gpu.Usage
}

// Check creates one endpoint, calls it, stops it and deletes it. It always
// tries to delete, and joins that failure to the result.
func Check(ctx context.Context, provider gpu.Provider, options Options) (report Report, err error) {
	c := &checker{provider: provider, options: options, id: uuid.NewString()}
	if err := provider.Capabilities().Validate(); err != nil {
		return report, fmt.Errorf("capabilities: %w", err)
	}
	if err := provider.Capabilities().Supports(options.Spec); err != nil {
		return report, fmt.Errorf("the test specification: %w", err)
	}
	started := options.Now()
	deleted := false
	defer func() {
		if !deleted {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), options.Stop+time.Minute)
			defer cancel()
			err = errors.Join(err, c.delete(cleanup))
		}
	}()
	if err := c.create(ctx); err != nil {
		return report, err
	}
	if report.ColdStart, err = c.call(ctx); err != nil {
		return report, err
	}
	if report.Stop, err = c.suspend(ctx); err != nil {
		return report, err
	}
	if err := c.delete(ctx); err != nil {
		return report, err
	}
	deleted = true
	report.Usage, report.UsageDelay, err = c.finalUsage(ctx, started)
	return report, err
}

type checker struct {
	provider gpu.Provider
	options  Options
	id       string
	resource string
}

func (c *checker) apply(ctx context.Context, resource string, generation int64, suspended bool) (gpu.Observation, error) {
	return c.provider.Apply(ctx, gpu.ApplyRequest{EndpointID: c.id, ResourceID: resource, Generation: generation, Spec: c.options.Spec, Suspended: suspended})
}

// create applies twice without naming the resource, as happens after a lost
// answer. Both must be the same resource.
func (c *checker) create(ctx context.Context) error {
	first, err := c.apply(ctx, "", 1, false)
	if err != nil {
		return fmt.Errorf("create: %w", err)
	}
	c.resource = first.ResourceID
	again, err := c.apply(ctx, "", 1, false)
	if err != nil {
		return fmt.Errorf("repeat the create: %w", err)
	}
	if first.ResourceID == "" || again.ResourceID != first.ResourceID {
		return fmt.Errorf("a repeated create made %q beside %q", again.ResourceID, first.ResourceID)
	}
	return c.ready(ctx, 1, false)
}

func (c *checker) ready(ctx context.Context, generation int64, suspended bool) error {
	_, err := c.wait(ctx, c.options.Ready, func() (bool, error) {
		seen, err := c.apply(ctx, c.resource, generation, suspended)
		if err != nil {
			return false, fmt.Errorf("apply generation %d: %w", generation, err)
		}
		return seen.Status == gpu.ProviderReady && seen.Generation >= generation, nil
	})
	return err
}

// call sends a request to the health path until the container answers.
func (c *checker) call(ctx context.Context) (time.Duration, error) {
	target, err := c.provider.Target(ctx, gpu.TargetRequest{EndpointID: c.id, ResourceID: c.resource})
	if err != nil {
		return 0, fmt.Errorf("target: %w", err)
	}
	if !strings.HasPrefix(target.URL, "https://") {
		return 0, errors.New("the target is not https")
	}
	return c.wait(ctx, c.options.Ready, func() (bool, error) { return c.answers(ctx, target, true) })
}

func (c *checker) answers(ctx context.Context, target gpu.Target, authorized bool) (bool, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(target.URL, "/")+c.options.Spec.HealthPath, nil)
	if err != nil {
		return false, errors.New("the target is not a URL")
	}
	if authorized && target.Authorization != "" {
		request.Header.Set("Authorization", target.Authorization)
	}
	response, err := c.options.Client.Do(request)
	if err != nil {
		return false, ctx.Err() // not reachable yet
	}
	_ = response.Body.Close()
	return response.StatusCode < 300, nil
}

// suspend must end running workers and refuse new ones.
func (c *checker) suspend(ctx context.Context) (time.Duration, error) {
	target, err := c.provider.Target(ctx, gpu.TargetRequest{EndpointID: c.id, ResourceID: c.resource})
	if err != nil {
		return 0, fmt.Errorf("target: %w", err)
	}
	if open, err := c.answers(ctx, target, false); err != nil || open {
		return 0, errors.Join(err, errors.New("the container answers a caller without the provider credential"))
	}
	begin := c.options.Now()
	if err := c.ready(ctx, 2, true); err != nil {
		return 0, fmt.Errorf("suspend: %w", err)
	}
	_, err = c.wait(ctx, c.options.Stop, func() (bool, error) {
		answers, err := c.answers(ctx, target, true)
		return !answers, err
	})
	if err != nil {
		return 0, fmt.Errorf("a suspended endpoint still answers: %w", err)
	}
	return c.options.Now().Sub(begin), nil
}

// delete works without the resource ID, as after a lost create, and twice.
func (c *checker) delete(ctx context.Context) error {
	for range 2 {
		_, err := c.wait(ctx, c.options.Stop, func() (bool, error) {
			result, err := c.provider.Delete(ctx, gpu.DeleteRequest{EndpointID: c.id})
			return result.Gone, err
		})
		if err != nil {
			return fmt.Errorf("delete by endpoint ID: %w", err)
		}
	}
	if c.resource == "" {
		return nil
	}
	if _, err := c.apply(ctx, c.resource, 3, true); !errors.Is(err, gpu.ErrGone) {
		return fmt.Errorf("applying a deleted resource answered %w, want ErrGone", errors.Join(err, errNotGone))
	}
	return nil
}

var errNotGone = errors.New("the resource as if it existed")

// finalUsage waits until usage is final after deletion, and expects some: the
// container did answer.
func (c *checker) finalUsage(ctx context.Context, started time.Time) (gpu.Usage, time.Duration, error) {
	stopped := c.options.Now()
	var usage gpu.Usage
	delay, err := c.wait(ctx, c.options.Usage, func() (bool, error) {
		var err error
		usage, err = c.provider.Usage(ctx, gpu.UsageRequest{EndpointID: c.id, ResourceIDs: []string{c.resource}, Start: started.Truncate(time.Hour), End: stopped})
		return !usage.CompleteThrough.Before(stopped), err
	})
	if err != nil {
		return usage, delay, fmt.Errorf("usage after delete: %w", err)
	}
	if limit := stopped.Sub(started).Milliseconds() * int64(c.options.Spec.MaxWorkers); usage.GPUMilliseconds <= 0 || usage.GPUMilliseconds > limit {
		return usage, delay, fmt.Errorf("usage is %d ms, want above 0 and at most %d", usage.GPUMilliseconds, limit)
	}
	return usage, delay, nil
}

func (c *checker) wait(ctx context.Context, limit time.Duration, done func() (bool, error)) (time.Duration, error) {
	begin := c.options.Now()
	for {
		ok, err := done()
		elapsed := c.options.Now().Sub(begin)
		if err != nil || ok {
			return elapsed, err
		}
		if elapsed >= limit {
			return elapsed, fmt.Errorf("not done after %s", limit)
		}
		if ctx.Err() != nil {
			return elapsed, ctx.Err()
		}
		c.options.Sleep(c.options.Poll)
	}
}
