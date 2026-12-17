package luajit

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"dst-admin-go/internal/luajit/launcher"
	"dst-admin-go/internal/platform/config"
	"dst-admin-go/internal/service/dstConfig"
)

const (
	dstBinaryRelative  = "bin64/" + launcher.BinaryName
	dstServerBinary    = launcher.BinaryName
	launcherPrefixText = launcher.Prefix
	lockFileName       = launcher.LockName
	opsLockFileName    = ".dst-admin-luajit.ops.lock"
	transactionDirName = launcher.TransactionDirName
)

// InstallLayout describes every filesystem path used by a LuaJIT2
// installation inside one DST dedicated server installation root.
type InstallLayout struct {
	Root           string `json:"root"`
	Binary         string `json:"binary"`
	BinaryOriginal string `json:"binaryOriginal"`
	ModDir         string `json:"modDir"`
	LibDir         string `json:"libDir"`
	LibInjector    string `json:"libInjector"`
	Marker         string `json:"marker"`
	ReleaseMeta    string `json:"releaseMeta"`
	Launcher       string `json:"launcher"`
	TransactionDir string `json:"transactionDir"`
}

// Supported reports whether this process can install and run LuaJIT2.
// The returned reason is human readable (Chinese) when unsupported.
func Supported() (bool, string) {
	if runtime.GOOS != "linux" {
		return false, "LuaJIT2 仅支持 Linux x86-64 平台（当前系统: " + runtime.GOOS + "）"
	}
	if runtime.GOARCH != "amd64" {
		return false, "LuaJIT2 仅支持 x86-64 架构（当前架构: " + runtime.GOARCH + "）"
	}
	return true, ""
}

// ResolveLayout reads the cluster DST configuration and locates the DST
// dedicated server installation root containing the 64-bit server binary.
func ResolveLayout(cfg *config.Config, dstCfg dstConfig.Config) (*InstallLayout, error) {
	if dstCfg == nil {
		return nil, fmt.Errorf("%w: 未配置 DST 专用服务器安装目录", ErrNotFound)
	}
	dcfg, err := dstCfg.GetDstConfig("")
	if err != nil {
		return nil, fmt.Errorf("读取 DST 配置失败: %w", err)
	}
	forceDir := strings.TrimSpace(dcfg.Force_install_dir)
	if forceDir == "" {
		return nil, fmt.Errorf("%w: 未配置 DST 安装目录 force_install_dir", ErrNotFound)
	}
	if dcfg.Beta == 1 && !strings.HasSuffix(forceDir, "-beta") {
		forceDir += "-beta"
	}

	candidates := make([]string, 0, 5)
	addCandidate := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		clean := filepath.Clean(dir)
		for _, existing := range candidates {
			if existing == clean {
				return
			}
		}
		candidates = append(candidates, clean)
	}
	addCandidate(forceDir)
	if strings.EqualFold(filepath.Base(filepath.Clean(forceDir)), "bin64") {
		addCandidate(filepath.Dir(filepath.Clean(forceDir)))
	}
	if strings.TrimSpace(dcfg.DoNotStarveServerDirectory) != "" {
		addCandidate(dcfg.DoNotStarveServerDirectory)
	}
	addCandidate(filepath.Join(forceDir, "dst"))

	var root string
	for _, candidate := range candidates {
		abs, absErr := filepath.Abs(candidate)
		if absErr != nil {
			continue
		}
		if layoutRootExists(abs) {
			root = abs
			break
		}
	}
	if root == "" {
		return nil, fmt.Errorf("%w: 未找到 DST 专用服务器安装目录（缺少 %s）", ErrNotFound, dstBinaryRelative)
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	layout := newInstallLayout(root)
	if hasLauncherPrefix(layout.Binary) {
		if class, ok := elfClass(layout.BinaryOriginal); ok && class != 2 {
			return nil, fmt.Errorf("%w: 仅支持 64 位 DST 专用服务器", ErrUnsupported)
		}
	} else if class, ok := elfClass(layout.Binary); ok && class != 2 {
		return nil, fmt.Errorf("%w: 仅支持 64 位 DST 专用服务器", ErrUnsupported)
	}
	return layout, nil
}

func newInstallLayout(root string) *InstallLayout {
	binary := filepath.Join(root, "bin64", dstServerBinary)
	modDir := filepath.Join(root, "mods", "DontStarveLuaJIT2")
	// DST runs from bin64, so its loader searches bin64/lib64 for preloaded
	// libraries. Keep the injector stub where the managed launcher loads it.
	libDir := filepath.Join(root, "bin64", "lib64")
	return &InstallLayout{
		Root:           root,
		Binary:         binary,
		BinaryOriginal: binary + "_1",
		ModDir:         modDir,
		LibDir:         libDir,
		LibInjector:    filepath.Join(libDir, "libInjector.so"),
		Marker:         filepath.Join(root, "data", "unsafedata", "ds_luajit_injector.path"),
		ReleaseMeta:    filepath.Join(modDir, "dst_admin_release.json"),
		Launcher:       binary,
		TransactionDir: filepath.Join(root, transactionDirName),
	}
}

// legacyLibInjectorPath is the stub location used by older panel builds.
func legacyLibInjectorPath(root string) string {
	return filepath.Join(root, "lib64", "libInjector.so")
}

func layoutRootExists(root string) bool {
	binary := filepath.Join(root, "bin64", dstServerBinary)
	if regularFileExists(binary) || regularFileExists(binary+"_1") {
		return true
	}
	return false
}

func regularFileExists(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func hasLauncherPrefix(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	header := make([]byte, len(launcherPrefixText))
	if _, err := io.ReadFull(f, header); err != nil {
		return false
	}
	return bytes.Equal(header, []byte(launcherPrefixText))
}

func isELFMagic(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return magic[0] == 0x7f && magic[1] == 'E' && magic[2] == 'L' && magic[3] == 'F'
}

func elfClass(path string) (byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	var header [6]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return 0, false
	}
	if header[0] != 0x7f || header[1] != 'E' || header[2] != 'L' || header[3] != 'F' {
		return 0, false
	}
	return header[4], true
}

func isELF64Binary(path string) bool {
	class, ok := elfClass(path)
	return ok && class == 2
}
