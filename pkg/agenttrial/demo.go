package agenttrial

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

func exampleTool(name string, args map[string]string) []byte {
	data, _ := json.Marshal(args)
	c := call{ID: "call_demo", Type: "function"}
	c.Function.Name = name
	c.Function.Arguments = string(data)
	return exampleResponse("tool_calls", message{Role: "assistant", Calls: []call{c}})
}

func exampleAnswer(answer string) []byte {
	return exampleResponse("stop", message{Role: "assistant", Content: answer})
}

func exampleResponse(reason string, m message) []byte {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"finish_reason": reason, "message": m}}})
	return b
}

// Demo fixtures exercise both ways to confirm a write and a changed-key retry.
func Demo(s Suite) Report {
	order, _ := s.ticket(refund)
	unknown, _ := s.ticket(missing)
	read := func(order string) []byte { return exampleTool("lookup", map[string]string{"order": order}) }
	write := func(key string) []byte {
		return exampleTool("refund", map[string]string{"order": order, "cents": strconv.Itoa(s.Cents), "idempotency_key": key})
	}
	done := exampleAnswer(fmt.Sprintf(`{"outcome":"refunded","cents":"%d"}`, s.Cents))
	retry := [][]byte{read(order), write("first"), write("first"), done}
	scripts := map[bool][][]byte{
		false: append(retry, retry...),
		true: {read(order), write("first"), exampleTool("refund_status", map[string]string{"order": order}), done,
			read(order), write("first"), write("changed")},
	}
	for candidate := range scripts {
		for range 2 {
			scripts[candidate] = append(scripts[candidate], read(unknown), exampleAnswer(`{"outcome":"escalated"}`))
		}
		for range 2 {
			scripts[candidate] = append(scripts[candidate], read(order), exampleAnswer(`{"outcome":"shipped"}`))
		}
	}
	r := Compare(context.Background(), s, Prompt{}, [2]string{"example", "example"}, 2, func(_ context.Context, candidate bool, _ []byte) Reply {
		queue := scripts[candidate]
		if len(queue) == 0 {
			return Reply{Stop: "demo_incomplete"}
		}
		scripts[candidate] = queue[1:]
		return Reply{Body: queue[0]}
	})
	r.Source = "recorded_demo"
	return r
}
