package intake

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
)

// maxMessages bounds how many numbered messages of a span are read.
const maxMessages = 1_000

// messages joins the numbered attributes of a group, such as
// gen_ai.prompt.0.role and gen_ai.prompt.0.content, in order.
func (a attrs) messages(group string) string {
	type message struct {
		role string
		text []string
	}
	byIndex := map[int]*message{}
	for _, key := range a.under(group + ".") {
		number, field, _ := strings.Cut(strings.TrimPrefix(key, group+"."), ".")
		index, err := strconv.Atoi(number)
		text := valueText(a[key])
		if err != nil || index < 0 || index >= maxMessages || text == "" || strings.HasSuffix(field, "finish_reason") {
			continue
		}
		m := byIndex[index]
		if m == nil {
			m = &message{}
			byIndex[index] = m
		}
		if field == "role" || field == "message.role" {
			m.role = text
		} else {
			m.text = append(m.text, text)
		}
	}
	var out strings.Builder
	for index := range maxMessages {
		m := byIndex[index]
		if m == nil {
			continue
		}
		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		if m.role != "" {
			out.WriteString(m.role + ": ")
		}
		out.WriteString(strings.Join(m.text, "\n"))
	}
	return out.String()
}

func (a attrs) under(prefix string) []string {
	var keys []string
	for key := range a {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// valueText is a string as it is, and anything else as JSON.
func valueText(v *commonpb.AnyValue) string {
	if v == nil || v.GetValue() == nil {
		return ""
	}
	if s, ok := v.GetValue().(*commonpb.AnyValue_StringValue); ok {
		return s.StringValue
	}
	raw, err := json.Marshal(plain(v, 0))
	if err != nil || string(raw) == "null" {
		return ""
	}
	return string(raw)
}

// maxDepth is how deep a nested value is read.
const maxDepth = 16

func plain(v *commonpb.AnyValue, depth int) any {
	if depth > maxDepth {
		return nil
	}
	switch value := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return value.StringValue
	case *commonpb.AnyValue_BoolValue:
		return value.BoolValue
	case *commonpb.AnyValue_IntValue:
		return value.IntValue
	case *commonpb.AnyValue_DoubleValue:
		return value.DoubleValue
	case *commonpb.AnyValue_ArrayValue:
		out := make([]any, 0, len(value.ArrayValue.GetValues()))
		for _, item := range value.ArrayValue.GetValues() {
			out = append(out, plain(item, depth+1))
		}
		return out
	case *commonpb.AnyValue_KvlistValue:
		out := map[string]any{}
		for _, kv := range value.KvlistValue.GetValues() {
			out[kv.GetKey()] = plain(kv.GetValue(), depth+1)
		}
		return out
	}
	return nil // bytes are file data
}
