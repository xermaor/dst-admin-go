// Package launcher builds and maintains the managed DST LuaJIT2 launcher.
// It is a leaf package so the game process layer can upgrade launchers without
// importing the higher-level LuaJIT service package.
package launcher

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"dst-admin-go/internal/platform/fsutil"
)

const (
	// Prefix identifies launcher scripts managed by this panel.
	Prefix = "#!/bin/sh\n# DST Admin LuaJIT launcher v1\n"
	// BinaryName is the 64-bit DST dedicated server binary inside bin64.
	BinaryName = "dontstarve_dedicated_server_nullrenderer_x64"
	// LockName is locked by the launcher to prevent installing while running.
	LockName = ".dst-admin-luajit.lock"
	// TransactionDirName is checked by the launcher before starting.
	TransactionDirName = ".dst-admin-luajit-transaction"
)

func escapeDoubleQuoted(value string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		`$`, `\$`,
		"`", "\\`",
	)
	return replacer.Replace(value)
}

// Script returns the managed launcher script for a DST installation root.
func Script(root string) ([]byte, error) {
	root = filepath.Clean(root)
	binDir := filepath.Join(root, "bin64")
	modDir := filepath.Join(root, "mods", "DontStarveLuaJIT2")
	relMod, err := filepath.Rel(binDir, modDir)
	if err != nil {
		return nil, err
	}
	relRoot, err := filepath.Rel(binDir, root)
	if err != nil {
		return nil, err
	}
	modLibDir := filepath.Join(modDir, "bin64", "linux", "lib64")
	originalName := BinaryName + "_1"

	var b strings.Builder
	b.WriteString(Prefix)
	b.WriteString("set -eu\n")
	b.WriteString(`bin_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)` + "\n")
	b.WriteString(`mod_root="$bin_dir"/` + escapeDoubleQuoted(relMod) + "\n")
	b.WriteString(`install_root="$bin_dir"/` + escapeDoubleQuoted(relRoot) + "\n")
	b.WriteString(`exec 9>"$install_root/` + LockName + `"` + "\n")
	b.WriteString("flock -s -n 9 || exit 75\n")
	b.WriteString(`[ ! -d "$install_root/` + TransactionDirName + `" ] || rmdir "$install_root/` + TransactionDirName + `" 2>/dev/null || exit 75` + "\n")
	b.WriteString(`export LD_LIBRARY_PATH="$bin_dir/lib64:`)
	b.WriteString(escapeDoubleQuoted(modLibDir))
	b.WriteString(`:$mod_root/deps${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"` + "\n")
	b.WriteString(`export DS_LUAJIT_INJECTOR="$mod_root/libInjector.so"` + "\n")
	b.WriteString(`export DS_LUAJIT_INJECTOR_DIR="$mod_root"` + "\n")
	b.WriteString(`export DS_LUAJIT_PLUGIN_DIR="$mod_root/plugins"` + "\n")
	b.WriteString(`export LD_PRELOAD="$bin_dir/lib64/libInjector.so"` + "\n")
	b.WriteString(`cd "$bin_dir"` + "\n")
	b.WriteString(`exec "$bin_dir/` + originalName + `" "$@"` + "\n")
	return []byte(b.String()), nil
}

// HasPrefix reports whether path starts with the managed launcher marker.
func HasPrefix(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	header := make([]byte, len(Prefix))
	if _, err := f.Read(header); err != nil {
		return false
	}
	return bytes.Equal(header, []byte(Prefix))
}

func regularFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

var ensureMu sync.Mutex

// EnsureManaged upgrades an existing managed launcher to the current script
// and migrates libInjector.so to bin64/lib64. Unmanaged binaries are untouched.
func EnsureManaged(root string) (bool, error) {
	ensureMu.Lock()
	defer ensureMu.Unlock()
	root = strings.TrimSpace(root)
	if root == "" {
		return false, nil
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false, err
	}
	root = filepath.Clean(absRoot)
	binDir := filepath.Join(root, "bin64")
	binary := filepath.Join(binDir, BinaryName)
	info, err := os.Lstat(binary)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() || !HasPrefix(binary) {
		return false, nil
	}

	changed := false
	injector := filepath.Join(binDir, "lib64", "libInjector.so")
	if !regularFile(injector) {
		sources := []string{
			filepath.Join(root, "lib64", "libInjector.so"),
			filepath.Join(root, "mods", "DontStarveLuaJIT2", "bin64", "linux", "lib64", "libInjector.so"),
			filepath.Join(root, "mods", "DontStarveLuaJIT2", "libInjector.so"),
		}
		copied := false
		for _, source := range sources {
			if !regularFile(source) {
				continue
			}
			if err := fsutil.CopyFile(source, injector, 0o755); err != nil {
				return changed, fmt.Errorf("迁移 libInjector.so 失败: %w", err)
			}
			copied = true
			changed = true
			break
		}
		if !copied {
			return changed, fmt.Errorf("LuaJIT 启动器存在但缺少 libInjector.so，请重新安装 LuaJIT2")
		}
	}

	desired, err := Script(root)
	if err != nil {
		return changed, err
	}
	current, err := os.ReadFile(binary)
	if err != nil {
		return changed, err
	}
	if !bytes.Equal(current, desired) {
		if err := fsutil.AtomicWriteFile(binary, desired, 0o755); err != nil {
			return changed, fmt.Errorf("升级 LuaJIT 启动器失败: %w", err)
		}
		changed = true
	}
	return changed, nil
}
