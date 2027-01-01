package safetext

import "testing"

func TestStorableJSON(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"a":"plain","b":[1,null]}`: true,
		`"\\u0000"`:                  true, // an escaped backslash, then text
		`"\n\u00e9\t"`:               true,
		`"\ud83d\ude00"`:             true,
		`"\\\ud83d\ude00\\"`:         true,
		`"\u0000"`:                   false,
		`{"\u0000":1}`:               false,
		`"\\\u0000"`:                 false,
		`"\ud83d"`:                   false,
		`"\ud83dx"`:                  false,
		`"\ud83d\n"`:                 false,
		`"\ud83d\ud83d"`:             false,
		`"\ude00"`:                   false,
		"\"\xff\"":                   false,
	} {
		if err := StorableJSON([]byte(raw)); (err == nil) != want {
			t.Errorf("StorableJSON(%s) = %v, want storable %t", raw, err, want)
		}
	}
}
