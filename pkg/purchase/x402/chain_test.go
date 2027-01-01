// adr: 20261231203032

package x402

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/sha3"
)

func TestChainSettled(t *testing.T) {
	h := sha3.NewLegacyKeccak256()
	_, _ = h.Write([]byte("authorizationState(address,bytes32)"))
	if got := "0x" + hex.EncodeToString(h.Sum(nil)[:4]); got != authorizationState {
		t.Fatalf("the selector is %s, not %s", got, authorizationState)
	}
	const payer = "0x857B06519E91e3A54538791bDbb0E22373e36b66"
	nonce := "0x" + strings.Repeat("Ab", 32)
	word := func(last string) string { return `"0x` + strings.Repeat("0", 63) + last + `"` }
	for name, tc := range map[string]struct {
		block, answer string
		used, fails   bool
	}{
		"used":           {block: `{"number":"0x10","timestamp":"0x6774a000"}`, answer: word("1"), used: true},
		"unused":         {block: `{"number":"0x10","timestamp":"0x6774a000"}`, answer: word("0")},
		"no final block": {block: `null`, fails: true},
		"no time":        {block: `{"number":"0x10"}`, fails: true},
		"no contract":    {block: `{"number":"0x10","timestamp":"0x6774a000"}`, answer: `"0x"`, fails: true},
		"odd answer":     {block: `{"number":"0x10","timestamp":"0x6774a000"}`, answer: word("2"), fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var call struct {
					Method string            `json:"method"`
					Params []json.RawMessage `json:"params"`
				}
				body, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(body, &call); err != nil {
					t.Error(err)
				}
				if call.Method == "eth_getBlockByNumber" {
					if string(call.Params[0]) != `"finalized"` {
						t.Errorf("asked for block %s", call.Params[0])
					}
					_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":`+tc.block+`}`)
					return
				}
				var in struct{ To, Data string }
				_ = json.Unmarshal(call.Params[0], &in)
				want := authorizationState + strings.Repeat("0", 24) + strings.ToLower(payer[2:]) + strings.Repeat("ab", 32)
				if in.To != tokens[1].Asset || in.Data != want || string(call.Params[1]) != `"0x10"` {
					t.Errorf("called %+v at %s", in, call.Params[1])
				}
				_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":`+tc.answer+`}`)
			}))
			defer srv.Close()
			used, at, err := (&Chain{URL: srv.URL, Client: srv.Client()}).Settled(t.Context(), tokens[1].Asset, payer, nonce)
			if (err != nil) != tc.fails || used != tc.used || !tc.fails && at.Unix() != 0x6774a000 {
				t.Fatalf("used %v at %v, %v", used, at, err)
			}
		})
	}
	if _, _, err := (&Chain{URL: "http://127.0.0.1:1", Client: http.DefaultClient}).Settled(t.Context(), tokens[1].Asset, payer, "0x1"); err == nil {
		t.Fatal("a malformed nonce was looked up")
	}
}
