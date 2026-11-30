// s3-bucket-recovery copies bounded, explicitly opted-in buckets to and from immutable snapshot keys.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/onebox-faas/faas/pkg/api"
)

type bucket struct {
	endpoint string
	region   string
	name     string
}

type limits struct {
	objects int
	bytes   int64
}

type store struct {
	bucket string
	*s3.Client
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, output io.Writer) error {
	if len(args) == 0 || args[0] != "backup" && args[0] != "restore" {
		return errors.New("usage: s3-bucket-recovery backup|restore [flags]")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	var primary, vault bucket
	fs.StringVar(&primary.endpoint, "primary-endpoint", "", "HTTPS endpoint of the source or restore bucket")
	fs.StringVar(&primary.region, "primary-region", "us-east-1", "signing region for the primary bucket")
	fs.StringVar(&primary.name, "primary-bucket", "", "explicit source or fresh restore bucket")
	fs.StringVar(&vault.endpoint, "vault-endpoint", "", "HTTPS endpoint of the off-provider backup bucket")
	fs.StringVar(&vault.region, "vault-region", "", "signing region for the backup bucket")
	fs.StringVar(&vault.name, "vault-bucket", "", "backup bucket with retention and restricted credentials")
	snapshot := fs.String("snapshot", "", "snapshot ID from a successful backup (restore only)")
	bounds := limits{}
	fs.IntVar(&bounds.objects, "max-objects", 1000, "maximum number of objects")
	fs.Int64Var(&bounds.bytes, "max-bytes", 1<<30, "maximum total snapshot bytes")
	timeout := fs.Duration("timeout", 30*time.Minute, "whole-run timeout")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || bounds.objects < 1 || bounds.objects > 10000 || bounds.bytes < 1 || *timeout <= 0 {
		return errors.New("invalid recovery bounds or arguments")
	}
	if args[0] == "restore" {
		if !validSnapshotID(*snapshot) {
			return errors.New("restore requires a snapshot ID from a successful backup")
		}
	} else {
		if *snapshot != "" {
			return errors.New("backup generates its own snapshot ID")
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return fmt.Errorf("generate snapshot ID: %w", err)
		}
		*snapshot = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(id[:])
	}
	p, err := openStore(primary, "GREGALE_S3_PRIMARY_")
	if err != nil {
		return fmt.Errorf("primary: %w", err)
	}
	v, err := openStore(vault, "GREGALE_S3_VAULT_")
	if err != nil {
		return fmt.Errorf("vault: %w", err)
	}
	primaryURL, _ := url.Parse(primary.endpoint)
	vaultURL, _ := url.Parse(vault.endpoint)
	if strings.EqualFold(primaryURL.Hostname(), vaultURL.Hostname()) ||
		os.Getenv("GREGALE_S3_PRIMARY_ACCESS_KEY_ID") == os.Getenv("GREGALE_S3_VAULT_ACCESS_KEY_ID") {
		return errors.New("primary and off-provider vault require different endpoint hosts and access keys")
	}

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	start := time.Now().UTC()
	report := recoveryReport{SnapshotID: *snapshot, StartedAt: start}
	switch args[0] {
	case "backup":
		report.Objects, report.Bytes, err = backup(ctx, p, v, *snapshot, bounds)
	case "restore":
		report.Objects, report.Bytes, err = restore(ctx, v, p, *snapshot, bounds)
	}
	if err != nil {
		return fmt.Errorf("%s snapshot %s: %w", args[0], *snapshot, err)
	}
	report.CompletedAt = time.Now().UTC()
	report.DurationMilliseconds = report.CompletedAt.Sub(start).Milliseconds()
	return json.NewEncoder(output).Encode(report)
}

func openStore(config bucket, prefix string) (store, error) {
	u, err := url.Parse(config.endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		config.region == "" || config.name == "" || strings.ContainsAny(config.name, "/\\\r\n") {
		return store{}, errors.New("an HTTPS endpoint origin, signing region, and bucket name are required")
	}
	access, secret := os.Getenv(prefix+"ACCESS_KEY_ID"), os.Getenv(prefix+"SECRET_ACCESS_KEY")
	if access == "" || secret == "" {
		return store{}, fmt.Errorf("set %sACCESS_KEY_ID and %sSECRET_ACCESS_KEY", prefix, prefix)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	client := s3.New(s3.Options{
		BaseEndpoint: aws.String(u.Scheme + "://" + u.Host),
		Region:       config.region,
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider(access, secret, os.Getenv(prefix+"SESSION_TOKEN")),
		HTTPClient: &http.Client{
			Timeout:       api.ObjectTransferTimeout,
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		RetryMaxAttempts:           1,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return store{bucket: config.name, Client: client}, nil
}
