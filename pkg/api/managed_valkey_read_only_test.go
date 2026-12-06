package api

import "testing"

func TestManagedValkeyReadOnlyAllows(t *testing.T) {
	for _, tc := range []struct {
		name, sub string
		want      bool
	}{
		{"GET", "", true},
		{"get", "", true},
		{"SCAN", "", true},
		{"EVAL_RO", "", false},     // a script can hold the cache busy, and SCRIPT KILL is a write
		{"CLIENT", "REPLY", false}, // the session counts one reply per command
		{"XREAD", "", true},
		{"SUBSCRIBE", "", true},
		{"SET", "", false},
		{"DEL", "", false},
		{"EVAL", "", false},
		{"XREADGROUP", "", false},
		{"PUBLISH", "", false},
		{"FLUSHDB", "", false},
		{"CLIENT", "getname", true},
		{"CLIENT", "KILL", false},
		{"CLIENT", "", false},
		{"OBJECT", "ENCODING", true},
		{"SCRIPT", "EXISTS", true},
		{"SCRIPT", "LOAD", false},
		{"FUNCTION", "DELETE", false},
		{"MEMORY", "USAGE", true},
		{"MEMORY", "PURGE", false},
	} {
		if got := ManagedValkeyReadOnlyAllows(tc.name, tc.sub); got != tc.want {
			t.Errorf("ManagedValkeyReadOnlyAllows(%q, %q) = %v, want %v", tc.name, tc.sub, got, tc.want)
		}
	}
}

func TestManagedValkeyReadOnlyNeverAllowsDeniedCommands(t *testing.T) {
	for _, name := range ManagedValkeyClientDeniedCommands {
		if ManagedValkeyReadOnlyAllows(name, "") || ManagedValkeyReadOnlyNeedsSubcommand(name) {
			t.Errorf("%s is denied for every session but read-only allows it", name)
		}
	}
}

func TestManagedValkeyReadOnlyNeedsSubcommand(t *testing.T) {
	if !ManagedValkeyReadOnlyNeedsSubcommand("client") || ManagedValkeyReadOnlyNeedsSubcommand("OBJECT") || ManagedValkeyReadOnlyNeedsSubcommand("GET") {
		t.Fatal("subcommand need is wrong")
	}
}
