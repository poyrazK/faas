package api

// adr: 20261226090000 §3, 20261226110000 §1 — a call apid would refuse is
// refused before it is sent, and a batch's placeholders are checked filled in.

import "testing"

func TestValidateSandboxBrowserRunCalls(t *testing.T) {
	goal := func(url, goal string) SandboxBrowserRunRequest {
		return SandboxBrowserRunRequest{StartURL: url, SandboxDesktopRunRequest: SandboxDesktopRunRequest{Goal: goal,
			IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", Model: "m"}}
	}
	recipe := func(r SandboxDesktopRunRequest) SandboxBrowserRunRequest {
		return SandboxBrowserRunRequest{SandboxDesktopRunRequest: r}
	}
	withInputs := goal("https://shop.example.com", "price")
	withInputs.Inputs = map[string]string{"sku": "41"}
	for name, tc := range map[string]struct {
		run SandboxBrowserRunRequest
		ok  bool
	}{
		"a goal":                 {goal("https://shop.example.com", "price"), true},
		"no goal":                {goal("https://shop.example.com", ""), false},
		"a private page":         {goal("http://10.0.0.1/", "price"), false},
		"inputs, no recipe":      {withInputs, false},
		"a recipe":               {recipe(SandboxDesktopRunRequest{Recipe: "price", Inputs: map[string]string{"sku": "41"}, SkipAnswer: true}), true},
		"a recipe and a goal":    {recipe(SandboxDesktopRunRequest{Recipe: "price", Goal: "another"}), false},
		"a bad recipe name":      {recipe(SandboxDesktopRunRequest{Recipe: "Price!"}), false},
		"a recipe's empty input": {recipe(SandboxDesktopRunRequest{Recipe: "price", Inputs: map[string]string{"sku": " "}}), false},
	} {
		if problem := ValidateSandboxBrowserRunCall(&tc.run); (problem == "") != tc.ok {
			t.Errorf("%s: %q", name, problem)
		}
	}
	one := []map[string]string{{"sku": "blue mug/41"}}
	pages := func(urls ...string) (out []map[string]string) {
		for _, u := range urls {
			out = append(out, map[string]string{"page": u})
		}
		return out
	}
	for name, tc := range map[string]struct {
		batch SandboxBrowserRunBatchRequest
		ok    bool
	}{
		"a path":            {SandboxBrowserRunBatchRequest{Run: goal("https://shop.example.com/p/{{sku:path}}", "price of {{sku}}"), Inputs: one}, true},
		"a query":           {SandboxBrowserRunBatchRequest{Run: goal("https://shop.example.com/?q={{sku:query}}", "price of {{sku}}"), Inputs: one}, true},
		"not encoded":       {SandboxBrowserRunBatchRequest{Run: goal("https://shop.example.com/p/{{sku}}", "price of {{sku}}"), Inputs: one}, false},
		"whole pages":       {SandboxBrowserRunBatchRequest{Run: goal("{{page}}", "read it"), Inputs: pages("https://a.example.com/p", "https://b.example.com/")}, true},
		"a bad second page": {SandboxBrowserRunBatchRequest{Run: goal("{{page}}", "read it"), Inputs: pages("https://a.example.com/p", "shop")}, false},
		"a recipe":          {SandboxBrowserRunBatchRequest{Run: recipe(SandboxDesktopRunRequest{Recipe: "price"}), Inputs: one}, true},
		"no inputs":         {SandboxBrowserRunBatchRequest{Run: recipe(SandboxDesktopRunRequest{Recipe: "price"})}, false},
		"inputs in the run": {SandboxBrowserRunBatchRequest{Run: withInputs, Inputs: one}, false},
		"different names":   {SandboxBrowserRunBatchRequest{Run: recipe(SandboxDesktopRunRequest{Recipe: "price"}), Inputs: []map[string]string{{"a": "1"}, {"b": "1"}}}, false},
	} {
		if problem := ValidateSandboxBrowserRunBatchCall(tc.batch); (problem == "") != tc.ok {
			t.Errorf("batch, %s: %q", name, problem)
		}
	}
}
