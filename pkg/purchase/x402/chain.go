package x402

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// authorizationState is the selector of EIP-3009's
// authorizationState(address,bytes32).
const authorizationState = "0xe94a0102"

const chainAnswerMax = 1 << 20

var (
	noncePattern = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)
	errChain     = errors.New("x402: the network gave no usable answer")
)

// Chain reads a token's state from a node of its network, over JSON-RPC.
type Chain struct {
	URL    string
	Client *http.Client
}

// Settled reports whether the payer's authorization was used, and the time of
// the final block that says so. An unused one can still be used until a block
// is later than its validity.
func (c *Chain) Settled(ctx context.Context, asset, payer, nonce string) (used bool, at time.Time, err error) {
	if !addressPattern.MatchString(asset) || !addressPattern.MatchString(payer) || !noncePattern.MatchString(nonce) {
		return false, time.Time{}, fmt.Errorf("%w: the payment's address or nonce is malformed", errChain)
	}
	var block struct {
		Number    string `json:"number"`
		Timestamp string `json:"timestamp"`
	}
	// A final block cannot be undone, so a price that is given back because
	// of it stays unspent.
	if err := c.call(ctx, "eth_getBlockByNumber", []any{"finalized", false}, &block); err != nil {
		return false, time.Time{}, err
	}
	seconds, err := strconv.ParseInt(strings.TrimPrefix(block.Timestamp, "0x"), 16, 64)
	if err != nil || block.Number == "" {
		return false, time.Time{}, fmt.Errorf("%w: its final block has no time", errChain)
	}
	data := authorizationState + strings.Repeat("0", 24) + strings.ToLower(payer[2:]) + strings.ToLower(nonce[2:])
	var word string
	if err := c.call(ctx, "eth_call", []any{map[string]string{"to": asset, "data": data}, block.Number}, &word); err != nil {
		return false, time.Time{}, err
	}
	switch word {
	case "0x" + strings.Repeat("0", 63) + "1":
		return true, time.Unix(seconds, 0), nil
	case "0x" + strings.Repeat("0", 64):
		return false, time.Unix(seconds, 0), nil
	}
	return false, time.Time{}, fmt.Errorf("%w: the token did not answer yes or no", errChain)
}

func (c *Chain) call(ctx context.Context, method string, params []any, out any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return fmt.Errorf("encode %s: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build %s: %w", method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Client.Do(req)
	if err != nil {
		return fmt.Errorf("send %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, chainAnswerMax)).Decode(&answer); err != nil {
		return fmt.Errorf("%w: %s answered %d: %w", errChain, method, resp.StatusCode, err)
	}
	if answer.Error != nil || resp.StatusCode != http.StatusOK || len(answer.Result) == 0 || string(answer.Result) == "null" {
		return fmt.Errorf("%w: %s answered %d", errChain, method, resp.StatusCode)
	}
	if err := json.Unmarshal(answer.Result, out); err != nil {
		return fmt.Errorf("%w: %s: %w", errChain, method, err)
	}
	return nil
}
