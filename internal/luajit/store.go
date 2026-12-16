package luajit

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

//go:embed all:packages
var packagesFS embed.FS

const downloadTimeout = 9 * time.Minute

type BundledPackage struct {
	File    string  `json:"file"`
	Release Release `json:"release"`
}

type releaseList struct {
	Releases []Release `json:"releases"`
}

type bundledManifest struct {
	Releases []BundledPackage `json:"releases"`
}

type Store struct {
	cacheDir         string
	bundled          []BundledPackage
	embeddedUpstream []Release
}

// BundledPackages returns the releases described by the embedded bundled
// manifest. It never expands or downloads a package.
func BundledPackages() []BundledPackage {
	pkgs, err := loadBundledManifest()
	if err != nil {
		return nil
	}
	return pkgs
}

func loadBundledManifest() ([]BundledPackage, error) {
	data, err := packagesFS.ReadFile("packages/manifest.json")
	if err != nil {
		return nil, fmt.Errorf("read embedded manifest: %w", err)
	}
	var manifest bundledManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("parse embedded manifest: %w", err)
	}
	out := make([]BundledPackage, 0, len(manifest.Releases))
	for _, pkg := range manifest.Releases {
		file, err := cleanEmbeddedName(pkg.File)
		if err != nil {
			return nil, err
		}
		if file == "manifest.json" || file == "upstream.json" {
			return nil, fmt.Errorf("embedded manifest references reserved file %q", pkg.File)
		}
		pkg.File = file
		pkg.Release.Channel = normalizeChannel(pkg.Release.Channel)
		if err := validateReleaseMetadata(pkg.Release); err != nil {
			return nil, fmt.Errorf("invalid bundled release %q: %w", pkg.File, err)
		}
		out = append(out, pkg)
	}
	return out, nil
}

func loadEmbeddedUpstream() []Release {
	data, err := packagesFS.ReadFile("packages/upstream.json")
	if err != nil {
		return nil
	}
	var list releaseList
	if err := json.Unmarshal(data, &list); err != nil {
		return nil
	}
	out := make([]Release, 0, len(list.Releases))
	for _, rel := range list.Releases {
		normalized, ok := normalizeCatalogRelease(rel)
		if ok {
			out = append(out, normalized)
		}
	}
	return out
}

func cleanEmbeddedName(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("%w: invalid embedded package file %q", ErrInvalidPackage, name)
	}
	cleaned := path.Clean(name)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || path.IsAbs(cleaned) {
		return "", fmt.Errorf("%w: invalid embedded package file %q", ErrInvalidPackage, name)
	}
	return cleaned, nil
}

func normalizeChannel(channel string) string {
	channel = strings.TrimSpace(channel)
	if channel == "" {
		return ChannelUpstream
	}
	return channel
}

// NewStore prepares the package cache directory and loads the bundled package
// manifest. Stale temporary download/validation entries are removed.
func NewStore(cacheDir string) (*Store, error) {
	if strings.TrimSpace(cacheDir) == "" {
		return nil, fmt.Errorf("luajit cache directory is empty")
	}
	if err := os.MkdirAll(cacheDir, 0700); err != nil {
		return nil, fmt.Errorf("create luajit cache directory: %w", err)
	}
	if err := os.Chmod(cacheDir, 0700); err != nil && runtime.GOOS != "windows" {
		return nil, fmt.Errorf("secure luajit cache directory: %w", err)
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return nil, fmt.Errorf("read luajit cache directory: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".download-") || strings.HasPrefix(name, ".validate-") {
			if err := os.RemoveAll(filepath.Join(cacheDir, name)); err != nil {
				return nil, fmt.Errorf("clean stale cache entry %q: %w", name, err)
			}
		}
	}
	bundled, err := loadBundledManifest()
	if err != nil {
		return nil, err
	}
	return &Store{
		cacheDir:         cacheDir,
		bundled:          bundled,
		embeddedUpstream: loadEmbeddedUpstream(),
	}, nil
}

// BundledPackages returns a copy of the store's bundled package metadata.
func (s *Store) BundledPackages() []BundledPackage {
	out := make([]BundledPackage, len(s.bundled))
	copy(out, s.bundled)
	return out
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// Save streams an archive into a temporary file, verifies its digest and
// structure, and atomically publishes <sha>.zip and <sha>.json in the cache.
func (s *Store) Save(ctx context.Context, r io.Reader, expectedSHA string) (Release, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if expectedSHA != "" && !IsValidSHA256(expectedSHA) {
		return Release{}, fmt.Errorf("%w: invalid expected sha256", ErrInvalidPackage)
	}
	if r == nil {
		return Release{}, fmt.Errorf("%w: empty package stream", ErrInvalidPackage)
	}
	if err := ctx.Err(); err != nil {
		return Release{}, err
	}

	tmp, err := os.CreateTemp(s.cacheDir, ".download-*")
	if err != nil {
		return Release{}, fmt.Errorf("create temporary download file: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			os.Remove(tmpName)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(contextReader{ctx: ctx, r: r}, MaxArchiveBytes+1)
	written, err := io.Copy(io.MultiWriter(tmp, hasher), limited)
	closeErr := tmp.Close()
	if err != nil {
		return Release{}, fmt.Errorf("write package: %w", err)
	}
	if closeErr != nil {
		return Release{}, fmt.Errorf("close package file: %w", closeErr)
	}
	if written > MaxArchiveBytes {
		return Release{}, fmt.Errorf("%w: archive exceeds %d bytes", ErrInvalidPackage, MaxArchiveBytes)
	}
	if written == 0 {
		return Release{}, fmt.Errorf("%w: archive is empty", ErrInvalidPackage)
	}
	if err := ctx.Err(); err != nil {
		return Release{}, err
	}
	digest := hex.EncodeToString(hasher.Sum(nil))
	if expectedSHA != "" && digest != expectedSHA {
		return Release{}, fmt.Errorf("%w: sha256 mismatch (got %s, want %s)", ErrInvalidPackage, digest, expectedSHA)
	}

	info, err := ValidateArchive(tmpName)
	if err != nil {
		return Release{}, err
	}

	channel := normalizeChannel(info.Channel)
	release := Release{
		ID:        digest,
		Version:   info.Version,
		Revision:  info.Revision,
		OS:        "linux",
		Arch:      "amd64",
		SHA256:    digest,
		Size:      written,
		Channel:   channel,
		SourceURL: "",
	}
	if err := validateReleaseMetadata(release); err != nil {
		return Release{}, err
	}
	data, err := json.MarshalIndent(release, "", "  ")
	if err != nil {
		return Release{}, fmt.Errorf("encode release metadata: %w", err)
	}

	jsonTmp := filepath.Join(s.cacheDir, digest+".json.tmp")
	jsonFile, err := os.OpenFile(jsonTmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return Release{}, fmt.Errorf("create metadata temp file: %w", err)
	}
	jsonCommitted := false
	defer func() {
		if !jsonCommitted {
			os.Remove(jsonTmp)
		}
	}()
	if _, err := jsonFile.Write(data); err != nil {
		jsonFile.Close()
		return Release{}, fmt.Errorf("write metadata: %w", err)
	}
	if err := jsonFile.Close(); err != nil {
		return Release{}, fmt.Errorf("close metadata: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Release{}, err
	}

	zipPath := filepath.Join(s.cacheDir, digest+".zip")
	metaPath := filepath.Join(s.cacheDir, digest+".json")
	if err := replaceFile(zipPath, tmpName); err != nil {
		return Release{}, fmt.Errorf("publish package: %w", err)
	}
	committed = true
	if err := replaceFile(metaPath, jsonTmp); err != nil {
		os.Remove(zipPath)
		return Release{}, fmt.Errorf("publish metadata: %w", err)
	}
	jsonCommitted = true
	return release, nil
}

func replaceFile(dst, src string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	} else if runtime.GOOS != "windows" && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(src, dst)
}

// Get returns cached release metadata for id.
func (s *Store) Get(id string) (Release, bool) {
	if !IsValidSHA256(id) {
		return Release{}, false
	}
	data, err := os.ReadFile(filepath.Join(s.cacheDir, id+".json"))
	if err != nil {
		return Release{}, false
	}
	var rel Release
	if err := json.Unmarshal(data, &rel); err != nil {
		return Release{}, false
	}
	rel.SHA256 = strings.ToLower(strings.TrimSpace(rel.SHA256))
	rel.Channel = normalizeChannel(rel.Channel)
	if err := validateReleaseMetadata(rel); err != nil || rel.ID != id || rel.SHA256 != id {
		return Release{}, false
	}
	return rel, true
}

// List returns all valid cached release metadata entries.
func (s *Store) List() []Release {
	entries, err := os.ReadDir(s.cacheDir)
	if err != nil {
		return nil
	}
	out := make([]Release, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if rel, ok := s.Get(id); ok {
			out = append(out, rel)
		}
	}
	SortReleases(out)
	return out
}

// Path returns the cached ZIP path for id when both metadata and archive are
// present and consistent.
func (s *Store) Path(id string) (string, bool) {
	rel, ok := s.Get(id)
	if !ok {
		return "", false
	}
	zipPath := filepath.Join(s.cacheDir, id+".zip")
	info, err := os.Stat(zipPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() != rel.Size {
		return "", false
	}
	return zipPath, true
}

// EnsureAvailable returns the cached archive path for id, expanding the
// embedded bundled package into the cache on first use.
func (s *Store) EnsureAvailable(id string) (string, error) {
	if !IsValidSHA256(id) {
		return "", fmt.Errorf("%w: invalid release id %q", ErrInvalidPackage, id)
	}
	if zipPath, ok := s.Path(id); ok {
		return zipPath, nil
	}
	for _, pkg := range s.bundled {
		if pkg.Release.ID != id && pkg.Release.SHA256 != id {
			continue
		}
		embedPath := path.Join("packages", pkg.File)
		f, err := packagesFS.Open(embedPath)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", fmt.Errorf("%w: %s", ErrBundledUnavailable, pkg.File)
			}
			return "", fmt.Errorf("open bundled package %q: %w", pkg.File, err)
		}
		rel, saveErr := s.Save(context.Background(), f, id)
		f.Close()
		if saveErr != nil {
			return "", saveErr
		}
		if conflict := bundledMetadataConflict(rel, pkg.Release); conflict != nil {
			os.Remove(filepath.Join(s.cacheDir, id+".zip"))
			os.Remove(filepath.Join(s.cacheDir, id+".json"))
			return "", conflict
		}
		if zipPath, ok := s.Path(id); ok {
			return zipPath, nil
		}
		return "", fmt.Errorf("%w: package was not cached after extraction", ErrNotCached)
	}
	return "", fmt.Errorf("%w: %s", ErrNotCached, id)
}

func bundledMetadataConflict(actual, expected Release) error {
	if expected.Version != "" && actual.Version != expected.Version {
		return fmt.Errorf("%w: bundled version %q does not match manifest %q", ErrInvalidPackage, actual.Version, expected.Version)
	}
	if expected.Channel != "" && actual.Channel != normalizeChannel(expected.Channel) {
		return fmt.Errorf("%w: bundled channel %q does not match manifest %q", ErrInvalidPackage, actual.Channel, expected.Channel)
	}
	if expected.Revision != "" && actual.Revision != expected.Revision {
		return fmt.Errorf("%w: bundled revision %q does not match manifest %q", ErrInvalidPackage, actual.Revision, expected.Revision)
	}
	if expected.Size > 0 && actual.Size != expected.Size {
		return fmt.Errorf("%w: bundled size %d does not match manifest %d", ErrInvalidPackage, actual.Size, expected.Size)
	}
	return nil
}

func normalizeCatalogRelease(rel Release) (Release, bool) {
	rel.ID = strings.TrimSpace(rel.ID)
	rel.SHA256 = strings.ToLower(strings.TrimSpace(rel.SHA256))
	rel.Channel = normalizeChannel(rel.Channel)
	if rel.ID == "" && rel.SHA256 != "" {
		rel.ID = rel.SHA256
	}
	if rel.SHA256 == "" && IsValidSHA256(rel.ID) {
		rel.SHA256 = rel.ID
	}
	if err := validateReleaseMetadata(rel); err != nil {
		return Release{}, false
	}
	return rel, true
}

// Available merges cached releases, bundled metadata, upstream catalog
// metadata and caller-provided catalogs without downloading or expanding
// packages. Entries conflicting with authoritative metadata are rejected.
func (s *Store) Available(extra ...[]Release) []Release {
	entries := make(map[string]Release)
	add := func(rel Release) {
		if existing, ok := entries[rel.ID]; ok {
			if releaseMetadataConflict(existing, rel) {
				return
			}
			if existing.SourceURL == "" && rel.SourceURL != "" {
				existing.SourceURL = rel.SourceURL
				entries[rel.ID] = existing
			}
			return
		}
		entries[rel.ID] = rel
	}

	for _, rel := range s.List() {
		add(rel)
	}
	for _, pkg := range s.bundled {
		if rel, ok := normalizeCatalogRelease(pkg.Release); ok {
			add(rel)
		}
	}
	for _, rel := range s.embeddedUpstream {
		add(rel)
	}
	for _, rel := range LoadUpstreamCache(s.cacheDir) {
		add(rel)
	}
	for _, catalog := range extra {
		for _, rel := range catalog {
			normalized, ok := normalizeCatalogRelease(rel)
			if !ok {
				continue
			}
			if existing, ok := entries[normalized.ID]; ok {
				if releaseMetadataConflict(existing, normalized) {
					continue
				}
				if existing.SourceURL == "" && normalized.SourceURL != "" {
					existing.SourceURL = normalized.SourceURL
					entries[normalized.ID] = existing
				}
				continue
			}
			entries[normalized.ID] = normalized
		}
	}

	out := make([]Release, 0, len(entries))
	for _, rel := range entries {
		out = append(out, rel)
	}
	SortReleases(out)
	return out
}

// AvailableWithBundled is an alias of Available.
func (s *Store) AvailableWithBundled(extra ...[]Release) []Release {
	return s.Available(extra...)
}

func validateHTTPSURL(raw string) (*url.URL, error) {
	if len(raw) == 0 || len(raw) > 2048 {
		return nil, fmt.Errorf("%w: URL length is invalid", ErrInvalidPackage)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid URL: %v", ErrInvalidPackage, err)
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("%w: URL must be HTTPS without userinfo or fragment", ErrInvalidPackage)
	}
	return u, nil
}

type progressReader struct {
	r       io.Reader
	total   int64
	current int64
	onBytes func(current, total int64)
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 {
		p.current += int64(n)
		if p.onBytes != nil {
			p.onBytes(p.current, p.total)
		}
	}
	return n, err
}

// ImportURL downloads an HTTPS URL into the cache after verifying its SHA-256
// and archive contents. User URLs are never sent through a proxy.
func (s *Store) ImportURL(ctx context.Context, rawURL, expectedSHA string, client *http.Client) (Release, error) {
	return s.ImportURLWithProgress(ctx, rawURL, expectedSHA, client, nil)
}

// ImportURLWithProgress is ImportURL with a byte progress callback.
func (s *Store) ImportURLWithProgress(ctx context.Context, rawURL, expectedSHA string, client *http.Client, onBytes func(current, total int64)) (Release, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := validateHTTPSURL(rawURL); err != nil {
		return Release{}, err
	}
	if !IsValidSHA256(expectedSHA) {
		return Release{}, fmt.Errorf("%w: expected sha256 must be 64 lowercase hex characters", ErrInvalidPackage)
	}
	var httpClient *http.Client
	if client == nil {
		httpClient = &http.Client{}
	} else {
		clone := *client
		httpClient = &clone
	}
	previousRedirect := httpClient.CheckRedirect
	httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return fmt.Errorf("%w: too many redirects", ErrInvalidPackage)
		}
		if req.URL.Scheme != "https" || req.URL.User != nil {
			return fmt.Errorf("%w: redirect must be HTTPS without userinfo", ErrInvalidPackage)
		}
		if previousRedirect != nil {
			return previousRedirect(req, via)
		}
		return nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return Release{}, fmt.Errorf("%w: build request: %v", ErrInvalidPackage, err)
	}
	req.Header.Set("User-Agent", "dst-admin-go-luajit")
	resp, err := httpClient.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("download package: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("download package: unexpected status %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxArchiveBytes {
		return Release{}, fmt.Errorf("%w: response exceeds %d bytes", ErrInvalidPackage, MaxArchiveBytes)
	}
	body := io.Reader(resp.Body)
	if onBytes != nil {
		total := resp.ContentLength
		if total < 0 {
			total = 0
		}
		body = &progressReader{r: resp.Body, total: total, onBytes: onBytes}
	}
	return s.Save(reqCtx, body, expectedSHA)
}
