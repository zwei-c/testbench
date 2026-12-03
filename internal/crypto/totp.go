package crypto

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const totpPeriodSeconds = 30

// NormalizeTOTPSecret accepts a raw Base32 secret (ignoring spaces/dashes and case)
// or an otpauth://totp/... URI and returns a canonical uppercase unpadded Base32 secret.
func NormalizeTOTPSecret(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("TOTP secret cannot be empty")
	}

	candidate := trimmed
	if strings.HasPrefix(strings.ToLower(trimmed), "otpauth://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", fmt.Errorf("invalid otpauth URI: %w", err)
		}
		if strings.ToLower(u.Host) != "totp" {
			return "", fmt.Errorf("unsupported otpauth type %q: only totp is supported", u.Host)
		}
		q := u.Query()
		if alg := strings.TrimSpace(q.Get("algorithm")); alg != "" && !strings.EqualFold(alg, "SHA1") {
			return "", fmt.Errorf("unsupported TOTP algorithm %q: only SHA1 is supported", alg)
		}
		if digits := strings.TrimSpace(q.Get("digits")); digits != "" && digits != "6" {
			return "", fmt.Errorf("unsupported TOTP digits %q: only 6 digits is supported", digits)
		}
		if period := strings.TrimSpace(q.Get("period")); period != "" && period != "30" {
			return "", fmt.Errorf("unsupported TOTP period %q: only 30s period is supported", period)
		}
		candidate = q.Get("secret")
		if strings.TrimSpace(candidate) == "" {
			return "", errors.New("otpauth URI is missing secret parameter")
		}
	}

	cleaned := strings.ToUpper(candidate)
	cleaned = strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "", "-", "", "=", "").Replace(cleaned)
	if cleaned == "" {
		return "", errors.New("TOTP secret cannot be empty")
	}

	decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(cleaned)
	if err != nil || len(decoded) == 0 {
		return "", errors.New("invalid Base32 TOTP secret")
	}

	return cleaned, nil
}

// GenerateTOTP computes a 6-digit RFC 6238 TOTP code (HMAC-SHA1, 30s period) for at.
func GenerateTOTP(secret string, at time.Time) (string, error) {
	normalized, err := NormalizeTOTPSecret(secret)
	if err != nil {
		return "", err
	}

	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(normalized)
	if err != nil {
		return "", fmt.Errorf("decode TOTP secret: %w", err)
	}

	counter := uint64(at.Unix()) / totpPeriodSeconds
	var counterBytes [8]byte
	binary.BigEndian.PutUint64(counterBytes[:], counter)

	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(counterBytes[:])
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	codeInt := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])

	return fmt.Sprintf("%06d", codeInt%1_000_000), nil
}
