package luajit

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"dst-admin-go/internal/pkg/validate"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Release struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Channel string `json:"channel"`
	URL     string `json:"url,omitempty"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size,omitempty"`
	Cached  bool   `json:"cached"`
	Source  string `json:"source,omitempty"`
}

type releaseManifest struct {
	Releases []Release `json:"releases"`
}

// SetCatalogURL configures an HTTPS JSON manifest URL for upstream releases.
func (s *Service) SetCatalogURL(rawURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalogURL = strings.TrimSpace(rawURL)
	s.catalogFetched = time.Time{}
}

// SetCacheDir configures the directory caching verified LuaJIT ZIP packages.
func (s *Service) SetCacheDir(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cacheDir = strings.TrimSpace(dir)
}

func (s *Service) cachePaths(sha string) (zipPath, metaPath string) {
	s.mu.Lock()
	dir := s.cacheDir
	s.mu.Unlock()
	if dir == "" || sha == "" {
		return "", ""
	}
	return filepath.Join(dir, sha+".zip"), filepath.Join(dir, sha+".json")
}

func writeAtomicFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func (s *Service) cacheRelease(sha, version string, data []byte) error {
	zipPath, metaPath := s.cachePaths(sha)
	if zipPath == "" || metaPath == "" {
		return nil
	}
	if _, err := os.Stat(zipPath); os.IsNotExist(err) {
		if err := writeAtomicFile(zipPath, data, 0644); err != nil {
			return err
		}
	}
	release := Release{
		ID:      "cache-" + sha[:12],
		Version: version,
		Channel: "local",
		SHA256:  sha,
		Size:    int64(len(data)),
		Cached:  true,
		Source:  "cache",
	}
	meta, err := json.MarshalIndent(release, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicFile(metaPath, meta, 0644)
}

func (s *Service) loadLocalReleases() []Release {
	s.mu.Lock()
	dir := s.cacheDir
	s.mu.Unlock()
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	result := []Release{}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var release Release
		if err := json.Unmarshal(data, &release); err != nil {
			continue
		}
		if len(release.SHA256) != 64 || !validateCacheFile(dir, release.SHA256) {
			continue
		}
		release.Cached = true
		release.Source = "cache"
		if release.Channel == "" {
			release.Channel = "local"
		}
		result = append(result, release)
	}
	return result
}

func validateCacheFile(dir, sha string) bool {
	info, err := os.Stat(filepath.Join(dir, sha+".zip"))
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func validateRelease(release Release) (Release, error) {
	release.ID = strings.TrimSpace(release.ID)
	release.Version = strings.TrimSpace(release.Version)
	release.Channel = strings.TrimSpace(release.Channel)
	if release.Channel == "" {
		release.Channel = "upstream"
	}
	if !validate.SafeName(release.ID) {
		return release, fmt.Errorf("发布项 ID 非法: %q", release.ID)
	}
	release.SHA256 = strings.ToLower(strings.TrimSpace(release.SHA256))
	if len(release.SHA256) != 64 {
		return release, fmt.Errorf("发布项 %s 的 sha256 非法", release.ID)
	}
	if _, err := hex.DecodeString(release.SHA256); err != nil {
		return release, fmt.Errorf("发布项 %s 的 sha256 非法", release.ID)
	}
	parsed, err := url.Parse(strings.TrimSpace(release.URL))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return release, fmt.Errorf("发布项 %s 的 url 必须是 HTTPS", release.ID)
	}
	release.URL = parsed.String()
	return release, nil
}

func (s *Service) fetchManifest(ctx context.Context) ([]Release, error) {
	s.mu.Lock()
	catalogURL := s.catalogURL
	s.mu.Unlock()
	if catalogURL == "" {
		return nil, nil
	}
	parsed, err := url.Parse(catalogURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("luajitCatalogUrl 必须是有效的 HTTPS URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("获取 LuaJIT 版本清单失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("获取 LuaJIT 版本清单失败，状态码 %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var manifest releaseManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, errors.New("LuaJIT 版本清单格式错误")
	}
	result := make([]Release, 0, len(manifest.Releases))
	seen := map[string]bool{}
	for _, release := range manifest.Releases {
		clean, err := validateRelease(release)
		if err != nil {
			return nil, err
		}
		if seen[clean.ID] {
			return nil, fmt.Errorf("LuaJIT 版本清单包含重复 ID: %s", clean.ID)
		}
		seen[clean.ID] = true
		clean.Source = "manifest"
		result = append(result, clean)
	}
	return result, nil
}

// ListReleases merges the configured HTTPS release manifest, a 5 minute cache
// and locally cached installations.
func (s *Service) ListReleases(ctx context.Context, refresh bool) ([]Release, error) {
	s.mu.Lock()
	cached := append([]Release(nil), s.catalogCache...)
	fetched := s.catalogFetched
	s.mu.Unlock()

	var fetchErr error
	if refresh || fetched.IsZero() || time.Since(fetched) > 5*time.Minute {
		remote, err := s.fetchManifest(ctx)
		if err != nil {
			fetchErr = err
		} else {
			s.mu.Lock()
			s.catalogCache = remote
			s.catalogFetched = time.Now()
			cached = append([]Release(nil), remote...)
			s.mu.Unlock()
		}
	}

	local := s.loadLocalReleases()
	localBySHA := make(map[string]Release, len(local))
	for _, release := range local {
		localBySHA[release.SHA256] = release
	}
	result := make([]Release, 0, len(cached)+len(local))
	claimed := map[string]bool{}
	for _, release := range cached {
		if _, ok := localBySHA[release.SHA256]; ok {
			release.Cached = true
		}
		result = append(result, release)
		claimed[release.SHA256] = true
	}
	for _, release := range local {
		if claimed[release.SHA256] {
			continue
		}
		result = append(result, release)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Channel != result[j].Channel {
			return result[i].Channel < result[j].Channel
		}
		return result[i].ID < result[j].ID
	})
	if len(result) == 0 && fetchErr != nil {
		return nil, fetchErr
	}
	return result, nil
}

func (s *Service) findRelease(ctx context.Context, id string) (Release, error) {
	releases, err := s.ListReleases(ctx, false)
	if err != nil {
		return Release{}, err
	}
	for _, release := range releases {
		if release.ID == id {
			return release, nil
		}
	}
	releases, err = s.ListReleases(ctx, true)
	if err != nil {
		return Release{}, err
	}
	for _, release := range releases {
		if release.ID == id {
			return release, nil
		}
	}
	return Release{}, fmt.Errorf("未找到 LuaJIT 发布项: %s", id)
}

// InstallFromCatalog installs a release from the manifest or local cache.
func (s *Service) InstallFromCatalog(ctx context.Context, clusterName, id string) (Status, error) {
	release, err := s.findRelease(ctx, strings.TrimSpace(id))
	if err != nil {
		return Status{}, err
	}
	if release.Cached {
		zipPath, _ := s.cachePaths(release.SHA256)
		if zipPath != "" {
			data, err := os.ReadFile(zipPath)
			if err == nil && len(data) > 0 {
				sum := sha256.Sum256(data)
				if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(release.SHA256)) == 1 {
					return s.installFromBytes(clusterName, data)
				}
				_ = os.Remove(zipPath)
			}
		}
	}
	if release.URL == "" {
		return Status{}, errors.New("发布项没有可用的下载地址")
	}
	return s.InstallFromURL(clusterName, release.URL, release.SHA256)
}
