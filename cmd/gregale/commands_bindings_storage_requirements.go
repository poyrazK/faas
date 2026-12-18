package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectreadprobe/handoff"
)

type storageRequirementsFlag map[string]string

func (f *storageRequirementsFlag) String() string {
	if f == nil {
		return ""
	}
	keys := make([]string, 0, len(*f))
	for key := range *f {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	values := make([]string, 0, len(keys))
	for _, key := range keys {
		values = append(values, key+"="+(*f)[key])
	}
	return strings.Join(values, ", ")
}

func (f *storageRequirementsFlag) Set(value string) error {
	prefix, mode, ok := strings.Cut(value, "=")
	if !ok || !api.ValidObjectStorageBindingPrefix(prefix) || mode != "read" && mode != "write" && mode != "read_write" {
		return fmt.Errorf("use PREFIX=read, PREFIX=write or PREFIX=read_write")
	}
	return f.set(prefix, mode)
}

func (f *storageRequirementsFlag) SetProbe(value string) error {
	prefix, probe, err := readRestoredObjectProbeFlag(value)
	if err != nil {
		return err
	}
	spec, _ := probe.Spec(prefix)
	return f.set(prefix, api.RestoredObjectPolicy(spec, probe.ExpiresAt))
}

func readRestoredObjectProbeFlag(value string) (string, api.RestoredObjectProbe, error) {
	prefix, path, ok := strings.Cut(value, "=")
	if !ok || !api.ValidObjectStorageBindingPrefix(prefix) || path == "" {
		return "", api.RestoredObjectProbe{}, fmt.Errorf("use --object-storage-probe PREFIX=FILE")
	}
	file, err := handoff.ReadFile(path)
	if err != nil {
		return "", api.RestoredObjectProbe{}, err
	}
	now := time.Now()
	spec, err := file.Spec(prefix, now)
	if err != nil {
		return "", api.RestoredObjectProbe{}, err
	}
	if file.ExpiresAt.Unix() <= now.Unix() {
		return "", api.RestoredObjectProbe{}, fmt.Errorf("restore probe file has expired")
	}
	return prefix, api.RestoredObjectProbe{Endpoint: spec.Endpoint, Region: spec.Region, Bucket: spec.Bucket,
		Key: spec.Key, SHA256: spec.SHA256, ExpiresAt: file.ExpiresAt}, nil
}

func (f *storageRequirementsFlag) set(prefix, mode string) error {
	if _, exists := (*f)[prefix]; exists {
		return fmt.Errorf("object-storage prefix %s was supplied more than once", prefix)
	}
	if *f == nil {
		*f = storageRequirementsFlag{}
	}
	(*f)[prefix] = mode
	return api.ValidateObjectStorageRequirements(*f)
}
