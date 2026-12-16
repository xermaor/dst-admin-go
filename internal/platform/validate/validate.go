package validate

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	kuIDPattern     = regexp.MustCompile(`^KU_[A-Za-z0-9_]+$`)
	luaIdentPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	prefabPattern   = regexp.MustCompile(`^[a-z0-9_]+$`)
)

// Pagination normalizes page/pageSize with default 1/20 and pageSize capped at 100.
func Pagination(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

// KuID reports whether s is a valid KU_ identifier with length <= 64.
func KuID(s string) bool {
	if len(s) > 64 {
		return false
	}
	return kuIDPattern.MatchString(s)
}

// SafeName reports whether s is a safe file/directory name.
func SafeName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	if utf8.RuneCountInString(s) > 128 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}

// HTTPSURL validates that raw is an https URL with a non-empty host and no userinfo.
func HTTPSURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "https" {
		return errors.New("url scheme must be https")
	}
	if u.Host == "" {
		return errors.New("url host must not be empty")
	}
	if u.User != nil {
		return errors.New("url must not contain userinfo")
	}
	return nil
}

// LuaIdentifier reports whether s is a valid Lua identifier.
func LuaIdentifier(s string) bool {
	return luaIdentPattern.MatchString(s)
}

// Prefab reports whether s is a valid prefab name of 1..64 lowercase chars.
func Prefab(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	return prefabPattern.MatchString(s)
}

// Trim trims surrounding whitespace then truncates to at most max runes on a
// UTF-8 rune boundary.
func Trim(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	count := 0
	for i := range s {
		if count == max {
			return s[:i]
		}
		count++
	}
	return s
}
