package workbench

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"
)

type testPackEntry struct {
	name string
	data []byte
}

func buildTestPack(t *testing.T, entries []testPackEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		hdr := &tar.Header{Name: entry.name, Mode: 0o644, Size: int64(len(entry.data))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if _, err := tw.Write(entry.data); err != nil {
			t.Fatalf("write tar body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func sampleCatalog(t *testing.T) []byte {
	t.Helper()
	catalog := map[string]any{
		"gameVersion": "test-build",
		"entities":    2,
		"illustrated": 1,
		"items": []map[string]any{
			{"id": "twigs", "nameZhCN": "树枝", "nameEn": "Twigs", "type": "item", "image": "images/0123456789abcdef01234567.webp"},
			{"id": "rock", "nameZhCN": "岩石", "nameEn": "Rock", "type": "structure"},
		},
	}
	data, err := json.Marshal(catalog)
	if err != nil {
		t.Fatalf("marshal catalog: %v", err)
	}
	return data
}

func sampleWebP() []byte {
	return append([]byte("RIFF\x00\x00\x00\x00WEBP"), []byte("test-payload")...)
}

func samplePack(t *testing.T) []byte {
	t.Helper()
	return buildTestPack(t, []testPackEntry{
		{name: "workbench/catalog.json", data: sampleCatalog(t)},
		{name: "workbench/README.txt", data: []byte("readme")},
		{name: "workbench/images/0123456789abcdef01234567.webp", data: sampleWebP()},
	})
}

func TestServiceParsesCatalogAndArtwork(t *testing.T) {
	svc, err := NewFromArchive(samplePack(t))
	if err != nil {
		t.Fatalf("NewFromArchive: %v", err)
	}
	catalog, err := svc.Catalog()
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if catalog.GameVersion != "test-build" || catalog.Entities != 2 || catalog.Illustrated != 1 {
		t.Fatalf("unexpected catalog metadata: %+v", catalog)
	}
	if len(catalog.Items) != 2 || catalog.Items[0].ID != "twigs" || catalog.Items[0].ImageURL != "/api/v2/workbench/artwork/twigs" {
		t.Fatalf("unexpected items: %+v", catalog.Items)
	}
	if catalog.Items[1].ImageURL != "" {
		t.Fatalf("unillustrated item has image URL: %+v", catalog.Items[1])
	}
	art, ok, err := svc.Artwork("twigs")
	if err != nil || !ok {
		t.Fatalf("Artwork(twigs) ok=%v err=%v", ok, err)
	}
	if !bytes.Equal(art.Data, sampleWebP()) || art.ETag == "" {
		t.Fatalf("unexpected artwork data or ETag: %+v", art)
	}
	if _, ok, err := svc.Artwork("rock"); err != nil || ok {
		t.Fatalf("Artwork(rock) ok=%v err=%v, want missing image", ok, err)
	}
	if _, ok, err := svc.Artwork("not-a-prefab"); err != nil || ok {
		t.Fatalf("Artwork(invalid) ok=%v err=%v, want not found", ok, err)
	}
}

func TestServiceRejectsInvalidPacks(t *testing.T) {
	cases := []struct {
		name    string
		entries []testPackEntry
		want    string
	}{
		{
			name: "path traversal",
			entries: []testPackEntry{
				{name: "workbench/catalog.json", data: sampleCatalog(t)},
				{name: "workbench/../evil.txt", data: []byte("x")},
			},
			want: "invalid archive path",
		},
		{
			name: "unexpected file",
			entries: []testPackEntry{
				{name: "workbench/catalog.json", data: sampleCatalog(t)},
				{name: "workbench/notes.md", data: []byte("x")},
			},
			want: "unexpected file",
		},
		{
			name: "missing image",
			entries: []testPackEntry{
				{name: "workbench/catalog.json", data: sampleCatalog(t)},
			},
			want: "no images",
		},
		{
			name: "unreferenced image",
			entries: []testPackEntry{
				{name: "workbench/catalog.json", data: sampleCatalog(t)},
				{name: "workbench/images/0123456789abcdef01234567.webp", data: sampleWebP()},
				{name: "workbench/images/aaaaaaaaaaaaaaaaaaaaaaaa.webp", data: sampleWebP()},
			},
			want: "unreferenced images",
		},
		{
			name: "missing referenced image",
			entries: []testPackEntry{
				{name: "workbench/catalog.json", data: sampleCatalog(t)},
				{name: "workbench/images/aaaaaaaaaaaaaaaaaaaaaaaa.webp", data: sampleWebP()},
			},
			want: "missing image",
		},
		{
			name: "non webp image",
			entries: []testPackEntry{
				{name: "workbench/catalog.json", data: sampleCatalog(t)},
				{name: "workbench/images/0123456789abcdef01234567.webp", data: []byte("not an image")},
			},
			want: "not WebP",
		},
		{
			name: "count mismatch",
			entries: []testPackEntry{
				{name: "workbench/catalog.json", data: []byte(`{"gameVersion":"x","entities":3,"illustrated":0,"items":[]}`)},
				{name: "workbench/images/0123456789abcdef01234567.webp", data: sampleWebP()},
			},
			want: "entity count mismatch",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewFromArchive(buildTestPack(t, tc.entries))
			if err == nil {
				t.Fatalf("expected error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err, tc.want)
			}
		})
	}
}

func TestEmbeddedPackLoadsKnownPrefab(t *testing.T) {
	svc := New()
	catalog, err := svc.Catalog()
	if err != nil {
		t.Fatalf("embedded Catalog: %v", err)
	}
	if catalog.GameVersion == "" || len(catalog.Items) == 0 || catalog.Entities != len(catalog.Items) {
		t.Fatalf("embedded catalog incomplete: version=%q entries=%d items=%d", catalog.GameVersion, catalog.Entities, len(catalog.Items))
	}
	found := false
	for _, item := range catalog.Items {
		if item.ID == "twigs" {
			found = true
			if item.ImageURL == "" {
				t.Fatalf("twigs has no image URL")
			}
			break
		}
	}
	if !found {
		t.Fatal("embedded catalog is missing twigs")
	}
	art, ok, err := svc.Artwork("twigs")
	if err != nil || !ok {
		t.Fatalf("embedded artwork twigs ok=%v err=%v", ok, err)
	}
	if len(art.Data) < 12 || !bytes.Equal(art.Data[:4], []byte("RIFF")) || !bytes.Equal(art.Data[8:12], []byte("WEBP")) {
		t.Fatalf("embedded twigs artwork is not WebP")
	}
}
