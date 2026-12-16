package luajit

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	ChannelUpstream      = "upstream"
	ChannelCompatibility = "compatibility"
)

// Release describes an installable LuaJIT2 package. ID is always the SHA-256
// digest of the ZIP package.
type Release struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	Revision  string `json:"revision"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	Channel   string `json:"channel"`
	SourceURL string `json:"sourceUrl"`
}

var (
	ErrNotCached          = errors.New("luajit package is not cached")
	ErrInvalidPackage     = errors.New("invalid luajit package")
	ErrUnsupported        = errors.New("luajit is unsupported on this platform")
	ErrRunning            = errors.New("game worlds are running")
	ErrLeaseBusy          = errors.New("luajit operation already in progress")
	ErrDependencyMissing  = errors.New("luajit package dependencies are missing")
	ErrThirdPartyLauncher = errors.New("third-party launcher is installed")
	ErrNotFound           = errors.New("luajit resource not found")
	ErrBundledUnavailable = errors.New("bundled luajit package is unavailable")
)

func IsNotCached(err error) bool          { return errors.Is(err, ErrNotCached) }
func IsInvalidPackage(err error) bool     { return errors.Is(err, ErrInvalidPackage) }
func IsUnsupported(err error) bool        { return errors.Is(err, ErrUnsupported) }
func IsRunning(err error) bool            { return errors.Is(err, ErrRunning) }
func IsLeaseBusy(err error) bool          { return errors.Is(err, ErrLeaseBusy) }
func IsDependencyMissing(err error) bool  { return errors.Is(err, ErrDependencyMissing) }
func IsThirdPartyLauncher(err error) bool { return errors.Is(err, ErrThirdPartyLauncher) }
func IsNotFound(err error) bool           { return errors.Is(err, ErrNotFound) }
func IsBundledUnavailable(err error) bool { return errors.Is(err, ErrBundledUnavailable) }

func isHexChar(c byte, lowerOnly bool) bool {
	if c >= '0' && c <= '9' {
		return true
	}
	if lowerOnly {
		return c >= 'a' && c <= 'f'
	}
	return (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// IsValidSHA256 reports whether s is a 64 character lowercase hexadecimal
// SHA-256 digest.
func IsValidSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		if !isHexChar(s[i], true) {
			return false
		}
	}
	return true
}

// ParseSemver parses a numeric x.y.z version (with an optional leading "v").
func ParseSemver(s string) ([3]int, bool) {
	var out [3]int
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return out, false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		if part == "" {
			return out, false
		}
		for j := range len(part) {
			if part[j] < '0' || part[j] > '9' {
				return out, false
			}
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func compareSemver(a, b string) int {
	av, aok := ParseSemver(a)
	bv, bok := ParseSemver(b)
	switch {
	case aok && bok:
		for i := range 3 {
			if av[i] != bv[i] {
				if av[i] > bv[i] {
					return -1
				}
				return 1
			}
		}
		return 0
	case aok:
		return -1
	case bok:
		return 1
	default:
		return 0
	}
}

func channelRank(channel string) int {
	if channel == ChannelUpstream {
		return 0
	}
	return 1
}

// SortReleases orders releases with upstream first, then semantically
// descending version, then by ID.
func SortReleases(releases []Release) {
	sort.SliceStable(releases, func(i, j int) bool {
		a, b := releases[i], releases[j]
		if ra, rb := channelRank(a.Channel), channelRank(b.Channel); ra != rb {
			return ra < rb
		}
		if c := compareSemver(a.Version, b.Version); c != 0 {
			return c < 0
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Version < b.Version
	})
}

// validateReleaseMetadata checks the fields shared by cached, bundled and
// catalog release entries.
func validateReleaseMetadata(r Release) error {
	if !IsValidSHA256(r.ID) {
		return fmt.Errorf("%w: invalid release id %q", ErrInvalidPackage, r.ID)
	}
	sha := strings.ToLower(strings.TrimSpace(r.SHA256))
	if !IsValidSHA256(sha) {
		return fmt.Errorf("%w: invalid release sha256 %q", ErrInvalidPackage, r.SHA256)
	}
	if sha != r.ID {
		return fmt.Errorf("%w: release id does not match sha256", ErrInvalidPackage)
	}
	if strings.TrimSpace(r.Version) == "" {
		return fmt.Errorf("%w: release version is empty", ErrInvalidPackage)
	}
	if r.Channel != "" && r.Channel != ChannelUpstream && r.Channel != ChannelCompatibility {
		return fmt.Errorf("%w: unsupported release channel %q", ErrInvalidPackage, r.Channel)
	}
	if r.Size < 0 {
		return fmt.Errorf("%w: invalid release size %d", ErrInvalidPackage, r.Size)
	}
	return nil
}

func releaseMetadataConflict(a, b Release) bool {
	if strings.ToLower(a.SHA256) != strings.ToLower(b.SHA256) {
		return true
	}
	if a.Version != b.Version || a.Revision != b.Revision || a.Channel != b.Channel || a.Size != b.Size {
		return true
	}
	if a.OS != "" && b.OS != "" && a.OS != b.OS {
		return true
	}
	if a.Arch != "" && b.Arch != "" && a.Arch != b.Arch {
		return true
	}
	return false
}
