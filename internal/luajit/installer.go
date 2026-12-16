package luajit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"dst-admin-go/internal/platform/fsutil"
	"dst-admin-go/internal/platform/locks"
)

const (
	markerFileMode  fs.FileMode = 0o644
	wrapperFileMode fs.FileMode = 0o755
	releaseMetaMode fs.FileMode = 0o644
	packageFilePerm fs.FileMode = 0o755
)

// ReleaseMeta is persisted as mods/DontStarveLuaJIT2/dst_admin_release.json.
type ReleaseMeta struct {
	ReleaseID   string    `json:"releaseId"`
	Version     string    `json:"version"`
	Revision    string    `json:"revision,omitempty"`
	Channel     string    `json:"channel,omitempty"`
	InstalledAt time.Time `json:"installedAt"`
}

// InstallState describes the inspected LuaJIT2 installation for one layout.
type InstallState struct {
	Installed      bool     `json:"installed"`
	ReleaseID      string   `json:"installedReleaseId"`
	Version        string   `json:"version"`
	Revision       string   `json:"revision"`
	Channel        string   `json:"channel"`
	CanEnable      bool     `json:"canEnable"`
	PackageVersion string   `json:"packageVersion"`
	NeedsRepair    bool     `json:"needsRepair"`
	Issues         []string `json:"issues"`
}

// Installer performs transactional LuaJIT2 package installation and removal.
type Installer struct {
	layout          *InstallLayout
	now             func() time.Time
	checkStopped    func(ctx context.Context, layout *InstallLayout) error
	platformCheck   func() error
	dependencyCheck func(extractedRoot string) ([]string, error)
}

// NewInstaller constructs an Installer for layout.
func NewInstaller(layout *InstallLayout) *Installer {
	return &Installer{
		layout: layout,
		now:    time.Now,
		platformCheck: func() error {
			if ok, reason := Supported(); !ok {
				return fmt.Errorf("%w: %s", ErrUnsupported, reason)
			}
			return nil
		},
		dependencyCheck: func(extractedRoot string) ([]string, error) {
			var extraDirs []string
			if layout != nil {
				extraDirs = append(extraDirs,
					filepath.Join(layout.Root, "bin64", "lib64"),
					filepath.Join(layout.Root, "bin64"),
					layout.LibDir,
					filepath.Join(layout.ModDir, "bin64", "linux", "lib64"),
				)
			}
			return CheckDependenciesWithDirs(extractedRoot, extraDirs...)
		},
	}
}

// SetCheckStopped overrides the running-process check (used by tests and
// upper layers that share a process monitor).
func (i *Installer) SetCheckStopped(fn func(ctx context.Context, layout *InstallLayout) error) {
	if i != nil {
		i.checkStopped = fn
	}
}

// SetPlatformCheck overrides the platform support check.
func (i *Installer) SetPlatformCheck(fn func() error) {
	if i != nil {
		i.platformCheck = fn
	}
}

// SetDependencyCheck overrides the static library dependency check.
func (i *Installer) SetDependencyCheck(fn func(extractedRoot string) ([]string, error)) {
	if i != nil {
		i.dependencyCheck = fn
	}
}

type processSnapshot struct {
	PID     int
	Cmdline []string
	Exe     string
	Cwd     string
}

func parseProcCmdline(data []byte) []string {
	trimmed := strings.TrimRight(string(data), "\x00")
	if trimmed == "" {
		return nil
	}
	raw := strings.Split(trimmed, "\x00")
	args := make([]string, 0, len(raw))
	for _, arg := range raw {
		if arg != "" {
			args = append(args, arg)
		}
	}
	return args
}

func scanProcessSnapshots() ([]processSnapshot, error) {
	if runtime.GOOS != "linux" {
		return nil, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	out := make([]processSnapshot, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil {
			continue
		}
		dir := filepath.Join("/proc", entry.Name())
		data, readErr := os.ReadFile(filepath.Join(dir, "cmdline"))
		if readErr != nil {
			continue
		}
		args := parseProcCmdline(data)
		if len(args) == 0 {
			continue
		}
		exe, _ := os.Readlink(filepath.Join(dir, "exe"))
		cwd, _ := os.Readlink(filepath.Join(dir, "cwd"))
		out = append(out, processSnapshot{
			PID:     pid,
			Cmdline: args,
			Exe:     exe,
			Cwd:     cwd,
		})
	}
	return out, nil
}

func pathWithinRoot(root, candidate string) bool {
	if root == "" || candidate == "" {
		return false
	}
	root = filepath.Clean(root)
	candidate = filepath.Clean(candidate)
	rel, err := filepath.Rel(root, candidate)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// ProcessMatchesLayout reports whether a process command line or executable
// references a dontstarve_* binary located under layout.Root. It handles
// relative argv[0] values resolved against the process working directory and
// interpreter/binfmt wrappers (qemu/rosetta) where the DST binary appears as a
// later argv token.
func ProcessMatchesLayout(p processSnapshot, layout *InstallLayout) bool {
	if layout == nil || strings.TrimSpace(layout.Root) == "" {
		return false
	}
	match := func(raw string) bool {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return false
		}
		// Strip an optional key=value prefix from wrapper arguments.
		if idx := strings.IndexByte(raw, '='); idx > 0 && !strings.ContainsAny(raw[:idx], `/\`) {
			raw = raw[idx+1:]
		}
		base := filepath.Base(raw)
		if !strings.HasPrefix(base, "dontstarve_") {
			return false
		}
		candidate := raw
		if !filepath.IsAbs(candidate) {
			if p.Cwd == "" {
				return false
			}
			candidate = filepath.Join(p.Cwd, candidate)
		}
		return pathWithinRoot(layout.Root, candidate)
	}
	if match(p.Exe) {
		return true
	}
	for _, arg := range p.Cmdline {
		if match(arg) {
			return true
		}
	}
	return false
}

func matchingProcesses(snapshots []processSnapshot, layout *InstallLayout, selfPID int) []processSnapshot {
	matches := make([]processSnapshot, 0, 1)
	for _, snap := range snapshots {
		if selfPID > 0 && snap.PID == selfPID {
			continue
		}
		if ProcessMatchesLayout(snap, layout) {
			matches = append(matches, snap)
		}
	}
	return matches
}

// CheckStopped returns ErrRunning when a DST server process from this
// installation layout is currently running. On non-Linux platforms it is a
// no-op because LuaJIT installation is unsupported there.
func (i *Installer) CheckStopped(ctx context.Context) error {
	if i == nil || i.layout == nil {
		return nil
	}
	if i.checkStopped != nil {
		return i.checkStopped(ctx, i.layout)
	}
	if runtime.GOOS != "linux" {
		return nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	snapshots, err := scanProcessSnapshots()
	if err != nil {
		return fmt.Errorf("扫描 DST 运行进程失败: %w", err)
	}
	matches := matchingProcesses(snapshots, i.layout, os.Getpid())
	if len(matches) > 0 {
		return fmt.Errorf("%w: 检测到 DST 世界正在运行，请先停止所有世界", ErrRunning)
	}
	return nil
}

func appendIssue(issues *[]string, seen map[string]struct{}, msg string) {
	if _, ok := seen[msg]; ok {
		return
	}
	seen[msg] = struct{}{}
	*issues = append(*issues, msg)
}

func readPackageVersion(modDir string) string {
	data, err := os.ReadFile(filepath.Join(modDir, "modinfo.lua"))
	if err != nil {
		return ""
	}
	match := versionPattern.FindSubmatch(data)
	if len(match) < 2 {
		return ""
	}
	return strings.TrimSpace(string(match[1]))
}

// Inspect checks the installation layout and reports its current state.
func (i *Installer) Inspect() InstallState {
	state := InstallState{Issues: []string{}}
	if i == nil || i.layout == nil {
		return state
	}
	layout := i.layout
	issues := make([]string, 0, 4)
	seen := make(map[string]struct{})

	metaExists := false
	metaValid := false
	var meta ReleaseMeta
	if data, err := os.ReadFile(layout.ReleaseMeta); err == nil {
		metaExists = true
		if jsonErr := json.Unmarshal(data, &meta); jsonErr == nil && meta.Version != "" && meta.ReleaseID != "" {
			metaValid = true
			state.ReleaseID = meta.ReleaseID
			state.Version = meta.Version
			state.Revision = meta.Revision
			state.Channel = meta.Channel
		} else {
			appendIssue(&issues, seen, "安装元数据损坏")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		appendIssue(&issues, seen, "无法读取安装元数据")
	}

	modInfo, modErr := os.Lstat(layout.ModDir)
	modExists := modErr == nil && modInfo.IsDir()
	binaryExists := regularFileExists(layout.Binary)
	binaryIsWrapper := binaryExists && hasLauncherPrefix(layout.Binary)
	binaryIsELF := binaryExists && isELFMagic(layout.Binary)
	originalExists := regularFileExists(layout.BinaryOriginal)
	originalIsELF64 := originalExists && isELF64Binary(layout.BinaryOriginal)
	_, markerStatErr := os.Lstat(layout.Marker)
	markerExists := markerStatErr == nil
	markerMatches := false
	if data, err := os.ReadFile(layout.Marker); err == nil {
		markerMatches = strings.TrimSpace(string(data)) == strings.TrimSpace(layout.ModDir)
	}
	libExists := regularFileExists(layout.LibInjector)

	if modExists {
		state.PackageVersion = readPackageVersion(layout.ModDir)
	}

	state.Installed = metaValid && modExists
	if state.Installed {
		if !binaryExists {
			appendIssue(&issues, seen, "启动入口缺失")
		} else if !binaryIsWrapper {
			if binaryIsELF {
				appendIssue(&issues, seen, "启动入口已被原版程序覆盖")
			} else {
				appendIssue(&issues, seen, "启动入口不是托管启动器")
			}
		}
		if !originalExists {
			appendIssue(&issues, seen, "原程序备份缺失（"+filepath.Base(layout.BinaryOriginal)+"）")
		} else if !originalIsELF64 {
			appendIssue(&issues, seen, "原程序备份不是有效的 64 位 ELF 文件")
		}
		if !markerExists {
			appendIssue(&issues, seen, "注入标记文件缺失")
		} else if !markerMatches {
			appendIssue(&issues, seen, "注入标记内容不匹配")
		}
		if !libExists {
			appendIssue(&issues, seen, "libInjector.so 缺失")
		}
		if state.PackageVersion == "" {
			appendIssue(&issues, seen, "无法读取 Mod 版本（modinfo.lua）")
		} else if meta.Version != "" && state.PackageVersion != meta.Version {
			appendIssue(&issues, seen, "Mod 版本与安装元数据不一致")
		}
		state.CanEnable = len(issues) == 0
		state.NeedsRepair = !state.CanEnable
	} else {
		artifacts := binaryIsWrapper || metaExists || modExists || markerExists || libExists
		if artifacts {
			if binaryIsWrapper && !originalExists {
				appendIssue(&issues, seen, "原程序备份缺失（"+filepath.Base(layout.BinaryOriginal)+"）")
			}
			if metaExists && !metaValid {
				appendIssue(&issues, seen, "安装元数据损坏或缺失字段")
			}
			if modExists && !metaExists {
				appendIssue(&issues, seen, "Mod 目录存在但缺少安装元数据")
			}
			if metaExists && !modExists {
				appendIssue(&issues, seen, "安装元数据存在但 Mod 目录缺失")
			}
			if markerExists && !markerMatches {
				appendIssue(&issues, seen, "注入标记内容不匹配")
			}
			if libExists && !metaValid {
				appendIssue(&issues, seen, "检测到不完整的 LuaJIT2 安装文件")
			}
			if len(issues) == 0 {
				appendIssue(&issues, seen, "检测到不完整的 LuaJIT2 安装")
			}
			state.NeedsRepair = true
		}
		state.CanEnable = false
	}
	state.Issues = issues
	return state
}

func (i *Installer) report(onProgress func(stage string, percent int, detail string), stage string, percent int, detail string) {
	if onProgress != nil {
		onProgress(stage, percent, detail)
	}
}

func escapeShellDoubleQuoted(value string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		`$`, `\$`,
		"`", "\\`",
	)
	return replacer.Replace(value)
}

func launcherScript(layout *InstallLayout) []byte {
	modLibDir := filepath.Join(layout.ModDir, "bin64", "linux", "lib64")
	var b strings.Builder
	b.WriteString(launcherPrefixText)
	b.WriteString(`export LD_LIBRARY_PATH="`)
	b.WriteString(escapeShellDoubleQuoted(layout.LibDir))
	b.WriteString(":")
	b.WriteString(escapeShellDoubleQuoted(modLibDir))
	b.WriteString(`:$LD_LIBRARY_PATH"`)
	b.WriteByte('\n')
	b.WriteString(`exec "`)
	b.WriteString(escapeShellDoubleQuoted(layout.BinaryOriginal))
	b.WriteString(`" "$@"`)
	b.WriteByte('\n')
	return []byte(b.String())
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func removeExistingTarget(root, relPath string) error {
	target, _, err := safeParent(root, relPath)
	if err != nil {
		return err
	}
	info, statErr := os.Lstat(target)
	if errors.Is(statErr, fs.ErrNotExist) {
		return nil
	}
	if statErr != nil {
		return statErr
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: refusing to remove symbolic link %q", ErrInvalidPackage, relPath)
	}
	if info.IsDir() {
		return os.RemoveAll(target)
	}
	return os.Remove(target)
}

func relPathFrom(root, target string) (string, error) {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: path escapes installation root: %q", ErrInvalidPackage, target)
	}
	return rel, nil
}

// Install validates and installs a LuaJIT2 release archive transactionally.
func (i *Installer) Install(ctx context.Context, release Release, sourceZipPath string, onProgress func(stage string, percent int, detail string)) (InstallState, error) {
	if i == nil || i.layout == nil {
		return InstallState{}, fmt.Errorf("%w: 未初始化安装布局", ErrUnsupported)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if i.platformCheck != nil {
		if err := i.platformCheck(); err != nil {
			return InstallState{}, err
		}
	}
	layout := i.layout
	expected := strings.ToLower(strings.TrimSpace(release.SHA256))
	if expected == "" {
		expected = strings.ToLower(strings.TrimSpace(release.ID))
	}
	if !IsValidSHA256(expected) {
		return InstallState{}, fmt.Errorf("%w: 无效的发布摘要", ErrInvalidPackage)
	}
	if release.ID != "" && strings.ToLower(release.ID) != expected {
		return InstallState{}, fmt.Errorf("%w: 发布 ID 与 SHA-256 不一致", ErrInvalidPackage)
	}
	if strings.TrimSpace(release.Version) == "" {
		return InstallState{}, fmt.Errorf("%w: 发布版本为空", ErrInvalidPackage)
	}
	if strings.TrimSpace(sourceZipPath) == "" {
		return InstallState{}, fmt.Errorf("%w: 安装包路径为空", ErrInvalidPackage)
	}
	zipInfo, err := os.Stat(sourceZipPath)
	if err != nil || !zipInfo.Mode().IsRegular() {
		return InstallState{}, fmt.Errorf("%w: 无法读取安装包", ErrInvalidPackage)
	}
	if zipInfo.Size() <= 0 || zipInfo.Size() > MaxArchiveBytes {
		return InstallState{}, fmt.Errorf("%w: 安装包大小超出限制", ErrInvalidPackage)
	}
	if release.Size > 0 && zipInfo.Size() != release.Size {
		return InstallState{}, fmt.Errorf("%w: 安装包大小不匹配", ErrInvalidPackage)
	}

	i.report(onProgress, "prepare", 5, "获取安装根目录锁")
	lock, err := locks.AcquireFileLock(ctx, filepath.Join(layout.Root, lockFileName))
	if err != nil {
		return InstallState{}, fmt.Errorf("获取安装根目录锁失败: %w", err)
	}
	defer func() { _ = lock.Release() }()

	if err := i.CheckStopped(ctx); err != nil {
		return InstallState{}, err
	}
	if _, err := RecoverTransaction(layout.Root); err != nil {
		return InstallState{}, fmt.Errorf("恢复上次未完成事务失败: %w", err)
	}

	i.report(onProgress, "verify", 15, "校验安装包摘要")
	digest, err := fileSHA256(sourceZipPath)
	if err != nil {
		return InstallState{}, fmt.Errorf("%w: 计算安装包摘要失败: %v", ErrInvalidPackage, err)
	}
	if digest != expected {
		return InstallState{}, fmt.Errorf("%w: 安装包 SHA-256 不匹配", ErrInvalidPackage)
	}

	staging, err := os.MkdirTemp(layout.Root, ".validate-*")
	if err != nil {
		return InstallState{}, fmt.Errorf("创建校验目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	info, err := UnpackArchive(sourceZipPath, staging)
	if err != nil {
		return InstallState{}, err
	}
	if info.Version != release.Version {
		return InstallState{}, fmt.Errorf("%w: 安装包版本 %q 与发布版本 %q 不一致", ErrInvalidPackage, info.Version, release.Version)
	}

	i.report(onProgress, "verify", 25, "检查运行库依赖")
	if i.dependencyCheck != nil {
		missing, depErr := i.dependencyCheck(staging)
		if depErr != nil {
			switch {
			case errors.Is(depErr, ErrUnsupported):
				// The platform check already gates real installation; tests
				// and cross-platform builds skip host ELF inspection.
			case errors.Is(depErr, ErrDependencyMissing):
				return InstallState{}, fmt.Errorf("%w: %s", ErrDependencyMissing, strings.Join(missing, ", "))
			case len(missing) > 0 && errors.Is(depErr, ErrInvalidPackage):
				return InstallState{}, fmt.Errorf("%w: %s", ErrDependencyMissing, strings.Join(missing, ", "))
			default:
				return InstallState{}, depErr
			}
		} else if len(missing) > 0 {
			return InstallState{}, fmt.Errorf("%w: %s", ErrDependencyMissing, strings.Join(missing, ", "))
		}
	}

	if err := i.CheckStopped(ctx); err != nil {
		return InstallState{}, err
	}

	// Validate the current launcher entry before touching any on-disk target.
	binaryInfo, statErr := os.Lstat(layout.Binary)
	if errors.Is(statErr, fs.ErrNotExist) {
		return InstallState{}, fmt.Errorf("%w: DST 启动入口缺失", ErrNotFound)
	}
	if statErr != nil {
		return InstallState{}, fmt.Errorf("检查 DST 启动入口失败: %w", statErr)
	}
	if binaryInfo.Mode()&os.ModeSymlink != 0 || !binaryInfo.Mode().IsRegular() {
		return InstallState{}, fmt.Errorf("%w: 检测到第三方启动器，请先恢复原版启动入口", ErrThirdPartyLauncher)
	}
	if hasLauncherPrefix(layout.Binary) {
		if !regularFileExists(layout.BinaryOriginal) {
			return InstallState{}, fmt.Errorf("%w: 原程序备份缺失，无法继续安装", ErrNotFound)
		}
		if !isELF64Binary(layout.BinaryOriginal) {
			return InstallState{}, fmt.Errorf("%w: 原程序备份不是有效的 64 位 ELF 文件", ErrUnsupported)
		}
	} else if isELFMagic(layout.Binary) {
		if class, ok := elfClass(layout.Binary); !ok || class != 2 {
			return InstallState{}, fmt.Errorf("%w: 仅支持 64 位 DST 专用服务器", ErrUnsupported)
		}
	} else {
		return InstallState{}, fmt.Errorf("%w: 检测到第三方启动器，请先恢复原版启动入口", ErrThirdPartyLauncher)
	}
	firstInstall := !regularFileExists(layout.BinaryOriginal)

	relMod, err := relPathFrom(layout.Root, layout.ModDir)
	if err != nil {
		return InstallState{}, err
	}
	relMarker, err := relPathFrom(layout.Root, layout.Marker)
	if err != nil {
		return InstallState{}, err
	}
	relLib, err := relPathFrom(layout.Root, layout.LibInjector)
	if err != nil {
		return InstallState{}, err
	}
	relBinary, err := relPathFrom(layout.Root, layout.Binary)
	if err != nil {
		return InstallState{}, err
	}
	relOriginal, err := relPathFrom(layout.Root, layout.BinaryOriginal)
	if err != nil {
		return InstallState{}, err
	}
	relMeta, err := relPathFrom(layout.Root, layout.ReleaseMeta)
	if err != nil {
		return InstallState{}, err
	}
	targets := []string{relMod, relMarker, relLib, relBinary, relOriginal}
	tx, err := BeginTransaction(layout.Root, targets)
	if err != nil {
		return InstallState{}, err
	}
	rollback := func(cause error) (InstallState, error) {
		if rbErr := tx.Rollback(); rbErr != nil {
			return InstallState{}, fmt.Errorf("%w（回滚失败: %v）", cause, rbErr)
		}
		return InstallState{}, cause
	}

	i.report(onProgress, "install", 45, "备份原程序")
	if firstInstall {
		if err := fsutil.CopyFile(layout.Binary, layout.BinaryOriginal, wrapperFileMode); err != nil {
			return rollback(fmt.Errorf("保留原程序失败: %w", err))
		}
	}

	i.report(onProgress, "install", 55, "复制 Mod 文件")
	if err := removeExistingTarget(layout.Root, relMod); err != nil {
		return rollback(fmt.Errorf("清理旧 Mod 目录失败: %w", err))
	}
	if err := fsutil.CopyDir(staging, layout.ModDir); err != nil {
		return rollback(fmt.Errorf("复制 Mod 目录失败: %w", err))
	}
	_ = os.Chmod(layout.ModDir, 0o755)

	i.report(onProgress, "install", 65, "安装 libInjector.so")
	if err := removeExistingTarget(layout.Root, relLib); err != nil {
		return rollback(fmt.Errorf("清理旧 libInjector.so 失败: %w", err))
	}
	if _, _, err := safeParent(layout.Root, relLib); err != nil {
		return rollback(err)
	}
	if err := fsutil.CopyFile(filepath.Join(staging, "libInjector.so"), layout.LibInjector, packageFilePerm); err != nil {
		return rollback(fmt.Errorf("复制 libInjector.so 失败: %w", err))
	}

	i.report(onProgress, "install", 72, "写入注入标记")
	if err := SafeWrite(layout.Root, relMarker, []byte(layout.ModDir), markerFileMode); err != nil {
		return rollback(fmt.Errorf("写入注入标记失败: %w", err))
	}

	i.report(onProgress, "install", 78, "写入托管启动器")
	if err := SafeWrite(layout.Root, relBinary, launcherScript(layout), wrapperFileMode); err != nil {
		return rollback(fmt.Errorf("写入托管启动器失败: %w", err))
	}

	now := i.now
	if now == nil {
		now = time.Now
	}
	metaData, err := json.MarshalIndent(ReleaseMeta{
		ReleaseID:   expected,
		Version:     release.Version,
		Revision:    release.Revision,
		Channel:     release.Channel,
		InstalledAt: now().UTC(),
	}, "", "  ")
	if err != nil {
		return rollback(fmt.Errorf("编码安装元数据失败: %w", err))
	}
	if err := SafeWrite(layout.Root, relMeta, metaData, releaseMetaMode); err != nil {
		return rollback(fmt.Errorf("写入安装元数据失败: %w", err))
	}

	i.report(onProgress, "inspect", 88, "校验安装结果")
	state := i.Inspect()
	if !state.Installed || !state.CanEnable || state.PackageVersion != release.Version || state.ReleaseID != expected {
		return rollback(fmt.Errorf("%w: 安装后校验失败（canEnable=%v packageVersion=%q issues=%v）", ErrInvalidPackage, state.CanEnable, state.PackageVersion, state.Issues))
	}

	if err := tx.Commit(); err != nil {
		return InstallState{}, fmt.Errorf("提交安装事务失败: %w", err)
	}
	i.report(onProgress, "done", 100, "LuaJIT2 安装完成")
	return state, nil
}

// Uninstall removes the managed LuaJIT2 installation and restores the
// original DST binary.
func (i *Installer) Uninstall(ctx context.Context, onProgress func(stage string, percent int, detail string)) error {
	if i == nil || i.layout == nil {
		return fmt.Errorf("%w: 未初始化安装布局", ErrUnsupported)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if i.platformCheck != nil {
		if err := i.platformCheck(); err != nil {
			return err
		}
	}
	layout := i.layout
	i.report(onProgress, "prepare", 5, "获取安装根目录锁")
	lock, err := locks.AcquireFileLock(ctx, filepath.Join(layout.Root, lockFileName))
	if err != nil {
		return fmt.Errorf("获取安装根目录锁失败: %w", err)
	}
	defer func() { _ = lock.Release() }()

	if err := i.CheckStopped(ctx); err != nil {
		return err
	}
	if _, err := RecoverTransaction(layout.Root); err != nil {
		return fmt.Errorf("恢复上次未完成事务失败: %w", err)
	}
	state := i.Inspect()
	if !state.Installed && !state.NeedsRepair {
		return fmt.Errorf("%w: LuaJIT2 未安装", ErrNotFound)
	}

	relMod, err := relPathFrom(layout.Root, layout.ModDir)
	if err != nil {
		return err
	}
	relMarker, err := relPathFrom(layout.Root, layout.Marker)
	if err != nil {
		return err
	}
	relLib, err := relPathFrom(layout.Root, layout.LibInjector)
	if err != nil {
		return err
	}
	relBinary, err := relPathFrom(layout.Root, layout.Binary)
	if err != nil {
		return err
	}
	relOriginal, err := relPathFrom(layout.Root, layout.BinaryOriginal)
	if err != nil {
		return err
	}
	targets := []string{relMod, relMarker, relLib, relBinary, relOriginal}
	tx, err := BeginTransaction(layout.Root, targets)
	if err != nil {
		return err
	}
	rollback := func(cause error) error {
		if rbErr := tx.Rollback(); rbErr != nil {
			return fmt.Errorf("%w（回滚失败: %v）", cause, rbErr)
		}
		return cause
	}

	i.report(onProgress, "remove", 30, "移除 LuaJIT2 文件")
	for _, rel := range []string{relMod, relMarker, relLib} {
		if err := removeExistingTarget(layout.Root, rel); err != nil {
			return rollback(fmt.Errorf("移除 %s 失败: %w", rel, err))
		}
	}

	i.report(onProgress, "restore", 65, "恢复原版启动入口")
	originalExists := regularFileExists(layout.BinaryOriginal)
	isWrapper := regularFileExists(layout.Binary) && hasLauncherPrefix(layout.Binary)
	if originalExists {
		if _, _, err := safeParent(layout.Root, relBinary); err != nil {
			return rollback(err)
		}
		if err := removeExistingTarget(layout.Root, relBinary); err != nil {
			return rollback(fmt.Errorf("移除托管启动器失败: %w", err))
		}
		if err := fsutil.CopyFile(layout.BinaryOriginal, layout.Binary, wrapperFileMode); err != nil {
			return rollback(fmt.Errorf("恢复原版启动程序失败: %w", err))
		}
		if err := removeExistingTarget(layout.Root, relOriginal); err != nil {
			return rollback(fmt.Errorf("清理原程序备份失败: %w", err))
		}
	} else if isWrapper {
		return rollback(fmt.Errorf("%w: 原程序备份缺失，无法恢复原版启动入口", ErrNotFound))
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交卸载事务失败: %w", err)
	}
	i.report(onProgress, "done", 100, "LuaJIT2 已卸载")
	return nil
}
