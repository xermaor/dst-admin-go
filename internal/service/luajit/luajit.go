package luajit

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/operation"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	MaxUploadSize     = 256 << 20
	maxExtractedSize  = int64(1 << 30)
	maxArchiveEntries = 5000
	executableName    = "dontstarve_dedicated_server_nullrenderer_x64_luajit"
	metadataName      = ".dst_luajit_install.json"
	backupDirName     = ".dst_luajit_backup"
	stageDirPrefix    = ".luajit-stage-"
)

type Status struct {
	Supported   bool      `json:"supported"`
	Reason      string    `json:"reason,omitempty"`
	Installed   bool      `json:"installed"`
	Version     string    `json:"version,omitempty"`
	Directory   string    `json:"directory,omitempty"`
	Files       []string  `json:"files,omitempty"`
	InstalledAt time.Time `json:"installedAt,omitempty"`
	Bin         int       `json:"bin"`
	Mode        string    `json:"mode"`
}

type metadata struct {
	Version     string    `json:"version"`
	Files       []string  `json:"files"`
	InstalledAt time.Time `json:"installedAt"`
}

type Service struct {
	config        dstConfig.Config
	levelSvc      *level.LevelService
	leases        *operation.LeaseManager
	platformCheck func() error
	httpClient    *http.Client

	mu             sync.Mutex
	catalogURL     string
	cacheDir       string
	catalogCache   []Release
	catalogFetched time.Time
}

func NewService(config dstConfig.Config) *Service {
	return &Service{
		config:        config,
		platformCheck: checkPlatform,
		httpClient: &http.Client{
			Timeout: 5 * time.Minute,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("重定向次数过多")
				}
				if req.URL.Scheme != "https" {
					return errors.New("仅允许 HTTPS 重定向")
				}
				return nil
			},
		},
	}
}

func (s *Service) SetLeaseManager(leases *operation.LeaseManager) {
	s.leases = leases
}

// SetLevelService enables the compatibility SetMode endpoint to update every
// world's runtimeMode instead of mutating the deprecated cluster bin value.
func (s *Service) SetLevelService(levelSvc *level.LevelService) {
	s.levelSvc = levelSvc
}

func targetDir(config dstConfig.DstConfig) (string, error) {
	if config.Force_install_dir == "" {
		return "", errors.New("请先配置游戏安装目录")
	}
	root := config.Force_install_dir
	if config.Beta == 1 {
		root += "-beta"
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "bin64"), nil
}

func checkPlatform() error {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return errors.New("LuaJIT2 安装仅支持 Linux x86-64")
	}
	return nil
}

func modeName(bin int) string {
	switch dstConfig.BaseBin(bin) {
	case 100:
		return "luajit"
	case 64:
		return "x64"
	case 32:
		return "x32"
	default:
		return fmt.Sprintf("bin-%d", bin)
	}
}

func (s *Service) Status(clusterName string) (Status, error) {
	config, err := s.config.GetDstConfig(clusterName)
	if err != nil {
		return Status{}, err
	}
	mode := modeName(config.Bin)
	if s.levelSvc != nil {
		for _, lv := range s.levelSvc.GetLevelList(clusterName) {
			if lv.RuntimeMode != "" {
				mode = lv.RuntimeMode
				break
			}
		}
	}
	status := Status{Bin: config.Bin, Mode: mode}
	if err := s.platformCheck(); err != nil {
		status.Supported = false
		status.Reason = err.Error()
		return status, nil
	}
	status.Supported = true
	dir, err := targetDir(config)
	if err != nil {
		status.Reason = err.Error()
		return status, nil
	}
	status.Directory = dir
	if _, err := os.Stat(filepath.Join(dir, executableName)); err != nil {
		return status, nil
	}
	meta, err := readMetadata(dir)
	if err != nil {
		status.Reason = "安装元数据损坏: " + err.Error()
		return status, nil
	}
	if meta != nil {
		status.Installed = true
		status.Version = meta.Version
		status.Files = meta.Files
		status.InstalledAt = meta.InstalledAt
	}
	return status, nil
}

func (s *Service) Install(clusterName string, reader io.ReaderAt, size int64) (Status, error) {
	if err := s.platformCheck(); err != nil {
		return Status{}, err
	}
	if size <= 0 || size > MaxUploadSize {
		return Status{}, fmt.Errorf("ZIP 包不能超过 %d MiB", MaxUploadSize>>20)
	}
	config, err := s.config.GetDstConfig(clusterName)
	if err != nil {
		return Status{}, err
	}
	dir, err := targetDir(config)
	if err != nil {
		return Status{}, err
	}
	run := func() error {
		_, err := InstallArchiveToDir(reader, size, dir)
		return err
	}
	if s.leases != nil {
		if err := s.leases.WithLease("luajit:"+clusterName, "luajit-service", run); err != nil {
			return Status{}, err
		}
	} else if err := run(); err != nil {
		return Status{}, err
	}
	return s.Status(clusterName)
}

// SetMode is the legacy cluster-wide compatibility endpoint. It now writes an
// explicit runtimeMode for every world instead of mutating the deprecated bin.
func (s *Service) SetMode(clusterName, mode string) (Status, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "game" && mode != "luajit" {
		return Status{}, errors.New("mode 仅支持 game 或 luajit")
	}
	if mode == "luajit" {
		if err := s.platformCheck(); err != nil {
			return Status{}, err
		}
	}
	config, err := s.config.GetDstConfig(clusterName)
	if err != nil {
		return Status{}, err
	}
	if mode == "luajit" && config.LaunchArch() != dstConfig.Arch64 {
		return Status{}, errors.New("LuaJIT 需要 64 位服务器架构")
	}
	if s.levelSvc == nil {
		return Status{}, errors.New("世界运行模式服务未初始化，请通过 LuaJIT 管理页按世界设置运行模式")
	}
	levels := s.levelSvc.GetLevelList(clusterName)
	for i := range levels {
		levels[i].RuntimeMode = mode
		if err := s.levelSvc.UpdateLevel(clusterName, &levels[i]); err != nil {
			return Status{}, err
		}
	}
	return s.Status(clusterName)
}

func (s *Service) installFromBytes(clusterName string, data []byte) (Status, error) {
	if err := s.platformCheck(); err != nil {
		return Status{}, err
	}
	config, err := s.config.GetDstConfig(clusterName)
	if err != nil {
		return Status{}, err
	}
	dir, err := targetDir(config)
	if err != nil {
		return Status{}, err
	}
	run := func() error {
		_, err := InstallArchiveToDir(bytes.NewReader(data), int64(len(data)), dir)
		return err
	}
	if s.leases != nil {
		if err := s.leases.WithLease("luajit:"+clusterName, "luajit-service", run); err != nil {
			return Status{}, err
		}
	} else if err := run(); err != nil {
		return Status{}, err
	}
	status, err := s.Status(clusterName)
	if err != nil {
		return status, err
	}
	sum := sha256.Sum256(data)
	if cacheErr := s.cacheRelease(hex.EncodeToString(sum[:]), status.Version, data); cacheErr != nil {
		log.Println("缓存 LuaJIT 安装包失败:", cacheErr)
	}
	return status, nil
}

// InstallFromURL downloads a LuaJIT ZIP over HTTPS, verifies its SHA-256 and
// installs it using the same validated/rollback flow as uploaded archives.
func (s *Service) InstallFromURL(clusterName, sourceURL, expectedSHA256 string) (Status, error) {
	if err := s.platformCheck(); err != nil {
		return Status{}, err
	}
	parsed, err := url.Parse(strings.TrimSpace(sourceURL))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return Status{}, errors.New("下载地址必须是有效的 HTTPS URL")
	}
	expected := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if len(expected) != 64 {
		return Status{}, errors.New("sha256 必须是 64 位十六进制字符串")
	}
	if _, err := hex.DecodeString(expected); err != nil {
		return Status{}, errors.New("sha256 格式无效")
	}
	req, err := http.NewRequest(http.MethodGet, parsed.String(), nil)
	if err != nil {
		return Status{}, err
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return Status{}, fmt.Errorf("下载 LuaJIT 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Status{}, fmt.Errorf("下载 LuaJIT 失败，状态码 %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxUploadSize+1))
	if err != nil {
		return Status{}, err
	}
	if len(data) == 0 || int64(len(data)) > MaxUploadSize {
		return Status{}, errors.New("LuaJIT 安装包为空或超过大小限制")
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) != 1 {
		return Status{}, fmt.Errorf("SHA-256 校验失败: 期望 %s 实际 %s", expected, actual)
	}
	return s.installFromBytes(clusterName, data)
}

func (s *Service) Uninstall(clusterName string) (Status, error) {
	config, err := s.config.GetDstConfig(clusterName)
	if err != nil {
		return Status{}, err
	}
	dir, err := targetDir(config)
	if err != nil {
		return Status{}, err
	}
	run := func() error { return UninstallFromDir(dir) }
	if s.leases != nil {
		if err := s.leases.WithLease("luajit:"+clusterName, "luajit-service", run); err != nil {
			return Status{}, err
		}
	} else if err := run(); err != nil {
		return Status{}, err
	}
	return s.Status(clusterName)
}

func readMetadata(dir string) (*metadata, error) {
	data, err := os.ReadFile(filepath.Join(dir, metadataName))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var meta metadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func writeMetadata(dir string, meta metadata) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".luajit-meta-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, filepath.Join(dir, metadataName))
}

// readArchive validates a LuaJIT ZIP and returns files relative to bin64.
func readArchive(reader io.ReaderAt, size int64) (map[string][]byte, string, error) {
	zr, err := zip.NewReader(reader, size)
	if err != nil {
		return nil, "", errors.New("无效的 ZIP 文件")
	}
	if len(zr.File) == 0 || len(zr.File) > maxArchiveEntries {
		return nil, "", errors.New("ZIP 文件条目数量不合法")
	}
	files := make(map[string][]byte)
	var total uint64
	version := "custom"
	for _, item := range zr.File {
		if item.Mode()&os.ModeSymlink != 0 {
			return nil, "", errors.New("ZIP 不允许符号链接")
		}
		cleaned, err := validate.CleanZipEntry(item.Name)
		if err != nil {
			return nil, "", fmt.Errorf("ZIP 路径不允许: %s", item.Name)
		}
		cleaned = strings.TrimPrefix(cleaned, "bin64/")
		if item.FileInfo().IsDir() {
			continue
		}
		if cleaned == "" {
			continue
		}
		if _, exists := files[cleaned]; exists {
			return nil, "", fmt.Errorf("ZIP 文件重复: %s", cleaned)
		}
		total += item.UncompressedSize64
		if total > uint64(maxExtractedSize) {
			return nil, "", errors.New("ZIP 解压后体积过大")
		}
		data, err := readZipFile(item)
		if err != nil {
			return nil, "", err
		}
		if cleaned == "version.txt" || cleaned == "VERSION" {
			if v := strings.TrimSpace(string(data)); v != "" && len(v) <= 64 {
				version = v
			}
		}
		files[cleaned] = data
	}
	if _, ok := files[executableName]; !ok {
		return nil, "", fmt.Errorf("ZIP 缺少运行文件 %s", executableName)
	}
	return files, version, nil
}

func readZipFile(item *zip.File) ([]byte, error) {
	f, err := item.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxUploadSize+1))
	if err != nil || int64(len(data)) > MaxUploadSize {
		return nil, errors.New("无法读取 ZIP 文件")
	}
	return data, nil
}

// InstallArchiveToDir validates and installs a LuaJIT archive into dir. Existing
// files are backed up and restored on failure or via UninstallFromDir.
func InstallArchiveToDir(reader io.ReaderAt, size int64, dir string) (Status, error) {
	files, version, err := readArchive(reader, size)
	if err != nil {
		return Status{}, err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return Status{}, err
	}
	stage, err := os.MkdirTemp(dir, stageDirPrefix)
	if err != nil {
		return Status{}, err
	}
	defer os.RemoveAll(stage)

	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		target := filepath.Join(stage, filepath.FromSlash(name))
		if !validate.PathWithin(stage, target) {
			return Status{}, fmt.Errorf("非法文件路径: %s", name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return Status{}, err
		}
		mode := os.FileMode(0644)
		if name == executableName || strings.HasSuffix(name, ".so") {
			mode = 0755
		}
		if err := os.WriteFile(target, files[name], mode); err != nil {
			return Status{}, err
		}
	}

	backupDir := filepath.Join(dir, backupDirName)
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		return Status{}, err
	}
	prevMeta, _ := readMetadata(dir)
	prevFiles := map[string]bool{}
	if prevMeta != nil {
		for _, f := range prevMeta.Files {
			prevFiles[f] = true
		}
	}

	installed := []string{}
	backedUp := []string{}
	cleanup := func() {
		for _, name := range installed {
			_ = os.Remove(filepath.Join(dir, filepath.FromSlash(name)))
			backup := filepath.Join(backupDir, filepath.FromSlash(name))
			if _, err := os.Stat(backup); err == nil {
				_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, filepath.FromSlash(name))), 0755)
				_ = os.Rename(backup, filepath.Join(dir, filepath.FromSlash(name)))
			}
		}
		for _, name := range backedUp {
			backup := filepath.Join(backupDir, filepath.FromSlash(name))
			if _, err := os.Stat(backup); err == nil && !prevFiles[name] {
				_ = os.Rename(backup, filepath.Join(dir, filepath.FromSlash(name)))
			}
		}
	}

	for _, name := range names {
		target := filepath.Join(dir, filepath.FromSlash(name))
		if _, err := os.Stat(target); err == nil {
			backup := filepath.Join(backupDir, filepath.FromSlash(name))
			if _, err := os.Stat(backup); os.IsNotExist(err) {
				if err := os.MkdirAll(filepath.Dir(backup), 0755); err != nil {
					cleanup()
					return Status{}, err
				}
				if err := os.Rename(target, backup); err != nil {
					cleanup()
					return Status{}, err
				}
				backedUp = append(backedUp, name)
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			cleanup()
			return Status{}, err
		}
		if err := os.Rename(filepath.Join(stage, filepath.FromSlash(name)), target); err != nil {
			cleanup()
			return Status{}, err
		}
		installed = append(installed, name)
	}

	// Remove files from a previous installation that are absent from the new package.
	newSet := make(map[string]bool, len(names))
	for _, name := range names {
		newSet[name] = true
	}
	for name := range prevFiles {
		if newSet[name] {
			continue
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		_ = os.Remove(target)
		backup := filepath.Join(backupDir, filepath.FromSlash(name))
		if _, err := os.Stat(backup); err == nil {
			_ = os.MkdirAll(filepath.Dir(target), 0755)
			_ = os.Rename(backup, target)
		}
	}

	meta := metadata{Version: version, Files: names, InstalledAt: time.Now()}
	if err := writeMetadata(dir, meta); err != nil {
		cleanup()
		return Status{}, err
	}
	return Status{Supported: true, Installed: true, Version: version, Directory: dir, Files: names, InstalledAt: meta.InstalledAt}, nil
}

// UninstallFromDir restores backed-up files and removes installed LuaJIT files.
func UninstallFromDir(dir string) error {
	meta, err := readMetadata(dir)
	if err != nil {
		return err
	}
	if meta == nil {
		return nil
	}
	backupDir := filepath.Join(dir, backupDirName)
	for _, name := range meta.Files {
		target := filepath.Join(dir, filepath.FromSlash(name))
		_ = os.Remove(target)
		backup := filepath.Join(backupDir, filepath.FromSlash(name))
		if _, err := os.Stat(backup); err == nil {
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			if err := os.Rename(backup, target); err != nil {
				return err
			}
		}
	}
	_ = os.RemoveAll(backupDir)
	return os.Remove(filepath.Join(dir, metadataName))
}
