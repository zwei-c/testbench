package updater

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// Semver represents a parsed semantic version (MAJOR.MINOR.PATCH[-prerelease]).
type Semver struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
	Raw        string
}

// ParseSemver parses a version string such as "0.2.1", "v0.3.0", or "v1.0.0-rc.1".
func ParseSemver(raw string) (Semver, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Semver{}, errors.New("empty version")
	}
	s := strings.TrimPrefix(strings.TrimPrefix(trimmed, "v"), "V")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		if pre == "" {
			return Semver{}, fmt.Errorf("invalid prerelease in %q", raw)
		}
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Semver{}, fmt.Errorf("expected MAJOR.MINOR.PATCH in %q", raw)
	}
	major, err := parseNonNegInt(parts[0])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid major version in %q: %w", raw, err)
	}
	minor, err := parseNonNegInt(parts[1])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid minor version in %q: %w", raw, err)
	}
	patch, err := parseNonNegInt(parts[2])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid patch version in %q: %w", raw, err)
	}
	return Semver{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		Prerelease: pre,
		Raw:        trimmed,
	}, nil
}

func parseNonNegInt(s string) (int, error) {
	if s == "" {
		return 0, errors.New("empty numeric component")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("non-digit %q", s)
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 {
		return 0, errors.New("invalid integer")
	}
	return v, nil
}

// CompareSemver returns -1 if a < b, 0 if a == b, and 1 if a > b per SemVer 2.0.0.
func CompareSemver(a, b Semver) int {
	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}
	if a.Prerelease == b.Prerelease {
		return 0
	}
	if a.Prerelease == "" {
		return 1
	}
	if b.Prerelease == "" {
		return -1
	}
	return comparePrerelease(a.Prerelease, b.Prerelease)
}

func comparePrerelease(a, b string) int {
	ap := strings.Split(a, ".")
	bp := strings.Split(b, ".")
	n := len(ap)
	if len(bp) < n {
		n = len(bp)
	}
	for i := 0; i < n; i++ {
		ai, aErr := parseNonNegInt(ap[i])
		bi, bErr := parseNonNegInt(bp[i])
		switch {
		case aErr == nil && bErr == nil:
			if ai != bi {
				return cmpInt(ai, bi)
			}
		case aErr == nil && bErr != nil:
			return -1
		case aErr != nil && bErr == nil:
			return 1
		default:
			if ap[i] != bp[i] {
				if ap[i] < bp[i] {
					return -1
				}
				return 1
			}
		}
	}
	return cmpInt(len(ap), len(bp))
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// IsNewerVersion returns true when candidate represents a strictly newer version than current.
func IsNewerVersion(currentRaw, candidateRaw string) (bool, error) {
	cur, err := ParseSemver(currentRaw)
	if err != nil {
		return false, err
	}
	cand, err := ParseSemver(candidateRaw)
	if err != nil {
		return false, err
	}
	return CompareSemver(cand, cur) > 0, nil
}

// ParseSHA256Sums extracts the lowercase hex SHA-256 digest matching any target filename.
func ParseSHA256Sums(content string, targetNames ...string) (string, bool) {
	if len(targetNames) == 0 {
		return "", false
	}
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(strings.TrimSpace(fields[0]))
		if len(digest) != 64 {
			continue
		}
		if _, err := hex.DecodeString(digest); err != nil {
			continue
		}
		rawName := strings.TrimPrefix(fields[len(fields)-1], "*")
		baseName := path.Base(strings.ReplaceAll(rawName, "\\", "/"))
		for _, target := range targetNames {
			if strings.EqualFold(baseName, target) {
				return digest, true
			}
		}
	}
	return "", false
}
