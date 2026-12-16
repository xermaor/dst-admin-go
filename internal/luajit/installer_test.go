package luajit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func packageForVersion(t *testing.T, version string) ([]byte, Release) {
	t.Helper()
	files := basePackageFiles()
	files["modinfo.lua"] = []byte("name = \"LuaJIT2\"\nversion = \"" + version + "\"\ndescription = \"test\"\n")
	data := zipBytes(t, entriesFromFiles(files, "Mod/"))
	sha := sha256Hex(data)
	return data, Release{
		ID:       sha,
		Version:  version,
		Revision: "rev-" + version,
		OS:       "linux",
		Arch:     "amd64",
		SHA256:   sha,
		Size:     int64(len(data)),
		Channel:  ChannelCompatibility,
	}
}

func writePackageFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "package.zip")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func newTestLayout(t *testing.T) (*InstallLayout, []byte) {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{
		filepath.Join(root, "bin64"),
		filepath.Join(root, "mods"),
		filepath.Join(root, "data", "unsafedata"),
		filepath.Join(root, "lib64"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	header := fakeELFHeader()
	binary := filepath.Join(root, "bin64", "dontstarve_dedicated_server_nullrenderer_x64")
	if err := os.WriteFile(binary, header, 0o755); err != nil {
		t.Fatal(err)
	}
	return newInstallLayout(root), header
}

func newTestInstaller(layout *InstallLayout) *Installer {
	inst := NewInstaller(layout)
	inst.SetPlatformCheck(func() error { return nil })
	inst.SetDependencyCheck(func(string) ([]string, error) { return nil, nil })
	inst.SetCheckStopped(func(context.Context, *InstallLayout) error { return nil })
	return inst
}

func TestInstallerInstallInspectAndUninstall(t *testing.T) {
	layout, original := newTestLayout(t)
	inst := newTestInstaller(layout)
	data, release := packageForVersion(t, "3.4.3")
	zipPath := writePackageFile(t, data)

	var stages []string
	state, err := inst.Install(context.Background(), release, zipPath, func(stage string, percent int, detail string) {
		stages = append(stages, stage)
		if percent < 0 || percent > 100 {
			t.Errorf("progress percent out of range: %d", percent)
		}
		if strings.TrimSpace(detail) == "" {
			t.Errorf("progress detail is empty for stage %q", stage)
		}
	})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !state.Installed || !state.CanEnable || state.NeedsRepair || len(state.Issues) != 0 {
		t.Fatalf("unexpected install state: %+v", state)
	}
	if state.ReleaseID != release.ID || state.Version != "3.4.3" || state.PackageVersion != "3.4.3" {
		t.Fatalf("unexpected install state fields: %+v", state)
	}
	for _, want := range []string{"prepare", "verify", "install", "inspect", "done"} {
		found := false
		for _, stage := range stages {
			if stage == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing progress stage %q in %v", want, stages)
		}
	}

	// Layout files exist with expected contents.
	if _, err := os.Stat(filepath.Join(layout.ModDir, "modmain.lua")); err != nil {
		t.Fatalf("mod files missing: %v", err)
	}
	marker := strings.TrimSpace(mustReadTestFile(t, layout.Marker))
	if marker != layout.ModDir {
		t.Fatalf("marker = %q, want %q", marker, layout.ModDir)
	}
	if _, err := os.Stat(layout.LibInjector); err != nil {
		t.Fatalf("libInjector missing: %v", err)
	}
	wrapper := mustReadTestFile(t, layout.Binary)
	if !strings.HasPrefix(wrapper, launcherPrefixText) {
		t.Fatalf("binary is not managed wrapper: %q", wrapper)
	}
	if !strings.Contains(wrapper, `"$@"`) || !strings.Contains(wrapper, "exec \"") || !strings.Contains(wrapper, "_1\"") {
		t.Fatalf("wrapper missing exec arguments: %q", wrapper)
	}
	if got := mustReadTestFile(t, layout.BinaryOriginal); got != string(original) {
		t.Fatalf("binary original mismatch")
	}
	var meta ReleaseMeta
	if err := json.Unmarshal([]byte(mustReadTestFile(t, layout.ReleaseMeta)), &meta); err != nil {
		t.Fatalf("parse release meta: %v", err)
	}
	if meta.ReleaseID != release.ID || meta.Version != release.Version || meta.Revision != release.Revision || meta.Channel != release.Channel {
		t.Fatalf("unexpected release meta: %+v", meta)
	}
	if meta.InstalledAt.IsZero() {
		t.Fatal("release meta installedAt is zero")
	}

	inspect := inst.Inspect()
	if !inspect.Installed || !inspect.CanEnable || inspect.NeedsRepair || inspect.PackageVersion != "3.4.3" {
		t.Fatalf("unexpected Inspect: %+v", inspect)
	}

	if err := inst.Uninstall(context.Background(), nil); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if got := mustReadTestFile(t, layout.Binary); got != string(original) {
		t.Fatal("Uninstall did not restore original binary")
	}
	for _, removed := range []string{layout.BinaryOriginal, layout.ModDir, layout.Marker, layout.LibInjector} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("%s should be removed, stat err = %v", removed, err)
		}
	}
	after := inst.Inspect()
	if after.Installed || after.CanEnable || after.NeedsRepair || len(after.Issues) != 0 {
		t.Fatalf("unexpected state after uninstall: %+v", after)
	}
}

func TestInstallerRejectsRunningWorld(t *testing.T) {
	layout, original := newTestLayout(t)
	inst := newTestInstaller(layout)
	inst.SetCheckStopped(func(context.Context, *InstallLayout) error {
		return fmt.Errorf("%w: Master running", ErrRunning)
	})
	data, release := packageForVersion(t, "3.4.3")
	zipPath := writePackageFile(t, data)

	_, err := inst.Install(context.Background(), release, zipPath, nil)
	if !errors.Is(err, ErrRunning) {
		t.Fatalf("Install error = %v, want ErrRunning", err)
	}
	if got := mustReadTestFile(t, layout.Binary); got != string(original) {
		t.Fatal("binary changed despite running world")
	}
	if _, statErr := os.Stat(layout.ModDir); !os.IsNotExist(statErr) {
		t.Fatalf("mod dir should not exist, stat err = %v", statErr)
	}
}

func TestInstallerRejectsThirdPartyLauncher(t *testing.T) {
	layout, _ := newTestLayout(t)
	thirdParty := []byte("#!/bin/sh\necho third party\n")
	if err := os.WriteFile(layout.Binary, thirdParty, 0o755); err != nil {
		t.Fatal(err)
	}
	inst := newTestInstaller(layout)
	data, release := packageForVersion(t, "3.4.3")
	zipPath := writePackageFile(t, data)

	_, err := inst.Install(context.Background(), release, zipPath, nil)
	if !errors.Is(err, ErrThirdPartyLauncher) {
		t.Fatalf("Install error = %v, want ErrThirdPartyLauncher", err)
	}
	if got := mustReadTestFile(t, layout.Binary); got != string(thirdParty) {
		t.Fatal("third-party launcher was modified")
	}
	if _, statErr := os.Stat(layout.ModDir); !os.IsNotExist(statErr) {
		t.Fatalf("mod dir should not exist, stat err = %v", statErr)
	}
}

func TestInstallerRejectsMissingDependencies(t *testing.T) {
	layout, original := newTestLayout(t)
	inst := newTestInstaller(layout)
	inst.SetDependencyCheck(func(string) ([]string, error) {
		return []string{"libfoo.so.1"}, fmt.Errorf("%w: libfoo.so.1", ErrDependencyMissing)
	})
	data, release := packageForVersion(t, "3.4.3")
	zipPath := writePackageFile(t, data)

	_, err := inst.Install(context.Background(), release, zipPath, nil)
	if !errors.Is(err, ErrDependencyMissing) {
		t.Fatalf("Install error = %v, want ErrDependencyMissing", err)
	}
	if !strings.Contains(err.Error(), "libfoo.so.1") {
		t.Fatalf("Install error = %v, want missing library detail", err)
	}
	if got := mustReadTestFile(t, layout.Binary); got != string(original) {
		t.Fatal("binary changed despite dependency failure")
	}
	if _, statErr := os.Stat(layout.ModDir); !os.IsNotExist(statErr) {
		t.Fatalf("mod dir should not exist, stat err = %v", statErr)
	}
}

func TestInstallerReinstallRepairsIncompleteInstallation(t *testing.T) {
	layout, _ := newTestLayout(t)
	inst := newTestInstaller(layout)
	data, release := packageForVersion(t, "3.4.3")
	zipPath := writePackageFile(t, data)
	if _, err := inst.Install(context.Background(), release, zipPath, nil); err != nil {
		t.Fatalf("initial Install: %v", err)
	}
	if err := os.Remove(layout.Marker); err != nil {
		t.Fatal(err)
	}
	broken := inst.Inspect()
	if !broken.NeedsRepair || broken.CanEnable || len(broken.Issues) == 0 {
		t.Fatalf("expected NeedsRepair after marker removal: %+v", broken)
	}
	if _, err := inst.Install(context.Background(), release, zipPath, nil); err != nil {
		t.Fatalf("repair Install: %v", err)
	}
	repaired := inst.Inspect()
	if !repaired.CanEnable || repaired.NeedsRepair {
		t.Fatalf("expected repaired state: %+v", repaired)
	}
	if got := strings.TrimSpace(mustReadTestFile(t, layout.Marker)); got != layout.ModDir {
		t.Fatalf("marker = %q after repair", got)
	}
}

func TestInstallerRejectsInvalidPackageMetadata(t *testing.T) {
	layout, original := newTestLayout(t)
	inst := newTestInstaller(layout)
	data, release := packageForVersion(t, "3.4.3")
	zipPath := writePackageFile(t, data)

	wrongVersion := release
	wrongVersion.Version = "9.9.9"
	if _, err := inst.Install(context.Background(), wrongVersion, zipPath, nil); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("version mismatch error = %v, want ErrInvalidPackage", err)
	}
	wrongSHA := release
	wrongSHA.SHA256 = fakeSHA("deadbeef")
	wrongSHA.ID = wrongSHA.SHA256
	if _, err := inst.Install(context.Background(), wrongSHA, zipPath, nil); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("sha mismatch error = %v, want ErrInvalidPackage", err)
	}
	if got := mustReadTestFile(t, layout.Binary); got != string(original) {
		t.Fatal("binary changed despite invalid package")
	}
}
