package main

import "testing"

func TestGitlinkScannerFindsSubmodulesAcrossWrites(t *testing.T) {
	blob := "100644 blob 3b18e512dba79e4c8300dd08aeb37f8e728b8dad\tREADME.md\x00"
	// A path containing "160000 " must not count; only the mode does.
	tricky := "100644 blob 3b18e512dba79e4c8300dd08aeb37f8e728b8dad\tdocs/160000 notes\x00"
	link := "160000 commit 9daeafb9864cf43055ae93beb0afd6c7d144bfa4\tvendor/lib\x00"
	for name, tc := range map[string]struct {
		chunks []string
		want   bool
	}{
		"empty":          {nil, false},
		"blobs only":     {[]string{blob + tricky}, false},
		"gitlink":        {[]string{blob + link}, true},
		"split mode":     {[]string{blob + "1600", "00 commit 9dae\tvendor/lib\x00"}, true},
		"byte at a time": {splitBytes(tricky + link), true},
		"tree not link":  {[]string{"040000 tree 9daeafb9864cf43055ae93beb0afd6c7d144bfa4\tsrc\x00"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := &gitlinkScanner{}
			for _, chunk := range tc.chunks {
				if n, err := s.Write([]byte(chunk)); err != nil || n != len(chunk) {
					t.Fatalf("Write = (%d, %v)", n, err)
				}
			}
			if s.found != tc.want {
				t.Fatalf("found = %v, want %v", s.found, tc.want)
			}
		})
	}
}

func splitBytes(s string) []string {
	out := make([]string, len(s))
	for i := range s {
		out[i] = s[i : i+1]
	}
	return out
}
