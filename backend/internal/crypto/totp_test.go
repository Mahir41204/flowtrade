package crypto

import (
	"encoding/base32"
	"regexp"
	"testing"
	"time"
)

var sixDigits = regexp.MustCompile(`^[0-9]{6}$`)

func TestGenerateTOTPSecretIsValidBase32(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret failed: %v", err)
	}
	if len(secret) == 0 {
		t.Fatal("secret is empty")
	}
	if _, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret); err != nil {
		t.Errorf("secret %q is not valid unpadded base32: %v", secret, err)
	}
}

func TestGenerateTOTPSecretIsUnpredictable(t *testing.T) {
	a, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret (a) failed: %v", err)
	}
	b, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret (b) failed: %v", err)
	}
	if a == b {
		t.Error("two consecutive calls produced the same secret")
	}
}

func TestTOTPCodeIsSixDigits(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret failed: %v", err)
	}
	code, err := TOTPCode(secret, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("TOTPCode failed: %v", err)
	}
	if !sixDigits.MatchString(code) {
		t.Errorf("code = %q, want exactly 6 digits (zero-padded)", code)
	}
}

func TestTOTPCodeIsDeterministicWithinAStep(t *testing.T) {
	secret := "JBSWY3DPEHPK3PXP" // arbitrary fixed base32 secret
	t0 := time.Date(2026, 3, 15, 9, 0, 0, 0, time.UTC)

	a, err := TOTPCode(secret, t0)
	if err != nil {
		t.Fatalf("TOTPCode failed: %v", err)
	}
	// A few seconds later, still inside the same 30s step.
	b, err := TOTPCode(secret, t0.Add(5*time.Second))
	if err != nil {
		t.Fatalf("TOTPCode failed: %v", err)
	}
	if a != b {
		t.Errorf("code changed within the same 30s step: %q vs %q", a, b)
	}
}

func TestTOTPCodeChangesAcrossSteps(t *testing.T) {
	secret := "JBSWY3DPEHPK3PXP"
	t0 := time.Date(2026, 3, 15, 9, 0, 0, 0, time.UTC)

	codes := map[string]bool{}
	for i := 0; i < 5; i++ {
		code, err := TOTPCode(secret, t0.Add(time.Duration(i)*30*time.Second))
		if err != nil {
			t.Fatalf("TOTPCode failed: %v", err)
		}
		codes[code] = true
	}
	if len(codes) < 2 {
		t.Error("5 consecutive 30s steps produced the same code every time -- the counter isn't advancing")
	}
}

func TestTOTPCodeRejectsInvalidSecret(t *testing.T) {
	if _, err := TOTPCode("not valid base32 !!!", time.Now()); err == nil {
		t.Error("TOTPCode succeeded with an invalid base32 secret")
	}
}

func TestValidateTOTPCodeAcceptsTheCurrentCode(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret failed: %v", err)
	}
	code, err := TOTPCode(secret, time.Now())
	if err != nil {
		t.Fatalf("TOTPCode failed: %v", err)
	}
	if !ValidateTOTPCode(secret, code) {
		t.Error("ValidateTOTPCode rejected a just-computed current code")
	}
}

func TestValidateTOTPCodeRejectsWrongCode(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret failed: %v", err)
	}
	real, err := TOTPCode(secret, time.Now())
	if err != nil {
		t.Fatalf("TOTPCode failed: %v", err)
	}
	// Perturb the real code into a different 6-digit value.
	wrong := "000000"
	if wrong == real {
		wrong = "111111"
	}
	if ValidateTOTPCode(secret, wrong) {
		t.Error("ValidateTOTPCode accepted a code that doesn't match")
	}
}

func TestValidateTOTPCodeRejectsCodeForADifferentSecret(t *testing.T) {
	secretA, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret (a) failed: %v", err)
	}
	secretB, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret (b) failed: %v", err)
	}
	codeForA, err := TOTPCode(secretA, time.Now())
	if err != nil {
		t.Fatalf("TOTPCode failed: %v", err)
	}
	if ValidateTOTPCode(secretB, codeForA) {
		t.Error("ValidateTOTPCode accepted secret A's code against secret B")
	}
}
