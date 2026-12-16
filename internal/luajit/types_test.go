package luajit

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSortReleases(t *testing.T) {
	idA := strings.Repeat("a", 64)
	idB := strings.Repeat("b", 64)
	idC := strings.Repeat("c", 64)
	idD := strings.Repeat("d", 64)
	idE := strings.Repeat("e", 64)
	releases := []Release{
		{ID: idE, Version: "3.10.0", Channel: ChannelCompatibility},
		{ID: idD, Version: "9.0.0", Channel: ChannelCompatibility},
		{ID: idC, Version: "3.9.0", Channel: ChannelUpstream},
		{ID: idB, Version: "3.10.0", Channel: ChannelUpstream},
		{ID: idA, Version: "3.10.0", Channel: ChannelUpstream},
	}
	SortReleases(releases)
	want := []string{idA, idB, idC, idD, idE}
	for i, id := range want {
		if releases[i].ID != id {
			t.Fatalf("position %d = %s, want %s (order=%v)", i, releases[i].ID, id, releases)
		}
	}
}

func TestParseSemver(t *testing.T) {
	valid := map[string][3]int{
		"3.4.3":   {3, 4, 3},
		"v3.10.0": {3, 10, 0},
		"0.0.1":   {0, 0, 1},
	}
	for input, want := range valid {
		got, ok := ParseSemver(input)
		if !ok || got != want {
			t.Fatalf("ParseSemver(%q) = %v, %v; want %v", input, got, ok, want)
		}
	}
	for _, input := range []string{"", "v", "3", "3.4", "3.4.3.1", "3.4.x", "-1.0.0", "3.4.3-rc1"} {
		if _, ok := ParseSemver(input); ok {
			t.Fatalf("ParseSemver(%q) unexpectedly succeeded", input)
		}
	}
}

func TestIsValidSHA256(t *testing.T) {
	if !IsValidSHA256(strings.Repeat("0", 64)) {
		t.Fatal("lowercase hex should be valid")
	}
	if IsValidSHA256(strings.Repeat("A", 64)) {
		t.Fatal("uppercase hex should be rejected")
	}
	if IsValidSHA256(strings.Repeat("g", 64)) || IsValidSHA256("abc") {
		t.Fatal("invalid digest accepted")
	}
}

func TestErrorHelpers(t *testing.T) {
	cases := []struct {
		err error
		is  func(error) bool
	}{
		{fmt.Errorf("wrap: %w", ErrNotCached), IsNotCached},
		{fmt.Errorf("wrap: %w", ErrInvalidPackage), IsInvalidPackage},
		{fmt.Errorf("wrap: %w", ErrUnsupported), IsUnsupported},
		{fmt.Errorf("wrap: %w", ErrRunning), IsRunning},
		{fmt.Errorf("wrap: %w", ErrLeaseBusy), IsLeaseBusy},
		{fmt.Errorf("wrap: %w", ErrDependencyMissing), IsDependencyMissing},
		{fmt.Errorf("wrap: %w", ErrThirdPartyLauncher), IsThirdPartyLauncher},
		{fmt.Errorf("wrap: %w", ErrNotFound), IsNotFound},
		{fmt.Errorf("wrap: %w", ErrBundledUnavailable), IsBundledUnavailable},
	}
	for _, tc := range cases {
		if !tc.is(tc.err) {
			t.Fatalf("%v not detected", tc.err)
		}
		if tc.is(errors.New("other")) {
			t.Fatal("unrelated error matched")
		}
	}
}
