package luajit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// UpstreamClient queries the public LuaJIT2 upstream release metadata and
// downloads releases through an optional transport proxy. Proxies never change
// package verification: the expected SHA-256 always comes from the verified
// release metadata.
type UpstreamClient struct {
	HTTPClient        *http.Client
	AccessMode        string
	APIBaseURL        string
	DownloadBaseURL   string
	proxyAPIBase      string
	proxyDownloadBase string
}

func NewUpstreamClient(mode string) *UpstreamClient {
	return &UpstreamClient{
		HTTPClient:        newUpstreamHTTPClient(),
		AccessMode:        normalizeAccessMode(mode),
		proxyAPIBase:      defaultProxyAPIBase,
		proxyDownloadBase: defaultProxyDownload,
	}
}

func (c *UpstreamClient) mode() string {
	if c == nil {
		return accessAuto
	}
	return normalizeAccessMode(c.AccessMode)
}

func (c *UpstreamClient) apiURL() string {
	if c != nil && c.APIBaseURL != "" {
		return c.APIBaseURL
	}
	return defaultAPIBaseURL
}

func (c *UpstreamClient) downloadBase() string {
	if c != nil && c.DownloadBaseURL != "" {
		return strings.TrimRight(c.DownloadBaseURL, "/")
	}
	return defaultDownloadBaseURL
}

func (c *UpstreamClient) proxyAPI() string {
	if c != nil && c.proxyAPIBase != "" {
		return c.proxyAPIBase
	}
	return defaultProxyAPIBase
}

func (c *UpstreamClient) proxyDownload() string {
	if c != nil && c.proxyDownloadBase != "" {
		return c.proxyDownloadBase
	}
	return defaultProxyDownload
}

func (c *UpstreamClient) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return newUpstreamHTTPClient()
}

func (c *UpstreamClient) fetchLatestFrom(ctx context.Context, endpoint string) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Release{}, fmt.Errorf("%w: build upstream request: %v", ErrInvalidPackage, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", upstreamUserAgent)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Release{}, &httpStatusError{Code: resp.StatusCode, URL: endpoint}
	}
	data, err := readLimited(resp.Body, maxUpstreamMetadataSize)
	if err != nil {
		return Release{}, err
	}
	return parseUpstreamRelease(data, c.downloadBase())
}

// FetchLatest fetches and validates the latest public upstream release.
// AccessMode controls direct, proxy-only, or auto (direct with proxy fallback).
func (c *UpstreamClient) FetchLatest(ctx context.Context) (Release, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := validateUpstreamEndpoint(c.apiURL()); err != nil {
		return Release{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	api := c.apiURL()
	fetchProxy := func() (Release, error) {
		proxyURL, err := joinProxyURL(c.proxyAPI(), api)
		if err != nil {
			return Release{}, err
		}
		return c.fetchLatestFrom(ctx, proxyURL)
	}

	switch c.mode() {
	case accessDirect:
		return c.fetchLatestFrom(ctx, api)
	case accessProxy:
		return fetchProxy()
	default:
		rel, err := c.fetchLatestFrom(ctx, api)
		if err == nil {
			return rel, nil
		}
		if !shouldProxyFallback(ctx, err) {
			return Release{}, err
		}
		proxyRel, proxyErr := fetchProxy()
		if proxyErr == nil {
			return proxyRel, nil
		}
		return Release{}, fmt.Errorf("upstream direct request failed: %v; proxy fallback failed: %w", err, proxyErr)
	}
}

func upstreamCachePath(dir string) string {
	return filepath.Join(dir, "catalog", "upstream.json")
}

// LoadUpstreamCache reads cached upstream release metadata from
// <dir>/catalog/upstream.json. Missing or malformed files yield nil.
func LoadUpstreamCache(dir string) []Release {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	data, err := os.ReadFile(upstreamCachePath(dir))
	if err != nil {
		return nil
	}
	var list releaseList
	if err := json.Unmarshal(data, &list); err != nil {
		return nil
	}
	out := make([]Release, 0, len(list.Releases))
	for _, rel := range list.Releases {
		if normalized, ok := normalizeCatalogRelease(rel); ok {
			out = append(out, normalized)
		}
	}
	SortReleases(out)
	return out
}

// SaveUpstreamCache atomically stores/replaces a release entry in
// <dir>/catalog/upstream.json with 0600 permissions.
func SaveUpstreamCache(dir string, rel Release) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("upstream cache directory is empty")
	}
	normalized, ok := normalizeCatalogRelease(rel)
	if !ok {
		return fmt.Errorf("%w: invalid upstream release metadata", ErrInvalidPackage)
	}
	existing := LoadUpstreamCache(dir)
	merged := make([]Release, 0, len(existing)+1)
	replaced := false
	for _, entry := range existing {
		if entry.ID == normalized.ID {
			merged = append(merged, normalized)
			replaced = true
			continue
		}
		merged = append(merged, entry)
	}
	if !replaced {
		merged = append(merged, normalized)
	}
	SortReleases(merged)

	data, err := json.MarshalIndent(releaseList{Releases: merged}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode upstream cache: %w", err)
	}
	catalogDir := filepath.Dir(upstreamCachePath(dir))
	if err := os.MkdirAll(catalogDir, 0700); err != nil {
		return fmt.Errorf("create upstream catalog directory: %w", err)
	}
	tmp, err := os.CreateTemp(catalogDir, ".upstream-*")
	if err != nil {
		return fmt.Errorf("create upstream cache temp file: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return fmt.Errorf("secure upstream cache temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write upstream cache: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close upstream cache: %w", err)
	}
	if err := replaceFile(upstreamCachePath(dir), tmpName); err != nil {
		return fmt.Errorf("publish upstream cache: %w", err)
	}
	committed = true
	return nil
}

func (c *UpstreamClient) downloadFrom(ctx context.Context, endpoint string, rel Release, store *Store, existed bool, onBytes func(current, total int64)) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Release{}, fmt.Errorf("%w: build download request: %v", ErrInvalidPackage, err)
	}
	req.Header.Set("User-Agent", upstreamUserAgent)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Release{}, &httpStatusError{Code: resp.StatusCode, URL: endpoint}
	}
	if resp.ContentLength > MaxArchiveBytes {
		return Release{}, fmt.Errorf("%w: response exceeds %d bytes", ErrInvalidPackage, MaxArchiveBytes)
	}
	if rel.Size > 0 && resp.ContentLength >= 0 && resp.ContentLength != rel.Size {
		return Release{}, fmt.Errorf("%w: content length %d does not match expected %d", ErrInvalidPackage, resp.ContentLength, rel.Size)
	}
	body := io.Reader(resp.Body)
	if onBytes != nil {
		total := resp.ContentLength
		if total < 0 {
			total = 0
		}
		body = &progressReader{r: resp.Body, total: total, onBytes: onBytes}
	}
	saved, saveErr := store.Save(ctx, io.LimitReader(body, MaxArchiveBytes+1), rel.SHA256)
	if saveErr != nil {
		return Release{}, saveErr
	}
	cleanupNew := func() {
		if existed {
			return
		}
		os.Remove(filepath.Join(store.cacheDir, rel.ID+".zip"))
		os.Remove(filepath.Join(store.cacheDir, rel.ID+".json"))
	}
	if rel.Size > 0 && saved.Size != rel.Size {
		cleanupNew()
		return Release{}, fmt.Errorf("%w: downloaded size %d does not match expected %d", ErrInvalidPackage, saved.Size, rel.Size)
	}
	if rel.Version != "" && saved.Version != rel.Version {
		cleanupNew()
		return Release{}, fmt.Errorf("%w: package version %q does not match release version %q", ErrInvalidPackage, saved.Version, rel.Version)
	}
	if saved.Revision == "" && rel.Revision != "" {
		saved.Revision = rel.Revision
	}
	if rel.Channel != "" && saved.Channel != normalizeChannel(rel.Channel) {
		cleanupNew()
		return Release{}, fmt.Errorf("%w: package channel %q does not match release channel %q", ErrInvalidPackage, saved.Channel, rel.Channel)
	}
	saved.SourceURL = rel.SourceURL
	return saved, nil
}

// DownloadRelease downloads a trusted upstream release into store, verifying
// its expected SHA-256. Proxying is restricted to the trusted upstream base.
func (c *UpstreamClient) DownloadRelease(ctx context.Context, rel Release, store *Store) (Release, error) {
	return c.DownloadReleaseWithProgress(ctx, rel, store, nil)
}

// DownloadReleaseWithProgress behaves like DownloadRelease and reports
// downloaded byte counts for job progress.
func (c *UpstreamClient) DownloadReleaseWithProgress(ctx context.Context, rel Release, store *Store, onBytes func(current, total int64)) (Release, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if store == nil {
		return Release{}, fmt.Errorf("luajit store is nil")
	}
	normalized, ok := normalizeCatalogRelease(rel)
	if !ok {
		return Release{}, fmt.Errorf("%w: invalid release metadata", ErrInvalidPackage)
	}
	rel = normalized
	if err := validateTrustedUpstreamURL(rel.SourceURL, c.downloadBase()); err != nil {
		return Release{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	existed := false
	if _, ok := store.Path(rel.ID); ok {
		existed = true
	}
	downloadDirect := func() (Release, error) {
		return c.downloadFrom(ctx, rel.SourceURL, rel, store, existed, onBytes)
	}
	downloadProxy := func() (Release, error) {
		proxyURL, err := joinProxyURL(c.proxyDownload(), rel.SourceURL)
		if err != nil {
			return Release{}, err
		}
		return c.downloadFrom(ctx, proxyURL, rel, store, existed, onBytes)
	}

	switch c.mode() {
	case accessDirect:
		return downloadDirect()
	case accessProxy:
		return downloadProxy()
	default:
		got, err := downloadDirect()
		if err == nil {
			return got, nil
		}
		if !shouldProxyFallback(ctx, err) {
			return Release{}, err
		}
		proxyGot, proxyErr := downloadProxy()
		if proxyErr == nil {
			return proxyGot, nil
		}
		if errors.Is(proxyErr, ErrInvalidPackage) {
			return Release{}, proxyErr
		}
		return Release{}, fmt.Errorf("upstream download failed: %v; proxy fallback failed: %w", err, proxyErr)
	}
}
