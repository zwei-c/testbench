package crypto

import (
	"testing"
	"time"
)

func TestNormalizeTOTPSecret(t *testing.T) {
	t.Run("plain base32 with spaces dashes lowercase padding", func(t *testing.T) {
		got, err := NormalizeTOTPSecret("jbsw-y3dp ehpk 3pxp====")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != "JBSWY3DPEHPK3PXP" {
			t.Fatalf("got %q, want JBSWY3DPEHPK3PXP", got)
		}
	})

	t.Run("otpauth URI", func(t *testing.T) {
		got, err := NormalizeTOTPSecret("otpauth://totp/Bastion:alice@example.com?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&issuer=Bastion")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("otpauth URI with explicit defaults", func(t *testing.T) {
		uris := []string{
			"otpauth://totp/Bastion:alice@example.com?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&issuer=Bastion&algorithm=SHA1&digits=6&period=30",
			"otpauth://totp/Bastion:alice@example.com?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&algorithm=sha1",
			"otpauth://totp/Bastion:alice@example.com?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&digits=6&period=30",
		}
		for _, uri := range uris {
			got, err := NormalizeTOTPSecret(uri)
			if err != nil {
				t.Fatalf("unexpected err for %q: %v", uri, err)
			}
			if got != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" {
				t.Fatalf("got %q for %q", got, uri)
			}
		}
	})

	t.Run("rejects invalid inputs", func(t *testing.T) {
		invalid := []string{
			"",
			"   ",
			"!!!not-base32!!!",
			"otpauth://hotp/Test:user?secret=JBSWY3DPEHPK3PXP",
			"otpauth://totp/Test:user?issuer=Test",
			"otpauth://totp/Test:user?secret=JBSWY3DPEHPK3PXP&algorithm=SHA256",
			"otpauth://totp/Test:user?secret=JBSWY3DPEHPK3PXP&algorithm=SHA512",
			"otpauth://totp/Test:user?secret=JBSWY3DPEHPK3PXP&digits=8",
			"otpauth://totp/Test:user?secret=JBSWY3DPEHPK3PXP&period=60",
			"otpauth://totp/Test:user?secret=JBSWY3DPEHPK3PXP&digits=abc",
			"otpauth://totp/Test:user?secret=JBSWY3DPEHPK3PXP&period=15",
		}
		for _, in := range invalid {
			if _, err := NormalizeTOTPSecret(in); err == nil {
				t.Fatalf("expected error for %q, got nil", in)
			}
		}
	})
}

func TestGenerateTOTPRFC6238Vectors(t *testing.T) {
	// RFC 6238 Appendix B test secret for SHA1: "12345678901234567890"
	// Base32("12345678901234567890") = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	}

	for _, tc := range cases {
		got, err := GenerateTOTP(secret, time.Unix(tc.unix, 0).UTC())
		if err != nil {
			t.Fatalf("unix %d: unexpected err: %v", tc.unix, err)
		}
		if got != tc.want {
			t.Fatalf("unix %d: got %q, want %q", tc.unix, got, tc.want)
		}
	}
}
