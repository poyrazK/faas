//go:build linux

package main

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/appresourceproto"
)

func TestParseResourceSlotFrame(t *testing.T) {
	body := `{"samples":10,"mem_start_mb":100,"mem_peak_mb":300,"mem_end_mb":200,"cpu_usec":5000,"cpu_peak_millicores":800,"peak_age_ms":1200}`
	msg, err := parseFrameworkReadyDatagram(append([]byte{VsockFrameworkReadyHostTypeResourceSlot}, body...))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Kind != parseFWReadyKindResourceSlot || msg.ResourceSlot.MemPeakMB != 300 || msg.ResourceSlot.PeakAgeMS != 1200 {
		t.Fatalf("msg = %+v", msg)
	}
	for name, bad := range map[string]string{
		"invalid values": `{"samples":10,"mem_start_mb":300,"mem_peak_mb":100,"mem_end_mb":100}`,
		"not json":       `{`,
		"too large":      `{"samples":10,"pad":"` + strings.Repeat("x", 300) + `"}`,
	} {
		if _, err := parseFrameworkReadyDatagram(append([]byte{VsockFrameworkReadyHostTypeResourceSlot}, bad...)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestParseLiveAppResourceFrame(t *testing.T) {
	body := `{"sampled_at_ms":1797177600000,"memory_mb":400,"memory_limit_mb":512,"cpu_peak_millicores":0}`
	msg, err := parseFrameworkReadyDatagram(append([]byte{appresourceproto.EventType}, body...))
	if err != nil {
		t.Fatal(err)
	}
	w := msg.LiveAppResources
	if msg.Kind != parseFWReadyKindLiveAppResources || w.SampledAtUnixMS != 1797177600000 || w.MemoryMB != 400 || w.MemoryLimitMB != 512 ||
		w.CPUPeakMillicores == nil || *w.CPUPeakMillicores != 0 {
		t.Fatalf("live app resource frame = %+v", msg)
	}
	for _, invalid := range []string{
		`{"memory_mb":1}`,
		`{"sampled_at_ms":-1,"memory_mb":1}`,
		`{"sampled_at_ms":1797177600000,"memory_mb":-1}`,
		`{"sampled_at_ms":1797177600000,"memory_mb":1,"cpu_peak_millicores":256001}`,
		body + strings.Repeat(" ", 128),
	} {
		if _, err := parseFrameworkReadyDatagram(append([]byte{appresourceproto.EventType}, invalid...)); err == nil {
			t.Errorf("accepted invalid sample %q", invalid)
		}
	}
}
