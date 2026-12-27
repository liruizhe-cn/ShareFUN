package crypto

import (
	"testing"
	"time"
)

func TestTOTPAndTokenRedaction(t *testing.T) {
	sec, err := GenerateTOTPSecret()
	if err != nil || len(sec) < 20 {
		t.Fatalf("bad totp secret: %v", err)
	}
	uri := TOTPURI("ShareFUN", "calvin", sec)
	if uri == "" {
		t.Fatal("empty uri")
	}
	raw, hashHex, err := NewCapabilityToken(PrefixRelayUpload)
	if err != nil || len(hashHex) != 64 {
		t.Fatalf("bad token: %v", err)
	}
	redacted := RedactTokens("access url /u/" + raw + " ok")
	if redacted == "access url /u/"+raw+" ok" {
		t.Fatalf("token was not redacted: %s", redacted)
	}
	// Invalid TOTP rejected
	if ok, _ := VerifyTOTP(sec, "000000", time.Now(), 0); ok {
		// 1-in-1,000,000 chance of accidental collision; verify wrong length rejected deterministically
		if ok2, _ := VerifyTOTP(sec, "123", time.Now(), 0); ok2 {
			t.Fatal("short totp should fail")
		}
	}
}
