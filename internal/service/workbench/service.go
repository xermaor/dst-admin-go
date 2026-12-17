package workbench

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	storeDirName       = "workbench-artwork"
	packsDirName       = "packs"
	activeFileName     = "active.json"
	packFormatVersion  = 1
	maxCatalogBytes    = 4 << 20
	maxMetaBytes       = 64 << 10
	maxActiveBytes     = 64 << 10
	maxImageBytes      = 512 << 10
	prefabIDPattern    = `^[a-z0-9_]{1,64}$`
	versionPattern     = `^[A-Za-z0-9._-]{1,64}$`
	prefabImagePattern = `^images/[a-f0-9]{24}\.png$`
	artworkRoutePrefix = "/api/v2/workbench/artwork/"
)

var (
	prefabIDRegex  = regexp.MustCompile(prefabIDPattern)
	versionRegex   = regexp.MustCompile(versionPattern)
	imagePathRegex = regexp.MustCompile(prefabImagePattern)
)

// Entry is one searchable prefab in the workbench catalog.
type Entry struct {
	ID       string `json:"id"`
	NameZhCN string `json:"nameZhCN"`
	NameEn   string `json:"nameEn"`
	Type     string `json:"type"`
	ImageURL string `json:"imageUrl,omitempty"`
}

// Catalog is the read-only content of the active artwork pack.
type Catalog struct {
	GameVersion string  `json:"gameVersion"`
	Entities    int     `json:"entities"`
	Illustrated int     `json:"illustrated"`
	Items       []Entry `json:"items"`
}

// Artwork is one prefab icon from the active pack.
type Artwork struct {
	Data        []byte
	ETag        string
	ContentType string
}

// Status describes the active external pack and background sync state.
type Status struct {
	Ready       bool   `json:"ready"`
	Syncing     bool   `json:"syncing"`
	GameVersion string `json:"gameVersion,omitempty"`
	Version     string `json:"version,omitempty"`
	Entities    int    `json:"entities"`
	Illustrated int    `json:"illustrated"`
	Images      int    `json:"images"`
	GeneratedAt string `json:"generatedAt,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
	Source      string `json:"source,omitempty"`
	LastError   string `json:"lastError,omitempty"`
}

type diskCatalog struct {
	GameVersion string     `json:"gameVersion"`
	Entities    int        `json:"entities"`
	Illustrated int        `json:"illustrated"`
	Items       []diskItem `json:"items"`
}

type diskItem struct {
	ID       string `json:"id"`
	NameZhCN string `json:"nameZhCN"`
	NameEn   string `json:"nameEn"`
	Type     string `json:"type"`
	Image    string `json:"image,omitempty"`
}

type packMeta struct {
	FormatVersion int    `json:"formatVersion"`
	Version       string `json:"version"`
	GameVersion   string `json:"gameVersion"`
	Entities      int    `json:"entities"`
	Illustrated   int    `json:"illustrated"`
	Images        int    `json:"images"`
	GeneratedAt   string `json:"generatedAt"`
	Source        string `json:"source"`
}

type activePointer struct {
	Pack      string `json:"pack"`
	UpdatedAt string `json:"updatedAt"`
}

type loadedPack struct {
	catalog    Catalog
	imagePaths map[string]string
	meta       packMeta
}

// Service manages external artwork packs stored under <dataDir>/workbench-artwork.
type Service struct {
	dataDir  string
	storeDir string
	now      func() time.Time

	mu         sync.RWMutex
	catalog    Catalog
	imagePaths map[string]string
	meta       packMeta
	ready      bool
	updatedAt  string
	lastError  string
	syncing    bool
	resolver   func(cluster string) (string, error)
	syncMu     sync.Mutex
}

// New returns a service reading packs from dataDir/workbench-artwork. A missing
// pack is not an error: the API returns an empty catalog until Sync runs.
func New(dataDir string) *Service {
	svc := &Service{
		dataDir:    dataDir,
		now:        time.Now,
		catalog:    Catalog{Items: []Entry{}},
		imagePaths: map[string]string{},
	}
	if strings.TrimSpace(dataDir) != "" {
		svc.storeDir = filepath.Join(dataDir, storeDirName)
		if err := svc.reloadActive(); err != nil {
			svc.lastError = err.Error()
		}
	}
	return svc
}

// SetInstallDirResolver configures how a cluster maps to its DST install dir.
func (s *Service) SetInstallDirResolver(fn func(cluster string) (string, error)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.resolver = fn
	s.mu.Unlock()
}

func readFileLimited(path string, limit int) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", path)
	}
	if info.Size() > int64(limit) {
		return nil, fmt.Errorf("%s exceeds %d byte limit", path, limit)
	}
	return os.ReadFile(path)
}

func safePackDir(storeDir, relative string) (string, error) {
	relative = strings.TrimSpace(strings.ReplaceAll(relative, "\\", "/"))
	if relative == "" || strings.HasPrefix(relative, "/") || strings.Contains(relative, "..") {
		return "", fmt.Errorf("invalid pack path %q", relative)
	}
	cleaned := path.Clean(relative)
	if cleaned != relative || !strings.HasPrefix(cleaned, packsDirName+"/") {
		return "", fmt.Errorf("invalid pack path %q", relative)
	}
	dir := filepath.Join(storeDir, filepath.FromSlash(cleaned))
	base := filepath.Clean(storeDir) + string(os.PathSeparator)
	if !strings.HasPrefix(filepath.Clean(dir)+string(os.PathSeparator), base) {
		return "", fmt.Errorf("pack path escapes store: %q", relative)
	}
	return dir, nil
}

func loadPackDir(packDir string) (loadedPack, error) {
	metaBytes, err := readFileLimited(filepath.Join(packDir, "pack.json"), maxMetaBytes)
	if err != nil {
		return loadedPack{}, fmt.Errorf("read pack.json: %w", err)
	}
	var meta packMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return loadedPack{}, fmt.Errorf("parse pack.json: %w", err)
	}
	if meta.FormatVersion != packFormatVersion {
		return loadedPack{}, fmt.Errorf("unsupported pack format %d", meta.FormatVersion)
	}
	if strings.TrimSpace(meta.GameVersion) == "" {
		return loadedPack{}, errors.New("pack.json is missing gameVersion")
	}
	catalogBytes, err := readFileLimited(filepath.Join(packDir, "catalog.json"), maxCatalogBytes)
	if err != nil {
		return loadedPack{}, fmt.Errorf("read catalog.json: %w", err)
	}
	var disk diskCatalog
	if err := json.Unmarshal(catalogBytes, &disk); err != nil {
		return loadedPack{}, fmt.Errorf("parse catalog.json: %w", err)
	}
	if disk.GameVersion != meta.GameVersion {
		return loadedPack{}, errors.New("catalog gameVersion does not match pack.json")
	}
	if len(disk.Items) == 0 || disk.Entities != len(disk.Items) || meta.Entities != len(disk.Items) {
		return loadedPack{}, errors.New("catalog entity count mismatch")
	}

	items := make([]Entry, 0, len(disk.Items))
	imagePaths := make(map[string]string, len(disk.Items))
	seen := make(map[string]struct{}, len(disk.Items))
	usedImages := make(map[string]struct{})
	illustrated := 0
	for _, item := range disk.Items {
		if !prefabIDRegex.MatchString(item.ID) {
			return loadedPack{}, fmt.Errorf("invalid prefab id %q", item.ID)
		}
		if _, exists := seen[item.ID]; exists {
			return loadedPack{}, fmt.Errorf("duplicate prefab id %q", item.ID)
		}
		seen[item.ID] = struct{}{}
		entry := Entry{
			ID:       item.ID,
			NameZhCN: item.NameZhCN,
			NameEn:   item.NameEn,
			Type:     item.Type,
		}
		if item.Image != "" {
			if !imagePathRegex.MatchString(item.Image) {
				return loadedPack{}, fmt.Errorf("invalid image path %q for prefab %q", item.Image, item.ID)
			}
			fullPath := filepath.Join(packDir, filepath.FromSlash(item.Image))
			info, statErr := os.Stat(fullPath)
			if statErr != nil || info.IsDir() {
				return loadedPack{}, fmt.Errorf("missing image %q for prefab %q", item.Image, item.ID)
			}
			if info.Size() < 8 || info.Size() > maxImageBytes {
				return loadedPack{}, fmt.Errorf("image %q has invalid size %d", item.Image, info.Size())
			}
			illustrated++
			entry.ImageURL = artworkRoutePrefix + item.ID
			imagePaths[item.ID] = fullPath
			usedImages[item.Image] = struct{}{}
		}
		items = append(items, entry)
	}
	if disk.Illustrated != illustrated || meta.Illustrated != illustrated {
		return loadedPack{}, errors.New("catalog illustrated count mismatch")
	}
	if meta.Images != len(usedImages) {
		return loadedPack{}, errors.New("catalog image count mismatch")
	}
	return loadedPack{
		catalog: Catalog{
			GameVersion: disk.GameVersion,
			Entities:    len(items),
			Illustrated: illustrated,
			Items:       items,
		},
		imagePaths: imagePaths,
		meta:       meta,
	}, nil
}

func (s *Service) reloadActive() error {
	activePath := filepath.Join(s.storeDir, activeFileName)
	activeBytes, err := readFileLimited(activePath, maxActiveBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read active.json: %w", err)
	}
	var pointer activePointer
	if err := json.Unmarshal(activeBytes, &pointer); err != nil {
		return fmt.Errorf("parse active.json: %w", err)
	}
	packDir, err := safePackDir(s.storeDir, pointer.Pack)
	if err != nil {
		return err
	}
	loaded, err := loadPackDir(packDir)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.catalog = loaded.catalog
	s.imagePaths = loaded.imagePaths
	s.meta = loaded.meta
	s.updatedAt = pointer.UpdatedAt
	s.ready = true
	s.lastError = ""
	s.mu.Unlock()
	return nil
}

// Catalog returns the active pack catalog, or an empty catalog when no pack is
// installed yet.
func (s *Service) Catalog() (Catalog, error) {
	if s == nil {
		return Catalog{Items: []Entry{}}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.catalog, nil
}

// Artwork returns the PNG bytes for a prefab icon.
func (s *Service) Artwork(prefab string) (Artwork, bool, error) {
	if s == nil {
		return Artwork{}, false, nil
	}
	if !prefabIDRegex.MatchString(prefab) {
		return Artwork{}, false, nil
	}
	s.mu.RLock()
	filePath, ok := s.imagePaths[prefab]
	ready := s.ready
	s.mu.RUnlock()
	if !ready || !ok {
		return Artwork{}, false, nil
	}
	data, err := readFileLimited(filePath, maxImageBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Artwork{}, false, nil
		}
		return Artwork{}, false, err
	}
	if len(data) < 8 || !bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return Artwork{}, false, errors.New("stored artwork is not a PNG")
	}
	stem := strings.TrimSuffix(filepath.Base(filePath), ".png")
	return Artwork{Data: data, ETag: stem, ContentType: "image/png"}, true, nil
}

// Status returns the active pack metadata and sync state.
func (s *Service) Status() Status {
	if s == nil {
		return Status{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	status := Status{
		Ready:       s.ready,
		Syncing:     s.syncing,
		Entities:    s.meta.Entities,
		Illustrated: s.meta.Illustrated,
		Images:      s.meta.Images,
		GeneratedAt: s.meta.GeneratedAt,
		UpdatedAt:   s.updatedAt,
		Source:      s.meta.Source,
		LastError:   s.lastError,
	}
	if s.ready {
		status.GameVersion = s.meta.GameVersion
		status.Version = s.meta.Version
	}
	return status
}

// Sync checks the cluster's DST installation and regenerates the external pack
// when the game build or pack format changes. With force=true it always rebuilds.
func (s *Service) Sync(ctx context.Context, cluster string, force bool) (status Status, err error) {
	if s == nil {
		return Status{}, errors.New("workbench service is nil")
	}
	if s.dataDir == "" || s.storeDir == "" {
		return s.Status(), errors.New("未配置数据目录，无法保存资源包")
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.mu.Lock()
	resolver := s.resolver
	s.syncing = true
	s.lastError = ""
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.syncing = false
		s.mu.Unlock()
		status = s.Status()
	}()

	fail := func(err error) (Status, error) {
		s.mu.Lock()
		s.lastError = err.Error()
		s.mu.Unlock()
		return s.Status(), err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if resolver == nil {
		return fail(errors.New("未配置 DST 安装目录解析器"))
	}
	installDir, err := resolver(cluster)
	if err != nil {
		return fail(err)
	}
	if strings.TrimSpace(installDir) == "" {
		return fail(errors.New("未配置 DST 安装目录"))
	}
	versionBytes, err := readFileLimited(filepath.Join(installDir, "version.txt"), 4096)
	if err != nil {
		return fail(fmt.Errorf("读取 DST 版本失败: %w", err))
	}
	gameVersion := strings.TrimSpace(string(versionBytes))
	if !versionRegex.MatchString(gameVersion) {
		return fail(fmt.Errorf("无效的 DST 版本号 %q", gameVersion))
	}

	s.mu.RLock()
	ready, meta := s.ready, s.meta
	s.mu.RUnlock()
	if !force && ready && meta.GameVersion == gameVersion && meta.FormatVersion == packFormatVersion {
		return s.Status(), nil
	}

	packsRoot := filepath.Join(s.storeDir, packsDirName)
	if err := os.MkdirAll(packsRoot, 0o755); err != nil {
		return fail(fmt.Errorf("创建资源包目录失败: %w", err))
	}
	tmpDir, err := os.MkdirTemp(packsRoot, ".tmp-"+strings.ReplaceAll(gameVersion, "..", "_")+"-")
	if err != nil {
		return fail(fmt.Errorf("创建临时资源包目录失败: %w", err))
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	if _, err := generatePack(ctx, installDir, tmpDir, gameVersion, s.now); err != nil {
		return fail(err)
	}
	unique := fmt.Sprintf("%s-%d", strings.ReplaceAll(gameVersion, "..", "_"), s.now().UnixNano())
	finalDir := filepath.Join(packsRoot, unique)
	if err := os.Rename(tmpDir, finalDir); err != nil {
		return fail(fmt.Errorf("保存新资源包失败: %w", err))
	}
	renamed = true
	cleanupFinal := true
	defer func() {
		if cleanupFinal {
			_ = os.RemoveAll(finalDir)
		}
	}()
	loaded, err := loadPackDir(finalDir)
	if err != nil {
		return fail(fmt.Errorf("校验新资源包失败: %w", err))
	}
	relativePack := path.Join(packsDirName, unique)
	updatedAt := s.now().UTC().Format(time.RFC3339)
	if err := s.writeActivePointer(relativePack, updatedAt); err != nil {
		return fail(fmt.Errorf("切换资源包失败: %w", err))
	}
	cleanupFinal = false
	s.mu.Lock()
	s.catalog = loaded.catalog
	s.imagePaths = loaded.imagePaths
	s.meta = loaded.meta
	s.updatedAt = updatedAt
	s.ready = true
	s.lastError = ""
	s.mu.Unlock()

	if entries, readErr := os.ReadDir(packsRoot); readErr == nil {
		for _, entry := range entries {
			if entry.IsDir() && entry.Name() != unique {
				_ = os.RemoveAll(filepath.Join(packsRoot, entry.Name()))
			}
		}
	}
	return s.Status(), nil
}

func (s *Service) writeActivePointer(relativePack, updatedAt string) error {
	data, err := json.Marshal(activePointer{Pack: relativePack, UpdatedAt: updatedAt})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.storeDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.storeDir, ".active-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(s.storeDir, activeFileName))
}

func digestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
