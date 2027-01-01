package api

import (
	"reflect"
	"strings"
	"testing"
)

func TestSandboxJobMatrixValidate(t *testing.T) {
	values := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "v" + strings.Repeat("1", i)
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		matrix SandboxJobMatrix
		ok     bool
	}{
		{"none", nil, true},
		{"versions", SandboxJobMatrix{"NODE": {"20", "22.1", "lts/iron"}}, true},
		{"most combinations", SandboxJobMatrix{"A": {"1", "2", "3", "4"}, "B": {"1", "2", "3", "4"}}, true},
		{"too many combinations", SandboxJobMatrix{"A": {"1", "2", "3", "4"}, "B": values(5)}, false},
		{"too many variables", SandboxJobMatrix{"A": {"1"}, "B": {"1"}, "C": {"1"}, "D": {"1"}}, false},
		{"no values", SandboxJobMatrix{"A": {}}, false},
		{"repeated value", SandboxJobMatrix{"A": {"1", "1"}}, false},
		{"empty value", SandboxJobMatrix{"A": {""}}, false},
		{"separator in a value", SandboxJobMatrix{"A": {"1,B=2"}}, false},
		{"space in a value", SandboxJobMatrix{"A": {"a b"}}, false},
		{"bad name", SandboxJobMatrix{"NODE-VERSION": {"20"}}, false},
		{"platform name", SandboxJobMatrix{PlatformRegionEnv: {"eu"}}, false},
		{"long combination", SandboxJobMatrix{"A": {strings.Repeat("a", SandboxJobMatrixLabelMaxBytes)}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if prob := (SandboxJobTrigger{Repository: "acme/api", Matrix: tc.matrix}).Validate(); (prob == nil) != tc.ok {
				t.Fatalf("Validate() = %v, want ok %v", prob, tc.ok)
			}
		})
	}
}

func TestSandboxJobMatrixCombinations(t *testing.T) {
	if got := SandboxJobMatrix(nil).Combinations(); !reflect.DeepEqual(got, []string{""}) {
		t.Fatalf("no matrix gives %q", got)
	}
	got := SandboxJobMatrix{"SHARD": {"1", "2"}, "NODE": {"20", "22"}}.Combinations()
	if want := []string{"NODE=20,SHARD=1", "NODE=20,SHARD=2", "NODE=22,SHARD=1", "NODE=22,SHARD=2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if values := SandboxJobMatrixValues(got[1]); !reflect.DeepEqual(values, map[string]string{"NODE": "20", "SHARD": "2"}) {
		t.Fatalf("values %v", values)
	}
	if SandboxJobMatrixValues("") != nil {
		t.Fatal("an empty combination has values")
	}
}
