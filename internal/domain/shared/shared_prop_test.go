package shared

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pgregory.net/rapid"
)

// propIDPattern is the documented id alphabet written independently of ValidIDN: a letter or digit,
// then letters, digits and . _ : - (ADR 0002: opaque ids).
var propIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)

// FuzzValidIDAgreesWithItsPattern: ValidIDN accepts exactly the strings that match the documented
// alphabet and fit the limit, never panics, and a tracking number is valid exactly when its id is.
func FuzzValidIDAgreesWithItsPattern(f *testing.F) {
	for _, s := range []string{"", "a", "-a", "a-b", "RN0123456789ABCDEF", "a b", "a\x00", "é", "a\n", "_x", "0.1"} {
		f.Add(s, 64)
	}
	f.Fuzz(func(t *testing.T, s string, limit int) {
		want := len(s) >= 1 && len(s) <= limit && propIDPattern.MatchString(s)
		if got := ValidIDN(s, limit); got != want {
			t.Fatalf("ValidIDN(%q, %d) = %v, the documented alphabet says %v", s, limit, got, want)
		}
		if ValidID(s) != ValidIDN(s, MaxID) || TrackingNumber(s).Valid() != ValidID(s) {
			t.Fatalf("ValidID and TrackingNumber.Valid disagree on %q", s)
		}
	})
}

// FuzzValidTextNAgreesWithItsRules: accepted text is trimmed, not empty, within the rune limit and
// free of control characters; everything else is refused.
func FuzzValidTextNAgreesWithItsRules(f *testing.F) {
	for _, s := range []string{"", " a", "a ", "a\tb", "a\x7fb", "ok", "é", "a\u0085b", "\xff"} {
		f.Add(s, 100)
	}
	f.Fuzz(func(t *testing.T, s string, limit int) {
		got := ValidTextN(s, limit)
		if !got {
			return
		}
		if s == "" || s != strings.TrimSpace(s) || utf8.RuneCountInString(s) > limit {
			t.Fatalf("ValidTextN(%q, %d) accepted", s, limit)
		}
		for _, r := range s {
			if r < 0x20 || r == 0x7f {
				t.Fatalf("ValidTextN(%q) accepted control character %q", s, r)
			}
		}
	})
}

// TestUTCIsIdempotentAndKeepsTheInstantProp: UTC lands in UTC, keeps the instant and the zero time.
func TestUTCIsIdempotentAndKeepsTheInstantProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		sec := rapid.Int64Range(-62135596800, 253402300799).Draw(rt, "sec")
		in := time.Unix(sec, rapid.Int64Range(0, 999999999).Draw(rt, "nsec")).
			In(time.FixedZone("z", rapid.IntRange(-12, 14).Draw(rt, "offset")*3600))
		got := UTC(in)
		if !got.Equal(in) || got.Location() != time.UTC || !UTC(got).Equal(got) {
			rt.Fatalf("UTC(%v) = %v", in, got)
		}
	})
	if !UTC(time.Time{}).IsZero() {
		t.Fatal("the zero time must stay zero")
	}
}

// TestInvalidAndCorruptNeverCrossProp: Invalid wraps ErrValidation only, Corrupt wraps ErrInvalidSnapshot
// only, and both keep the formatted cause, whatever the cause text is.
func TestInvalidAndCorruptNeverCrossProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		cause := rapid.String().Draw(rt, "cause")
		inv, cor := Invalid("%s", cause), Corrupt("%s", cause)
		if !errors.Is(inv, ErrValidation) || errors.Is(inv, ErrInvalidSnapshot) || errors.Is(inv, ErrIllegalTransition) {
			rt.Fatalf("Invalid(%q) = %v", cause, inv)
		}
		if !errors.Is(cor, ErrInvalidSnapshot) || errors.Is(cor, ErrValidation) || errors.Is(cor, ErrIllegalTransition) {
			rt.Fatalf("Corrupt(%q) = %v", cause, cor)
		}
		if !strings.HasSuffix(inv.Error(), cause) || !strings.HasSuffix(cor.Error(), cause) {
			rt.Fatalf("the cause %q was lost: %v / %v", cause, inv, cor)
		}
	})
}

// TestTierIsValidExactlyForTheFourTiersProp: Tier.Valid accepts the four documented names and nothing else.
func TestTierIsValidExactlyForTheFourTiersProp(t *testing.T) {
	four := []string{"SAME_DAY", "NEXT_DAY", "TWO_DAY", "STANDARD"}
	rapid.Check(t, func(rt *rapid.T) {
		s := rapid.OneOf(rapid.SampledFrom(four), rapid.String(),
			rapid.Map(rapid.SampledFrom(four), strings.ToLower),
			rapid.Map(rapid.SampledFrom(four), func(v string) string { return v + " " })).Draw(rt, "tier")
		want := false
		for _, v := range four {
			want = want || v == s
		}
		if Tier(s).Valid() != want {
			rt.Fatalf("Tier(%q).Valid() = %v, want %v", s, !want, want)
		}
	})
}
