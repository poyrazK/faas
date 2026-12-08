package dataimport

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

	"github.com/onebox-faas/faas/pkg/api"
)

// RESTTarget is the RLS path (--as): rows go through the Data API with a
// server key acting as Subject, so the table's policies decide each one.
type RESTTarget struct {
	Target
	BaseURL   string
	ServerKey string
	Subject   string
	Client    *http.Client
}

// RESTOptions shape an import through the Data API. Batches stay within the
// API's row and request-size limits.
type RESTOptions struct {
	DryRun      bool
	BatchRows   int
	BatchBytes  int
	MaxFailures int
	SkipThrough int
	Committed   func(Batch) error
}

// ErrDryRunUnsupported means the API does not let a request roll back.
var ErrDryRunUnsupported = errors.New("this Data API cannot roll back requests, so --dry-run with --as is unavailable; enable file storage on it or run the dry run without --as")

// Post imports through the Data API. A real import stops at the first batch
// the API refuses. A dry run sends each batch with Prefer: tx=rollback and
// splits a refused batch in halves until it finds each refused row.
func Post(ctx context.Context, reader Reader, target RESTTarget, opts RESTOptions) (CopyResult, error) {
	result := CopyResult{LastLine: opts.SkipThrough, Failures: []Failure{}}
	size := func(r Record) (int, error) {
		encoded, err := json.Marshal(restRow(target.Columns, r))
		return len(encoded) + 1, err
	}
	errStop := errors.New("stop")
	err := Batches(reader, opts.BatchRows, opts.BatchBytes, opts.SkipThrough, size, func(batch Batch) error {
		if opts.DryRun {
			failures, err := locate(ctx, target, batch.Records, opts.MaxFailures-len(result.Failures))
			if err != nil {
				return err
			}
			result.Rows += len(batch.Records) - len(failures)
			result.Batches++
			result.LastLine = batch.LastLine()
			result.Failures = append(result.Failures, failures...)
			if len(result.Failures) >= opts.MaxFailures {
				result.Truncated = true
				return errStop
			}
			return nil
		}
		failure, err := send(ctx, target, batch.Records, false)
		if err != nil {
			return err
		}
		if failure != nil {
			result.Failures = append(result.Failures, *failure)
			return errStop
		}
		result.Rows += len(batch.Records)
		result.Batches++
		result.LastLine = batch.LastLine()
		if opts.Committed != nil {
			return opts.Committed(batch)
		}
		return nil
	})
	if errors.Is(err, errStop) {
		err = nil
	}
	return result, err
}

// locate finds the refused rows of a batch by halving it.
func locate(ctx context.Context, target RESTTarget, records []Record, budget int) ([]Failure, error) {
	if budget <= 0 || len(records) == 0 {
		return nil, nil
	}
	failure, err := send(ctx, target, records, true)
	if err != nil || failure == nil {
		return nil, err
	}
	if len(records) == 1 {
		failure.LastLine = 0
		return []Failure{*failure}, nil
	}
	half := len(records) / 2
	left, err := locate(ctx, target, records[:half], budget)
	if err != nil {
		return left, err
	}
	right, err := locate(ctx, target, records[half:], budget-len(left))
	failures := append(left, right...)
	if err == nil && len(failures) == 0 {
		// Each half loads alone but not together (a duplicate across them).
		return []Failure{*failure}, nil
	}
	return failures, err
}

func restRow(columns []string, r Record) map[string]any {
	row := make(map[string]any, len(columns))
	for _, c := range columns {
		row[c] = r.Values[c]
	}
	return row
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details string `json:"details"`
	Hint    string `json:"hint"`
}

// send posts one batch. A refusal comes back as a Failure over the batch's
// lines; transport errors and refusals of the whole import (a bad key, a
// missing table) come back as errors.
func send(ctx context.Context, target RESTTarget, records []Record, rollback bool) (*Failure, error) {
	rows := make([]map[string]any, len(records))
	for i, r := range records {
		rows[i] = restRow(target.Columns, r)
	}
	body, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	query := url.Values{"columns": {strings.Join(target.Columns, ",")}}
	prefer := []string{"return=minimal"}
	if len(target.UpsertOn) > 0 {
		query.Set("on_conflict", strings.Join(target.UpsertOn, ","))
		prefer = append(prefer, "resolution=merge-duplicates")
	}
	if rollback {
		// handling=strict refuses the request rather than ignore tx=rollback
		// and commit, on an API that does not allow the override.
		prefer = append(prefer, "tx=rollback", "handling=strict")
	}
	endpoint := strings.TrimRight(target.BaseURL, "/") + "/rest/v1/" + url.PathEscape(target.Table) + "?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+target.ServerKey)
	req.Header.Set("X-Gregale-Subject", target.Subject)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Profile", target.Schema)
	req.Header.Set("Prefer", strings.Join(prefer, ","))
	client := target.Client
	if client == nil {
		client = &http.Client{Timeout: api.DataAPIImportRequestTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send lines %d–%d: %w", records[0].Line, records[len(records)-1].Line, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil, nil
	}
	var problem apiError
	_ = json.Unmarshal(raw, &problem)
	if problem.Code == "PGRST122" {
		return nil, ErrDryRunUnsupported
	}
	message := problem.Message
	if message == "" {
		message = strings.TrimSpace(string(raw))
	}
	if problem.Details != "" {
		message += ": " + problem.Details
	}
	// A refusal that is about the request, not its rows, stops the import.
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusRequestEntityTooLarge || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, fmt.Errorf("the Data API answered %d %s: %s", resp.StatusCode, problem.Code, message)
	}
	return &Failure{Line: records[0].Line, LastLine: records[len(records)-1].Line, Code: problem.Code, Message: message}, nil
}
