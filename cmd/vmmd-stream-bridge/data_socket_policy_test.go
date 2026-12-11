package main

import (
	"os"
	"testing"
)

// The data socket is shared with forwardd's group only when vmmd also names
// forwardd's uid, and then admits only vmmd (uid 0) and that uid
// (connection-survival ADR §6).
func TestDataSocketPolicy(t *testing.T) {
	tests := []struct {
		name      string
		env       map[string]string
		wantMode  os.FileMode
		admits    []int
		refuses   []int
		wantCheck bool
	}{
		{name: "not shared", env: nil, wantMode: 0o600},
		{name: "shared without a uid", env: map[string]string{"FAAS_BRIDGE_SOCKET_GROUP": "1"}, wantMode: 0o600},
		{name: "shared with a bad uid", env: map[string]string{"FAAS_BRIDGE_SOCKET_GROUP": "1", "FAAS_BRIDGE_DATA_PEER_UID": "x"}, wantMode: 0o600},
		{name: "shared with uid 0", env: map[string]string{"FAAS_BRIDGE_SOCKET_GROUP": "1", "FAAS_BRIDGE_DATA_PEER_UID": "0"}, wantMode: 0o600},
		{
			name:      "shared with forwardd's uid",
			env:       map[string]string{"FAAS_BRIDGE_SOCKET_GROUP": "1", "FAAS_BRIDGE_DATA_PEER_UID": "4243"},
			wantMode:  0o660,
			wantCheck: true,
			admits:    []int{0, 4243},
			refuses:   []int{-1, 1000, 20001, 4242},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mode, admit := dataSocketPolicy(func(k string) string { return tt.env[k] })
			if mode != tt.wantMode {
				t.Fatalf("mode = %v, want %v", mode, tt.wantMode)
			}
			if (admit != nil) != tt.wantCheck {
				t.Fatalf("peer check = %v, want %v", admit != nil, tt.wantCheck)
			}
			for _, uid := range tt.admits {
				if !admit(uid) {
					t.Errorf("uid %d refused", uid)
				}
			}
			for _, uid := range tt.refuses {
				if admit(uid) {
					t.Errorf("uid %d admitted", uid)
				}
			}
		})
	}
}
