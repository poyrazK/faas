package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type objectStorageHeadroom struct {
	Region string `json:"region"`
	// Pool is "versioned" for the region's always-versioned backends
	// (ADR-20261220081023); empty for the pool plain buckets use.
	Pool     string                  `json:"pool,omitempty"`
	Full     bool                    `json:"full"`
	Backends []objectBackendHeadroom `json:"backends"`
}

type objectBackendHeadroom struct {
	ID        string `json:"id"`
	Used      int64  `json:"used"`
	Limit     *int64 `json:"limit"`
	Remaining *int64 `json:"remaining"`
}

type objectPlacementCounter interface {
	ObjectBucketPlacementCounts(context.Context, string, []string) (map[string]state.ObjectBucketPlacementCount, error)
}

func runObjectStorageHeadroom(args []string) error {
	fs := flag.NewFlagSet("object-storage headroom", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dsn := fs.String("pg-dsn", "", "PostgreSQL DSN")
	dbEnv := fs.String("db-env", "", "systemd env file containing DATABASE_URL")
	config := fs.String("config", defaultObjectStorageConfig, "object storage provider registry JSON")
	providerEnv := fs.String("provider-env", defaultObjectStorageProviderEnv, "provider credential env file")
	jsonOut := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	registry, err := loadOperatorObjectStorage(*config, *providerEnv)
	if err != nil {
		return err
	}
	pool, err := openFleetSealPool(*dsn, *dbEnv)
	if err != nil {
		return err
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	regions, err := readObjectStorageHeadroom(ctx, registry, state.NewPgStore(pool))
	if err != nil {
		return err
	}
	if *jsonOut || jsonOutput {
		return json.NewEncoder(osStdout).Encode(regions)
	}
	for _, region := range regions {
		label := region.Region
		if region.Pool != "" {
			label += " (" + region.Pool + ")"
		}
		for _, backend := range region.Backends {
			capacity := "no configured limit"
			if backend.Limit != nil {
				capacity = strconv.FormatInt(*backend.Limit, 10) + " limit, " + strconv.FormatInt(*backend.Remaining, 10) + " remaining"
			}
			if _, err := fmt.Fprintf(osStdout, "%s %s: %d used, %s\n", label, backend.ID, backend.Used, capacity); err != nil {
				return err
			}
		}
		if region.Full {
			if _, err := fmt.Fprintf(osStdout, "%s: new bucket placement is full\n", label); err != nil {
				return err
			}
		}
	}
	return nil
}

func readObjectStorageHeadroom(ctx context.Context, registry *objectstorage.Registry, store objectPlacementCounter) ([]objectStorageHeadroom, error) {
	backends := registry.Backends()
	ids := make([]string, 0, len(backends))
	for _, backend := range backends {
		ids = append(ids, backend.ID)
	}
	counts, err := store.ObjectBucketPlacementCounts(ctx, "", ids)
	if err != nil {
		return nil, fmt.Errorf("count placed buckets: %w", err)
	}
	regions := registry.Regions()
	report := make([]objectStorageHeadroom, 0, len(regions))
	for _, name := range regions {
		backends, err := registry.Placements(name)
		if err != nil {
			return nil, err
		}
		report = append(report, poolHeadroom(name, "", backends, counts))
		if versioned := registry.VersionedPlacements(name); len(versioned) > 0 {
			report = append(report, poolHeadroom(name, "versioned", versioned, counts))
		}
	}
	return report, nil
}

func poolHeadroom(name, pool string, backends []objectstorage.Backend, counts map[string]state.ObjectBucketPlacementCount) objectStorageHeadroom {
	region := objectStorageHeadroom{Region: name, Pool: pool, Full: true}
	for _, backend := range backends {
		used := counts[backend.ID].Buckets
		entry := objectBackendHeadroom{ID: backend.ID, Used: used}
		if backend.MaxBuckets > 0 {
			limit := backend.MaxBuckets
			remaining := max(0, limit-used)
			entry.Limit, entry.Remaining = &limit, &remaining
		}
		if entry.Remaining == nil || *entry.Remaining > 0 {
			region.Full = false
		}
		region.Backends = append(region.Backends, entry)
	}
	return region
}
