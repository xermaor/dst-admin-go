package validate

import (
	"strings"
	"testing"
)

func TestPagination(t *testing.T) {
	tests := []struct {
		name       string
		page, size int
		wantPage   int
		wantSize   int
	}{
		{"defaults", 0, 0, 1, 20},
		{"negative", -1, -5, 1, 20},
		{"valid", 3, 50, 3, 50},
		{"cap max", 2, 500, 2, 100},
		{"max boundary", 1, 100, 1, 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, s := Pagination(tt.page, tt.size)
			if p != tt.wantPage || s != tt.wantSize {
				t.Errorf("Pagination(%d,%d) = %d,%d; want %d,%d", tt.page, tt.size, p, s, tt.wantPage, tt.wantSize)
			}
		})
	}
}

func TestKuID(t *testing.T) {
	long := "KU_" + strings.Repeat("a", 61)
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"valid", "KU_abc_123", true},
		{"min valid", "KU_a", true},
		{"max len", long, true},
		{"too long", "KU_" + strings.Repeat("a", 62), false},
		{"missing prefix", "abc", false},
		{"lower prefix", "ku_abc", false},
		{"bad char", "KU_abc-def", false},
		{"empty suffix", "KU_", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := KuID(tt.in); got != tt.want {
				t.Errorf("KuID(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestSafeName(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"simple", "backup_1.tar.gz", true},
		{"with space", "my file", true},
		{"unicode", "存档一", true},
		{"max len", strings.Repeat("a", 128), true},
		{"too long", strings.Repeat("a", 129), false},
		{"empty", "", false},
		{"dot", ".", false},
		{"dotdot", "..", false},
		{"slash", "a/b", false},
		{"backslash", "a\\b", false},
		{"control", "a\x00b", false},
		{"newline", "a\nb", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SafeName(tt.in); got != tt.want {
				t.Errorf("SafeName(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestHTTPSURL(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"valid", "https://example.com/path?q=1", false},
		{"http rejected", "http://example.com", true},
		{"no scheme", "example.com", true},
		{"empty host", "https:///path", true},
		{"userinfo", "https://user:pass@example.com", true},
		{"username only", "https://user@example.com", true},
		{"invalid", "https://%zz", true},
		{"empty", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := HTTPSURL(tt.in)
			if (err != nil) != tt.wantErr {
				t.Errorf("HTTPSURL(%q) err = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
		})
	}
}

func TestLuaIdentifier(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"simple", "my_ident", true},
		{"leading underscore", "_x", true},
		{"with digits", "a1_b2", true},
		{"digit first", "1abc", false},
		{"hyphen", "a-b", false},
		{"space", "a b", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := LuaIdentifier(tt.in); got != tt.want {
				t.Errorf("LuaIdentifier(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestPrefab(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"simple", "berrybush", true},
		{"with digits", "cave_spider2", true},
		{"max len", strings.Repeat("a", 64), true},
		{"too long", strings.Repeat("a", 65), false},
		{"empty", "", false},
		{"upper", "BerryBush", false},
		{"hyphen", "berry-bush", false},
		{"space", "berry bush", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Prefab(tt.in); got != tt.want {
				t.Errorf("Prefab(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestTrim(t *testing.T) {
	tests := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"no trim needed", "hello", 10, "hello"},
		{"spaces trimmed", "  hello  ", 10, "hello"},
		{"truncate ascii", "abcdef", 3, "abc"},
		{"truncate unicode", "你好世界", 2, "你好"},
		{"mixed unicode", "a你b好", 3, "a你b"},
		{"max zero", "hello", 0, ""},
		{"max negative", "hello", -1, ""},
		{"trim then truncate", "  abcdef  ", 4, "abcd"},
		{"exact", "abc", 3, "abc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Trim(tt.in, tt.max); got != tt.want {
				t.Errorf("Trim(%q, %d) = %q, want %q", tt.in, tt.max, got, tt.want)
			}
		})
	}
}
