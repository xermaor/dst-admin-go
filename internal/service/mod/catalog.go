package mod

import (
	"context"
	"dst-admin-go/internal/model"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxCatalogSize    = 1 << 20
	maxCatalogEntries = 500
	catalogCacheTTL   = 5 * time.Minute
)

//go:embed catalog_builtin.json
var builtinCatalogJSON []byte

// CatalogEntry is one curated or remotely published mod in the panel catalog.
type CatalogEntry struct {
	ModID           string   `json:"modId"`
	Name            string   `json:"name"`
	Category        string   `json:"category"`
	Description     string   `json:"description"`
	Tags            []string `json:"tags"`
	Version         string   `json:"version,omitempty"`
	Author          string   `json:"author,omitempty"`
	Installed       bool     `json:"installed"`
	UpdateAvailable bool     `json:"updateAvailable"`
	Source          string   `json:"source"`
}

// CatalogResult is the merged built-in and remote catalog with local install
// and update flags.
type CatalogResult struct {
	Entries     []CatalogEntry `json:"entries"`
	Warnings    []string       `json:"warnings,omitempty"`
	GeneratedAt time.Time      `json:"generatedAt"`
}

type CatalogInstallResult struct {
	ModID     string `json:"modId"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
}

type catalogManifest struct {
	Version int                    `json:"version"`
	Mods    []catalogManifestEntry `json:"mods"`
}

type catalogManifestEntry struct {
	ModID       string   `json:"modId"`
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Version     string   `json:"version"`
	Author      string   `json:"author"`
}

// SetCatalogURL configures an optional HTTPS JSON manifest merged over the
// built-in mod catalog.
func (s *ModService) SetCatalogURL(rawURL string) {
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	s.catalogURL = strings.TrimSpace(rawURL)
	s.catalogCache = nil
	s.catalogFetched = time.Time{}
}

// SetCatalogClient overrides the HTTP client used for catalog downloads (tests).
func (s *ModService) SetCatalogClient(client *http.Client) {
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	if client != nil {
		s.catalogClient = client
	}
}

func validateCatalogEntry(entry *catalogManifestEntry, source string) error {
	entry.ModID = strings.TrimSpace(strings.TrimPrefix(entry.ModID, "workshop-"))
	if err := validateModID(entry.ModID); err != nil {
		return errors.New(source + " 目录包含无效的模组 ID: " + entry.ModID)
	}
	entry.Name = strings.TrimSpace(entry.Name)
	if entry.Name == "" || len(entry.Name) > 256 || !utf8.ValidString(entry.Name) || strings.ContainsAny(entry.Name, "\x00\r\n") {
		return errors.New(source + " 目录模组名称无效: " + entry.ModID)
	}
	entry.Category = strings.TrimSpace(entry.Category)
	if len(entry.Category) > 64 || strings.ContainsAny(entry.Category, "\x00\r\n") {
		return errors.New(source + " 目录分类无效: " + entry.ModID)
	}
	entry.Description = strings.TrimSpace(entry.Description)
	if len(entry.Description) > 4096 || !utf8.ValidString(entry.Description) || strings.ContainsAny(entry.Description, "\x00") {
		return errors.New(source + " 目录描述无效: " + entry.ModID)
	}
	entry.Version = strings.TrimSpace(entry.Version)
	entry.Author = strings.TrimSpace(entry.Author)
	if len(entry.Version) > 64 || len(entry.Author) > 128 || strings.ContainsAny(entry.Version+entry.Author, "\x00\r\n") {
		return errors.New(source + " 目录版本或作者无效: " + entry.ModID)
	}
	if len(entry.Tags) > 20 {
		return errors.New(source + " 目录标签过多: " + entry.ModID)
	}
	for i, tag := range entry.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || len(tag) > 32 || strings.ContainsAny(tag, "\x00\r\n") {
			return errors.New(source + " 目录标签无效: " + entry.ModID)
		}
		entry.Tags[i] = tag
	}
	return nil
}

func entriesFromManifest(data []byte, source string) ([]CatalogEntry, error) {
	var manifest catalogManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, errors.New(source + " 模组目录解析失败: " + err.Error())
	}
	if manifest.Version != 0 && manifest.Version != 1 {
		return nil, errors.New(source + " 模组目录版本不支持")
	}
	if len(manifest.Mods) == 0 {
		return nil, errors.New(source + " 模组目录为空")
	}
	if len(manifest.Mods) > maxCatalogEntries {
		return nil, errors.New(source + " 模组目录条目过多")
	}
	result := make([]CatalogEntry, 0, len(manifest.Mods))
	seen := map[string]bool{}
	for i := range manifest.Mods {
		raw := manifest.Mods[i]
		if err := validateCatalogEntry(&raw, source); err != nil {
			return nil, err
		}
		if seen[raw.ModID] {
			continue
		}
		seen[raw.ModID] = true
		tags := raw.Tags
		if tags == nil {
			tags = []string{}
		}
		result = append(result, CatalogEntry{
			ModID:       raw.ModID,
			Name:        raw.Name,
			Category:    raw.Category,
			Description: raw.Description,
			Tags:        tags,
			Version:     raw.Version,
			Author:      raw.Author,
			Source:      source,
		})
	}
	return result, nil
}

func (s *ModService) fetchCatalog(ctx context.Context) ([]CatalogEntry, error) {
	s.catalogMu.Lock()
	rawURL := s.catalogURL
	client := s.catalogClient
	s.catalogMu.Unlock()
	if rawURL == "" {
		return nil, nil
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("模组目录地址必须是有效的 HTTPS URL")
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New("模组目录返回状态码 " + resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCatalogSize {
		return nil, errors.New("模组目录超过大小限制")
	}
	return entriesFromManifest(data, "remote")
}

// ListCatalog returns built-in entries merged with the optional remote
// manifest, marking installed and update-available mods from the database.
func (s *ModService) ListCatalog(ctx context.Context, refresh bool) (*CatalogResult, error) {
	builtin, err := entriesFromManifest(builtinCatalogJSON, "builtin")
	if err != nil {
		return nil, err
	}
	result := &CatalogResult{
		Entries:     builtin,
		Warnings:    []string{},
		GeneratedAt: time.Now(),
	}

	s.catalogMu.Lock()
	rawURL := s.catalogURL
	cached := append([]CatalogEntry(nil), s.catalogCache...)
	fetched := s.catalogFetched
	s.catalogMu.Unlock()

	if rawURL != "" {
		stale := fetched.IsZero() || time.Since(fetched) > catalogCacheTTL
		if refresh || stale {
			remote, fetchErr := s.fetchCatalog(ctx)
			if fetchErr != nil {
				if refresh {
					return nil, fetchErr
				}
				result.Warnings = append(result.Warnings, "远端模组目录刷新失败: "+fetchErr.Error())
			} else {
				s.catalogMu.Lock()
				s.catalogCache = remote
				s.catalogFetched = time.Now()
				s.catalogMu.Unlock()
				cached = remote
			}
		}
	}

	index := make(map[string]int, len(result.Entries)+len(cached))
	for i, entry := range result.Entries {
		index[entry.ModID] = i
	}
	for _, entry := range cached {
		if i, ok := index[entry.ModID]; ok {
			result.Entries[i] = entry
			continue
		}
		index[entry.ModID] = len(result.Entries)
		result.Entries = append(result.Entries, entry)
	}

	modsByID := map[string]bool{}
	if s.db != nil {
		var mods []model.ModInfo
		if err := s.db.Find(&mods).Error; err != nil {
			return nil, err
		}
		for i := range mods {
			modsByID[mods[i].Modid] = mods[i].Update
		}
	}
	for i := range result.Entries {
		update, installed := modsByID[result.Entries[i].ModID]
		result.Entries[i].Installed = installed
		result.Entries[i].UpdateAvailable = installed && update
	}
	return result, nil
}

// InstallCatalogMod installs a mod listed in the current built-in/cached
// catalog through the normal subscribe pipeline.
func (s *ModService) InstallCatalogMod(ctx context.Context, clusterName, lang, modID string) (*CatalogInstallResult, error) {
	modID = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(modID), "workshop-"))
	if err := validateModID(modID); err != nil {
		return nil, err
	}
	catalog, err := s.ListCatalog(ctx, false)
	if err != nil {
		return nil, err
	}
	entry, ok := findCatalogEntry(catalog.Entries, modID)
	if !ok {
		return nil, errors.New("模组不在目录中: " + modID)
	}
	installed, err := s.SubscribeModByModId(clusterName, modID, lang)
	if err != nil {
		return nil, err
	}
	name := installed.Name
	if name == "" || name == modID {
		name = entry.Name
	}
	return &CatalogInstallResult{
		ModID:     modID,
		Name:      name,
		Installed: true,
	}, nil
}

func findCatalogEntry(entries []CatalogEntry, modID string) (CatalogEntry, bool) {
	for _, entry := range entries {
		if entry.ModID == modID {
			return entry, true
		}
	}
	return CatalogEntry{}, false
}
