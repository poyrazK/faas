package agenttests

import (
	"encoding/json"
	"testing"
)

func TestCompare(t *testing.T) {
	for name, tc := range map[string]struct{ before, after, want string }{
		"same":           {`{"a":1,"b":[1,2]}`, `{"b":[1,2],"a":1.0}`, `null`},
		"large number":   {`{"id":12345678901234567}`, `{"id":12345678901234568}`, `[{"pointer":"/id","before":12345678901234567,"after":12345678901234568}]`},
		"same exponent":  {`{"a":[1e3,-0]}`, `{"a":[1000,0]}`, `null`},
		"empty values":   {`{"a":{},"b":[],"c":null}`, `{"a":{},"b":[],"c":null}`, `null`},
		"value":          {`{"a":1}`, `{"a":2}`, `[{"pointer":"/a","before":1,"after":2}]`},
		"added, removed": {`{"a":1}`, `{"b":1}`, `[{"pointer":"/a","before":1},{"pointer":"/b","after":1}]`},
		"to null":        {`{"a":1}`, `{"a":null}`, `[{"pointer":"/a","before":1,"after":null}]`},
		"array item":     {`{"a":[1,{"x":1}]}`, `{"a":[1,{"x":2}]}`, `[{"pointer":"/a/1/x","before":1,"after":2}]`},
		"array length":   {`{"a":[1]}`, `{"a":[1,2]}`, `[{"pointer":"/a","before":[1],"after":[1,2]}]`},
		"escaped key":    {`{"a/b~c":1}`, `{"a/b~c":2}`, `[{"pointer":"/a~1b~0c","before":1,"after":2}]`},
		"type":           {`{"a":{}}`, `{"a":[]}`, `[{"pointer":"/a","before":{},"after":[]}]`},
		"no result now":  {`{"a":1}`, ``, `[{"pointer":"","before":{"a":1}}]`},
		"no result then": {``, `{"a":1}`, `[{"pointer":"","after":{"a":1}}]`},
		"none at all":    {``, ``, `null`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := json.Marshal(Compare(json.RawMessage(tc.before), json.RawMessage(tc.after)))
			if err != nil || string(got) != tc.want {
				t.Fatalf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}
