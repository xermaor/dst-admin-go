package game

import (
	"os"
	"path/filepath"
	"testing"

	"dst-admin-go/internal/service/levelConfig"
)

func writeLaunchTestFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

func TestResolveLinuxLaunchTargetLegacyAndManaged(t *testing.T) {
	dir := t.TempDir()
	bin64 := filepath.Join(dir, "bin64")
	x64Path := filepath.Join(bin64, dstX64BinaryName)
	legacyPath := filepath.Join(bin64, dstLegacyLuaJITBinary)
	writeLaunchTestFile(t, x64Path, []byte("\x7fELF"), 0o755)
	writeLaunchTestFile(t, legacyPath, []byte("\x7fELF"), 0o755)

	target := resolveLinuxLaunchTarget(100, dir, levelConfig.RuntimeModeLuaJIT)
	if target.executable != "./"+dstLegacyLuaJITBinary || !target.legacyJIT {
		t.Fatalf("legacy v1 install should launch _luajit: %+v", target)
	}
	target = resolveLinuxLaunchTarget(100, dir, levelConfig.RuntimeModeGame)
	if target.executable != "./"+dstX64BinaryName || target.legacyJIT {
		t.Fatalf("game mode must use base x64 binary: %+v", target)
	}

	writeLaunchTestFile(t, x64Path, []byte(managedLauncherPrefix+"exec x\n"), 0o755)
	target = resolveLinuxLaunchTarget(100, dir, levelConfig.RuntimeModeLuaJIT)
	if target.executable != "./"+dstX64BinaryName || target.legacyJIT {
		t.Fatalf("managed v2 launcher must take precedence over legacy _luajit: %+v", target)
	}

	if err := os.Remove(legacyPath); err != nil {
		t.Fatal(err)
	}
	target = resolveLinuxLaunchTarget(100, dir, levelConfig.RuntimeModeLuaJIT)
	if target.executable != "./"+dstX64BinaryName || target.legacyJIT {
		t.Fatalf("missing legacy binary must fall back to managed base: %+v", target)
	}

	target = resolveLinuxLaunchTarget(32, dir, levelConfig.RuntimeModeGame)
	if target.binDir != "bin" || target.executable != "./dontstarve_dedicated_server_nullrenderer" {
		t.Fatalf("32-bit target mismatch: %+v", target)
	}
}

func TestRuntimeModeFromProcessArgs(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		expected string
		known    bool
	}{
		{
			name:     "managed exec with jit arg",
			args:     []string{"/dst/bin64/" + dstX64BinaryName + "_1", "-cluster", "C", "-shard", "Master", "-lua_vm_type=jit"},
			expected: levelConfig.RuntimeModeLuaJIT,
			known:    true,
		},
		{
			name:     "separate jit_gen arg",
			args:     []string{"./" + dstX64BinaryName, "-lua_vm_type", "jit_gen"},
			expected: levelConfig.RuntimeModeArenaGC,
			known:    true,
		},
		{
			name:     "legacy luajit binary",
			args:     []string{"./" + dstLegacyLuaJITBinary},
			expected: levelConfig.RuntimeModeLuaJIT,
			known:    true,
		},
		{
			name:     "managed base without vm arg defaults to game",
			args:     []string{"/dst/bin64/" + dstX64BinaryName + "_1"},
			expected: levelConfig.RuntimeModeGame,
			known:    true,
		},
		{
			name:     "unknown vm type is unknown",
			args:     []string{"./" + dstX64BinaryName, "-lua_vm_type=unknown"},
			expected: "",
			known:    false,
		},
	}
	for _, tc := range cases {
		mode, known := runtimeModeFromProcessArgs(tc.args)
		if mode != tc.expected || known != tc.known {
			t.Fatalf("%s: got (%q, %v), want (%q, %v)", tc.name, mode, known, tc.expected, tc.known)
		}
	}
}

func TestIsDstServerExecutableRecognizesManagedOriginal(t *testing.T) {
	for _, name := range []string{
		"dontstarve_dedicated_server_nullrenderer",
		dstX64BinaryName,
		dstX64BinaryName + "_1",
		dstLegacyLuaJITBinary,
	} {
		if !isDstServerExecutable("./" + name) {
			t.Fatalf("expected %q to be recognized as DST server", name)
		}
	}
	if isDstServerExecutable("./other-binary") {
		t.Fatal("unrelated executable must not be recognized")
	}
}
