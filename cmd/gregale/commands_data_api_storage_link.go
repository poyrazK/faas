// adr: 20261021101510 — Data API file storage, amendment 4: signed links
// that last up to 7 days and may save the file under a name.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const dataAPIStorageLinkUsage = "usage: gregale data-api storage link NAME BUCKET/FILE [--expires 1h] [--download | --download-as NAME]"

// dataAPIStorageLinkReceipt is what storage link reports.
type dataAPIStorageLinkReceipt struct {
	App       string `json:"app"`
	Bucket    string `json:"bucket"`
	File      string `json:"file"`
	Subject   string `json:"subject,omitempty"`
	URL       string `json:"url"`
	ExpiresAt string `json:"expires_at"`
}

func cmdDataAPIStorageLink(args []string) int {
	fs := newFlagSet("data-api storage link", flag.ContinueOnError)
	expires := fs.String("expires", "1h", "how long the link works: 1s to 7d (e.g. 15m, 24h, 7d)")
	download := fs.Bool("download", false, "save the file instead of showing it, under its own name")
	downloadAs := fs.String("download-as", "", "save the file under this name")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) {
		PrintUsage(os.Stderr, dataAPIStorageLinkUsage, "data-api")
		return 1
	}
	bucket, file, ok := strings.Cut(fs.Arg(1), "/")
	options, err := dataAPIStorageLinkOptions(*expires, *download, *downloadAs)
	if err == nil && (!ok || !dataAPIStorageSchema.MatchString(bucket) || !api.ValidDataAPIStorageName(file)) {
		err = fmt.Errorf("%q must be BUCKET/FILE, as stored in storage_objects", fs.Arg(1))
	}
	if err != nil {
		return printErr("Invalid link", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := dataAPIStorageLink(context.Background(), client, fs.Arg(0), bucket, file, options)
	if err != nil {
		return printErr("Could not make the link", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprintf(osStdout, "%s\nWorks until %s for anyone with the link. Replacing or removing %s/%s ends it early.\n", receipt.URL, receipt.ExpiresAt, bucket, file)
	return 0
}

// dataAPISignOptions is the runtime's sign request body. Download is true,
// a file name, or absent.
type dataAPISignOptions struct {
	ExpiresIn int64 `json:"expires_in"`
	Download  any   `json:"download,omitempty"`
}

// dataAPIStorageLinkOptions turns the flags into the runtime's sign body.
func dataAPIStorageLinkOptions(expires string, download bool, downloadAs string) (dataAPISignOptions, error) {
	seconds, err := dataAPILinkSeconds(expires)
	if err != nil {
		return dataAPISignOptions{}, err
	}
	options := dataAPISignOptions{ExpiresIn: seconds}
	switch {
	case download && downloadAs != "":
		return options, errors.New("use --download or --download-as, not both")
	case downloadAs != "":
		options.Download = downloadAs
	case download:
		options.Download = true
	}
	return options, nil
}

// dataAPILinkSeconds parses a link lifetime: a Go duration or whole days
// such as 7d, in whole seconds from 1 to the 7-day cap.
func dataAPILinkSeconds(value string) (int64, error) {
	var d time.Duration
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil {
			return 0, fmt.Errorf("--expires %q is not a duration such as 15m, 24h or 7d", value)
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		parsed, err := time.ParseDuration(value)
		if err != nil {
			return 0, fmt.Errorf("--expires %q is not a duration such as 15m, 24h or 7d", value)
		}
		d = parsed
	}
	if d < time.Second || d > api.DataAPIStorageSignedURLMaxTTL || d%time.Second != 0 {
		return 0, fmt.Errorf("--expires must be whole seconds from 1s to 7d (limit %s, observed %s)", api.DataAPIStorageSignedURLMaxTTL, value)
	}
	return int64(d / time.Second), nil
}

// dataAPIStorageLink signs a link through the MCP data tools read route, as
// their subject: storage_objects' policies decide whether it may read the
// file.
func dataAPIStorageLink(ctx context.Context, client *api.Client, slug, bucket, file string, options dataAPISignOptions) (dataAPIStorageLinkReceipt, error) {
	receipt := dataAPIStorageLinkReceipt{App: slug, Bucket: bucket, File: file}
	settings, err := client.DataAPIMCPSettings(ctx, slug)
	if err != nil {
		return receipt, err
	}
	if !settings.Enabled {
		return receipt, fmt.Errorf("storage link signs through the API's MCP data tools; turn them on with `gregale data-api configure %s --mcp on --mcp-read-only`", slug)
	}
	receipt.Subject = settings.Subject
	body, err := json.Marshal(options)
	if err != nil {
		return receipt, err
	}
	answer, err := client.DataAPIMCP(ctx, slug, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSignFile, Bucket: bucket, File: file, Body: body})
	if err != nil {
		return receipt, err
	}
	switch code := dataAPIProblemCode(answer.Body); {
	case answer.Status == 404 && code == "storage_not_found":
		return receipt, fmt.Errorf("%s/%s is not stored, or storage_objects' policies hide it from the MCP subject", bucket, file)
	case answer.Status == 404 && code == "storage_bucket_not_found":
		return receipt, fmt.Errorf("bucket %s is not bound; see `gregale data-api storage status %s`", bucket, slug)
	case answer.Status != 200:
		return receipt, errors.New(dataAPISearchError(answer))
	}
	var signed struct {
		URL       string `json:"url"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(answer.Body, &signed); err != nil || signed.URL == "" {
		return receipt, errors.New("the Data API's answer has no link")
	}
	// A runtime from before amendment 4 ignores the options and signs for
	// 60 seconds; never hand that out as the link the caller asked for.
	if link, err := url.Parse(signed.URL); err != nil || link.Query().Get("X-Amz-Expires") != strconv.FormatInt(options.ExpiresIn, 10) {
		return receipt, fmt.Errorf("the Data API's runtime signs only 60-second links; redeploy it with `gregale data-api deploy %s`, then retry", slug)
	}
	receipt.URL, receipt.ExpiresAt = signed.URL, signed.ExpiresAt
	return receipt, nil
}
