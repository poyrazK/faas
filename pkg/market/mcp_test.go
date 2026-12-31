// adr: 20261224104108

package market

import (
	"encoding/json"
	"testing"
)

func TestMCPAnswer(t *testing.T) {
	const result = `{"jsonrpc":"2.0","id":"c","result":{"content":[]}}`
	const progress = `{"jsonrpc":"2.0","method":"notifications/progress","params":{}}`
	for name, tc := range map[string]struct{ response, result, refusal string }{
		"JSON":              {result, `{"content":[]}`, ""},
		"error":             {`{"jsonrpc":"2.0","id":"c","error":{"code":-32602}}`, "", `{"code":-32602}`},
		"another call":      {`{"jsonrpc":"2.0","id":"d","result":{}}`, "", ""},
		"null result":       {`{"jsonrpc":"2.0","id":"c","result":null}`, "", ""},
		"batch":             {"[" + result + "]", "", ""},
		"stream":            {"event: message\ndata: " + progress + "\n\nid: 2\ndata: " + result + "\n\n", `{"content":[]}`, ""},
		"stream, CRLF":      {"data:" + result + "\r\n\r\n", `{"content":[]}`, ""},
		"stream, two lines": {"data: {\"jsonrpc\":\"2.0\",\"id\":\"c\",\ndata: \"result\":{\"content\":[]}}\n\n", `{"content":[]}`, ""},
		"stream, cut off":   {"data: " + result + "\n", "", ""},
		"server's question": {"data: {\"id\":\"c\",\"method\":\"elicitation/create\"}\n\n", "", ""},
		"nothing":           {"", "", ""},
	} {
		if got, refusal := MCPAnswer([]byte(tc.response), json.RawMessage(`"c"`)); string(got) != tc.result || string(refusal) != tc.refusal {
			t.Errorf("%s: result %s, refusal %s", name, got, refusal)
		}
	}
}
