package workbench

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"sync"
)

//go:embed assets/artwork-pack.tar.gz
var embeddedPack []byte

const (
	maxCatalogBytes    = 4 << 20
	maxImageBytes      = 256 << 10
	maxReadmeBytes     = 64 << 10
	maxInstalledBytes  = 32 << 20
	maxArchiveEntries  = 10002
	prefabIDPattern    = `^[a-z0-9_]{1,64}$`
	imagePathPattern   = `^images/[a-f0-9]{24}\.webp$`
	artworkRoutePrefix = "/api/v2/workbench/artwork/"
)

var (
	prefabIDRegex  = regexp.MustCompile(prefabIDPattern)
	imagePathRegex = regexp.MustCompile(imagePathPattern)
)

// Entry is one searchable prefab in the workbench catalog.
type Entry struct {
	ID       string `json:"id"`
	NameZhCN string `json:"nameZhCN"`
	NameEn   string `json:"nameEn"`
	Type     string `json:"type"`
	ImageURL string `json:"imageUrl,omitempty"`
}

// Catalog is the read-only content of the embedded artwork pack.
type Catalog struct {
	GameVersion string  `json:"gameVersion"`
	Entities    int     `json:"entities"`
	Illustrated int     `json:"illustrated"`
	Items       []Entry `json:"items"`
}

// Artwork is the raw WebP payload and validator token for one prefab icon.
type Artwork struct {
	Data []byte
	ETag string
}

// Service serves the embedded workbench entity catalog and its WebP artwork.
type Service struct {
	archive  []byte
	once     sync.Once
	loadErr  error
	catalog  Catalog
	images   map[string]Artwork
	byPrefab map[string]string
}

// New returns a service backed by the pack embedded in the binary.
func New() *Service {
	return &Service{archive: embeddedPack}
}

// NewFromArchive builds a service from an explicit pack archive. It is used by
// tests and lets callers validate a pack without relying on the embedded copy.
func NewFromArchive(data []byte) (*Service, error) {
	svc := &Service{archive: data}
	if err := svc.load(); err != nil {
		return nil, err
	}
	return svc, nil
}

func (s *Service) load() error {
	s.once.Do(func() {
		s.loadErr = s.parseArchive()
	})
	return s.loadErr
}

func readLimited(r io.Reader, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("file exceeds %d byte limit", limit)
	}
	return data, nil
}

func cleanArchiveName(name string) (string, error) {
	if strings.Contains(name, "\\") {
		return "", fmt.Errorf("invalid archive path %q", name)
	}
	cleaned := path.Clean(name)
	if cleaned != name || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") || cleaned == ".." {
		return "", fmt.Errorf("invalid archive path %q", name)
	}
	if !strings.HasPrefix(cleaned, "workbench/") {
		return "", fmt.Errorf("unexpected archive path %q", name)
	}
	return strings.TrimPrefix(cleaned, "workbench/"), nil
}

func (s *Service) parseArchive() error {
	if len(s.archive) == 0 {
		return errors.New("workbench artwork pack is empty")
	}
	gz, err := gzip.NewReader(bytes.NewReader(s.archive))
	if err != nil {
		return fmt.Errorf("open artwork pack: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	var catalogBytes []byte
	rawImages := make(map[string][]byte)
	entries := 0
	installedBytes := 0

	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read artwork pack: %w", err)
		}
		entries++
		if entries > maxArchiveEntries {
			return errors.New("artwork pack has too many entries")
		}
		if header.Typeflag == tar.TypeDir {
			continue
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			return fmt.Errorf("unsupported archive entry type for %q", header.Name)
		}
		if header.Size < 0 {
			return fmt.Errorf("invalid archive entry size for %q", header.Name)
		}
		name, err := cleanArchiveName(header.Name)
		if err != nil {
			return err
		}
		var data []byte
		switch {
		case name == "catalog.json":
			if header.Size > maxCatalogBytes {
				return errors.New("catalog.json is too large")
			}
			data, err = readLimited(tr, maxCatalogBytes)
			if err != nil {
				return fmt.Errorf("read catalog.json: %w", err)
			}
			if catalogBytes != nil {
				return errors.New("duplicate catalog.json in artwork pack")
			}
			catalogBytes = data
		case name == "README.txt":
			if header.Size > maxReadmeBytes {
				return errors.New("README.txt is too large")
			}
			if _, err := io.Copy(io.Discard, tr); err != nil {
				return fmt.Errorf("read README.txt: %w", err)
			}
		case imagePathRegex.MatchString(name):
			if header.Size > maxImageBytes {
				return fmt.Errorf("image %q is too large", name)
			}
			data, err = readLimited(tr, maxImageBytes)
			if err != nil {
				return fmt.Errorf("read image %q: %w", name, err)
			}
			if len(data) < 12 || !bytes.Equal(data[:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) {
				return fmt.Errorf("image %q is not WebP", name)
			}
			if _, exists := rawImages[name]; exists {
				return fmt.Errorf("duplicate image %q", name)
			}
			rawImages[name] = data
		default:
			return fmt.Errorf("unexpected file %q in artwork pack", name)
		}
		installedBytes += len(data)
		if installedBytes > maxInstalledBytes {
			return errors.New("artwork pack payload exceeds size limit")
		}
	}
	if catalogBytes == nil {
		return errors.New("artwork pack is missing catalog.json")
	}
	if len(rawImages) == 0 {
		return errors.New("artwork pack has no images")
	}

	var raw struct {
		GameVersion string `json:"gameVersion"`
		Entities    int    `json:"entities"`
		Illustrated int    `json:"illustrated"`
		Items       []struct {
			ID       string `json:"id"`
			NameZhCN string `json:"nameZhCN"`
			NameEn   string `json:"nameEn"`
			Type     string `json:"type"`
			Image    string `json:"image"`
		} `json:"items"`
	}
	if err := json.Unmarshal(catalogBytes, &raw); err != nil {
		return fmt.Errorf("parse catalog.json: %w", err)
	}
	if strings.TrimSpace(raw.GameVersion) == "" {
		return errors.New("catalog.json is missing gameVersion")
	}
	if len(raw.Items) == 0 || raw.Entities != len(raw.Items) {
		return errors.New("catalog.json entity count mismatch")
	}

	images := make(map[string]Artwork, len(rawImages))
	for name, data := range rawImages {
		sum := sha256.Sum256(data)
		images[name] = Artwork{
			Data: data,
			ETag: hex.EncodeToString(sum[:8]),
		}
	}

	items := make([]Entry, 0, len(raw.Items))
	byPrefab := make(map[string]string, len(raw.Items))
	usedImages := make(map[string]struct{}, len(images))
	seen := make(map[string]struct{}, len(raw.Items))
	illustrated := 0
	for _, rawItem := range raw.Items {
		if !prefabIDRegex.MatchString(rawItem.ID) {
			return fmt.Errorf("invalid prefab id %q", rawItem.ID)
		}
		if _, exists := seen[rawItem.ID]; exists {
			return fmt.Errorf("duplicate prefab id %q", rawItem.ID)
		}
		seen[rawItem.ID] = struct{}{}
		entry := Entry{
			ID:       rawItem.ID,
			NameZhCN: rawItem.NameZhCN,
			NameEn:   rawItem.NameEn,
			Type:     rawItem.Type,
		}
		if rawItem.Image != "" {
			if !imagePathRegex.MatchString(rawItem.Image) {
				return fmt.Errorf("invalid image path %q for prefab %q", rawItem.Image, rawItem.ID)
			}
			if _, exists := images[rawItem.Image]; !exists {
				return fmt.Errorf("missing image %q for prefab %q", rawItem.Image, rawItem.ID)
			}
			illustrated++
			entry.ImageURL = artworkRoutePrefix + rawItem.ID
			byPrefab[rawItem.ID] = rawItem.Image
			usedImages[rawItem.Image] = struct{}{}
		}
		items = append(items, entry)
	}
	if raw.Illustrated != illustrated {
		return errors.New("catalog.json illustrated count mismatch")
	}
	if len(usedImages) != len(images) {
		return errors.New("artwork pack contains unreferenced images")
	}

	s.catalog = Catalog{
		GameVersion: raw.GameVersion,
		Entities:    len(items),
		Illustrated: illustrated,
		Items:       items,
	}
	s.images = images
	s.byPrefab = byPrefab
	return nil
}

// Catalog returns the loaded prefab catalog.
func (s *Service) Catalog() (Catalog, error) {
	if s == nil {
		return Catalog{}, errors.New("workbench service is nil")
	}
	if err := s.load(); err != nil {
		return Catalog{}, err
	}
	return s.catalog, nil
}

// Artwork returns the icon bytes for a prefab, if that prefab has an image.
func (s *Service) Artwork(prefab string) (Artwork, bool, error) {
	if s == nil {
		return Artwork{}, false, errors.New("workbench service is nil")
	}
	if !prefabIDRegex.MatchString(prefab) {
		return Artwork{}, false, nil
	}
	if err := s.load(); err != nil {
		return Artwork{}, false, err
	}
	imagePath, ok := s.byPrefab[prefab]
	if !ok {
		return Artwork{}, false, nil
	}
	art, ok := s.images[imagePath]
	if !ok {
		return Artwork{}, false, fmt.Errorf("missing artwork for prefab %q", prefab)
	}
	return art, true, nil
}
