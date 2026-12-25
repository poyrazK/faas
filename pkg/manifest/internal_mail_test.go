// adr: 20261209094951

package manifest

import (
	"strings"
	"testing"
)

func TestInternalMailValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    InternalMail
		want string
	}{
		{name: "absent"},
		{name: "off", m: InternalMail{Service: "off"}},
		{name: "managed", m: InternalMail{Service: "managed", EnvSrc: "/operator/maild.env", AgeIdentitySrc: "/operator/mail.age"}},
		{name: "unknown mode", m: InternalMail{Service: "on"}, want: "internal_mail.service"},
		{name: "managed without env", m: InternalMail{Service: "managed", AgeIdentitySrc: "/operator/mail.age"}, want: "internal_mail.env_src"},
		{name: "relative identity", m: InternalMail{Service: "managed", EnvSrc: "/operator/maild.env", AgeIdentitySrc: "mail.age"}, want: "internal_mail.age_identity_src"},
		{name: "paths without management", m: InternalMail{EnvSrc: "/operator/maild.env"}, want: "internal_mail.service"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := tc.m.validate()
			if tc.want == "" {
				if len(errs) != 0 {
					t.Fatalf("errors = %v", errs)
				}
				return
			}
			if len(errs) == 0 || !strings.Contains(errs[0].Path, tc.want) {
				t.Fatalf("errors = %v, want %s", errs, tc.want)
			}
		})
	}
}
