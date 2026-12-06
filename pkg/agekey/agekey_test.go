package agekey

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"filippo.io/age"
)

func seal(t *testing.T, plaintext string, rs ...age.Recipient) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, rs...)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if _, err := io.WriteString(w, plaintext); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return buf.Bytes()
}

func open(blob []byte, ids ...age.Identity) (string, error) {
	r, err := age.Decrypt(bytes.NewReader(blob), ids...)
	if err != nil {
		return "", err
	}
	b, err := io.ReadAll(r)
	return string(b), err
}

func TestParseRoundTripBothKinds(t *testing.T) {
	for _, kind := range []Kind{Classic, Hybrid} {
		t.Run(string(kind), func(t *testing.T) {
			id, err := Generate(kind)
			if err != nil {
				t.Fatal(err)
			}
			if id.Kind() != kind || id.Recipient().Kind() != kind {
				t.Fatalf("kind = %s/%s, want %s", id.Kind(), id.Recipient().Kind(), kind)
			}
			parsed, err := ParseIdentity(id.String())
			if err != nil {
				t.Fatalf("ParseIdentity: %v", err)
			}
			if parsed.String() != id.String() || parsed.Kind() != kind {
				t.Fatalf("identity round trip changed the key")
			}
			if parsed.Recipient().String() != id.Recipient().String() {
				t.Fatalf("recipient of parsed identity differs")
			}
			rcpt, err := ParseRecipient(id.Recipient().String())
			if err != nil {
				t.Fatalf("ParseRecipient: %v", err)
			}
			if rcpt.Kind() != kind {
				t.Fatalf("recipient kind = %s, want %s", rcpt.Kind(), kind)
			}
			got, err := open(seal(t, "v", rcpt), parsed)
			if err != nil || got != "v" {
				t.Fatalf("open = %q, %v", got, err)
			}
		})
	}
}

func TestParseKeepsAgeErrors(t *testing.T) {
	for _, s := range []string{"", "age1notbech32", "AGE-SECRET-KEY-1NOPE", "age1pq1nope", "AGE-SECRET-KEY-PQ-1NOPE"} {
		if _, err := ParseIdentity(s); err == nil {
			t.Errorf("ParseIdentity(%q) succeeded", s)
		}
		if _, err := ParseRecipient(s); err == nil {
			t.Errorf("ParseRecipient(%q) succeeded", s)
		}
	}
	_, want := age.ParseX25519Identity("AGE-SECRET-KEY-1NOPE")
	_, got := ParseIdentity("AGE-SECRET-KEY-1NOPE")
	if got.Error() != "agekey: parse classic identity: "+want.Error() {
		t.Fatalf("classic parse error = %q, want age's %q with context", got, want)
	}
	_, want = age.ParseHybridRecipient("age1pq1nope")
	_, got = ParseRecipient("age1pq1nope")
	if got.Error() != "agekey: parse pq recipient: "+want.Error() {
		t.Fatalf("hybrid parse error = %q, want age's %q with context", got, want)
	}
}

func TestFromAge(t *testing.T) {
	classic, _ := GenerateClassicIdentity()
	hybrid, _ := GenerateHybridIdentity()
	keys := classic.String() + "\n# comment\n" + hybrid.String() + "\n"
	ids, err := age.ParseIdentities(strings.NewReader(keys))
	if err != nil || len(ids) != 2 {
		t.Fatalf("ParseIdentities = %d, %v", len(ids), err)
	}
	for i, want := range []*Identity{classic, hybrid} {
		got, ok := FromAge(ids[i])
		if !ok || got.String() != want.String() || got.Kind() != want.Kind() {
			t.Fatalf("FromAge(%T) = %v, %v", ids[i], got, ok)
		}
	}
	if got, ok := FromAge(hybrid); !ok || got != hybrid {
		t.Fatal("FromAge(*Identity) did not return it")
	}
	scrypt, _ := age.NewScryptIdentity("pw")
	if _, ok := FromAge(scrypt); ok {
		t.Fatal("FromAge accepted a scrypt identity")
	}
	if _, ok := FromAge((*age.X25519Identity)(nil)); ok {
		t.Fatal("FromAge accepted a nil identity")
	}
}

// One identity list holding both kinds opens values sealed to either: this
// is what readers hold during a rotation (ADR-20261203090749 §2).
func TestMixedIdentityListOpensBothKinds(t *testing.T) {
	classic, _ := GenerateClassicIdentity()
	hybrid, _ := GenerateHybridIdentity()
	ids := AgeIdentities([]*Identity{classic, nil, hybrid})
	for name, r := range map[string]*Recipient{"classic": classic.Recipient(), "hybrid": hybrid.Recipient()} {
		got, err := open(seal(t, name, r), ids...)
		if err != nil || got != name {
			t.Fatalf("%s: open = %q, %v", name, got, err)
		}
	}
}

// The wrapper must keep age's label check: sealing one value to a hybrid
// and a classic recipient would leave it only as strong as X25519.
func TestMixedRecipientsRefused(t *testing.T) {
	classic, _ := GenerateClassicIdentity()
	hybrid, _ := GenerateHybridIdentity()
	if _, err := age.Encrypt(io.Discard, classic.Recipient(), hybrid.Recipient()); err == nil ||
		!strings.Contains(err.Error(), "post-quantum") {
		t.Fatalf("age.Encrypt mixed kinds: err = %v, want the post-quantum refusal", err)
	}
	if err := SameKind(classic.Recipient(), nil, hybrid.Recipient()); !errors.Is(err, ErrMixedKinds) {
		t.Fatalf("SameKind = %v, want ErrMixedKinds", err)
	}
	other, _ := GenerateHybridIdentity()
	if err := SameKind(hybrid.Recipient(), other.Recipient()); err != nil {
		t.Fatalf("SameKind of two hybrids = %v", err)
	}
	both := seal(t, "x", hybrid.Recipient(), other.Recipient())
	if got, err := open(both, other); err != nil || got != "x" {
		t.Fatalf("two hybrid recipients: open = %q, %v", got, err)
	}
}

func TestParseKind(t *testing.T) {
	cases := []struct {
		in      string
		want    Kind
		wantErr bool
	}{
		{"classic", Classic, false},
		{" pq ", Hybrid, false},
		{"", "", true},
		{"x25519", "", true},
	}
	for _, c := range cases {
		got, err := ParseKind(c.in)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("ParseKind(%q) = %q, %v", c.in, got, err)
		}
	}
	if _, err := Generate("nope"); err == nil {
		t.Fatal("Generate(nope) succeeded")
	}
}

func TestSealedKinds(t *testing.T) {
	classic, _ := GenerateClassicIdentity()
	hybrid, _ := GenerateHybridIdentity()
	other, _ := GenerateClassicIdentity()
	cases := []struct {
		name                string
		blob                []byte
		wantClassic, wantPQ bool
	}{
		{"classic", seal(t, "v", classic.Recipient()), true, false},
		{"two classic", seal(t, "v", classic.Recipient(), other.Recipient()), true, false},
		{"hybrid", seal(t, "v", hybrid.Recipient()), false, true},
		{"not age", []byte("plaintext"), false, false},
		{"empty", nil, false, false},
		{"stanza type only in body", []byte("age-encryption.org/v1\n--- mac\n-> X25519 x\n"), false, false},
	}
	for _, c := range cases {
		gotC, gotPQ := SealedKinds(c.blob)
		if gotC != c.wantClassic || gotPQ != c.wantPQ {
			t.Errorf("%s: SealedKinds = %v, %v, want %v, %v", c.name, gotC, gotPQ, c.wantClassic, c.wantPQ)
		}
	}
}
