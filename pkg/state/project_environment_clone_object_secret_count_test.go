package state

import "testing"

// A keyless binding carries five prefixed variables, or eight with the AWS SDK
// defaults; a keyed binding carries six. Clone preparation proofs must accept
// each shape (ADR-20261210085843 amendment 3).
func TestCloneObjectBindingSecretCount(t *testing.T) {
	keyed := ObjectS3Credential{}
	keyless := ObjectS3Credential{Keyless: true}
	for _, tc := range []struct {
		name string
		c    ObjectS3Credential
		n    int
		want bool
	}{
		{"keyed six", keyed, 6, true},
		{"keyed five", keyed, 5, false},
		{"keyless five", keyless, 5, true},
		{"keyless eight", keyless, 8, true},
		{"keyless six", keyless, 6, false},
	} {
		if got := cloneObjectBindingSecretCount(tc.c, tc.n); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Environment qualification records a keyless check's receipt: five or eight
// deliveries, one of them the prefixed credentials URI.
func TestValidObjectStorageQualificationCheckKeyless(t *testing.T) {
	check := func(keys ...string) EnvironmentQualificationObjectStorageCheck {
		c := EnvironmentQualificationObjectStorageCheck{RequestID: "00000000-0000-4000-8000-000000000001",
			CredentialID: "00000000-0000-4000-8000-000000000002", Attempt: 1, Prefix: "FILES", Permission: "read_write", Mode: "read_write"}
		for _, k := range keys {
			c.Secrets = append(c.Secrets, EnvironmentQualificationObjectStorageSecret{Key: k, DeliveryVersion: 1})
		}
		return c
	}
	keyless := []string{"FILES_ENDPOINT", "FILES_REGION", "FILES_BUCKET", "FILES_ADDRESSING_STYLE", "FILES_CREDENTIALS_URI"}
	if !validObjectStorageQualificationCheck(check(keyless...)) {
		t.Error("five keyless deliveries refused")
	}
	if !validObjectStorageQualificationCheck(check(append(keyless, "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_ENDPOINT_URL_S3", "AWS_REGION")...)) {
		t.Error("eight keyless deliveries refused")
	}
	if validObjectStorageQualificationCheck(check("FILES_ENDPOINT", "FILES_REGION", "FILES_BUCKET", "FILES_ADDRESSING_STYLE", "FILES_ACCESS_KEY_ID")) {
		t.Error("five keyed deliveries accepted")
	}
}
