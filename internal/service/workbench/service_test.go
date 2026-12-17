package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tinyPNG(t *testing.T, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = c.R
		img.Pix[i+1] = c.G
		img.Pix[i+2] = c.B
		img.Pix[i+3] = c.A
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func writeExternalPack(t *testing.T, dataDir, gameVersion string, image []byte) string {
	t.Helper()
	storeDir := filepath.Join(dataDir, storeDirName)
	packRel := "packs/test-pack"
	packDir := filepath.Join(storeDir, filepath.FromSlash(packRel))
	imagesDir := filepath.Join(packDir, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		t.Fatalf("mkdir pack: %v", err)
	}
	catalog := diskCatalog{
		GameVersion: gameVersion,
		Entities:    2,
		Illustrated: 1,
		Items: []diskItem{
			{ID: "twigs", NameZhCN: "树枝", NameEn: "Twigs", Type: "item", Image: "images/0123456789abcdef01234567.png"},
			{ID: "rock", NameZhCN: "岩石", NameEn: "Rock", Type: "structure"},
		},
	}
	meta := packMeta{
		FormatVersion: packFormatVersion,
		Version:       gameVersion + ".1",
		GameVersion:   gameVersion,
		Entities:      2,
		Illustrated:   1,
		Images:        1,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Source:        "/dst",
	}
	for name, payload := range map[string]any{"catalog.json": catalog, "pack.json": meta} {
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(packDir, name), data, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(imagesDir, "0123456789abcdef01234567.png"), image, 0o644); err != nil {
		t.Fatalf("write image: %v", err)
	}
	active, err := json.Marshal(activePointer{Pack: packRel, UpdatedAt: "2026-01-01T00:00:00Z"})
	if err != nil {
		t.Fatalf("marshal active: %v", err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, activeFileName), active, 0o644); err != nil {
		t.Fatalf("write active: %v", err)
	}
	return packDir
}

func TestServiceLoadsExternalPack(t *testing.T) {
	dataDir := t.TempDir()
	img := tinyPNG(t, color.NRGBA{0xFF, 0, 0, 0xFF})
	writeExternalPack(t, dataDir, "test-build", img)
	svc := New(dataDir)
	status := svc.Status()
	if !status.Ready || status.GameVersion != "test-build" || status.Version != "test-build.1" || status.Images != 1 {
		t.Fatalf("unexpected status: %+v", status)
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
	if !bytes.Equal(art.Data, img) || art.ETag != "0123456789abcdef01234567" || art.ContentType != "image/png" {
		t.Fatalf("unexpected artwork: etag=%q contentType=%q bytesMatch=%v", art.ETag, art.ContentType, bytes.Equal(art.Data, img))
	}
	if _, ok, err := svc.Artwork("rock"); err != nil || ok {
		t.Fatalf("Artwork(rock) ok=%v err=%v, want missing image", ok, err)
	}
	if _, ok, err := svc.Artwork("not-a-prefab"); err != nil || ok {
		t.Fatalf("Artwork(invalid) ok=%v err=%v, want not found", ok, err)
	}
}

func TestServiceMissingPackReturnsEmptyCatalog(t *testing.T) {
	svc := New(t.TempDir())
	catalog, err := svc.Catalog()
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if len(catalog.Items) != 0 || catalog.Entities != 0 {
		t.Fatalf("expected empty catalog, got %+v", catalog)
	}
	if svc.Status().Ready {
		t.Fatal("service should not be ready without a pack")
	}
	if _, ok, _ := svc.Artwork("twigs"); ok {
		t.Fatal("expected no artwork without a pack")
	}
}

func TestServiceRejectsInvalidActivePointerOrPack(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, dataDir string)
	}{
		{
			name: "path traversal",
			setup: func(t *testing.T, dataDir string) {
				storeDir := filepath.Join(dataDir, storeDirName)
				if err := os.MkdirAll(storeDir, 0o755); err != nil {
					t.Fatal(err)
				}
				_ = os.WriteFile(filepath.Join(storeDir, activeFileName), []byte(`{"pack":"../escape"}`), 0o644)
			},
		},
		{
			name: "missing referenced image",
			setup: func(t *testing.T, dataDir string) {
				storeDir := filepath.Join(dataDir, storeDirName)
				packDir := filepath.Join(storeDir, "packs", "broken")
				if err := os.MkdirAll(packDir, 0o755); err != nil {
					t.Fatal(err)
				}
				meta := packMeta{FormatVersion: packFormatVersion, GameVersion: "x", Entities: 1, Illustrated: 1, Images: 1, Version: "x.1"}
				catalog := diskCatalog{GameVersion: "x", Entities: 1, Illustrated: 1, Items: []diskItem{{ID: "twigs", Image: "images/0123456789abcdef01234567.png"}}}
				mb, _ := json.Marshal(meta)
				cb, _ := json.Marshal(catalog)
				_ = os.WriteFile(filepath.Join(packDir, "pack.json"), mb, 0o644)
				_ = os.WriteFile(filepath.Join(packDir, "catalog.json"), cb, 0o644)
				_ = os.WriteFile(filepath.Join(storeDir, activeFileName), []byte(`{"pack":"packs/broken"}`), 0o644)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			tc.setup(t, dataDir)
			svc := New(dataDir)
			if svc.Status().Ready {
				t.Fatal("invalid pack must not become ready")
			}
			if strings.TrimSpace(svc.Status().LastError) == "" {
				t.Fatal("expected lastError to describe the invalid pack")
			}
		})
	}
}

func encodeTestKTEXRed(width, height int) []byte {
	blocksWide := (width + 3) / 4
	blocksHigh := (height + 3) / 4
	dataSize := blocksWide * blocksHigh * 16
	buf := make([]byte, 0, 18+dataSize)
	buf = append(buf, "KTEX"...)
	header := uint32((2 << 4) | (1 << 13)) // DXT5, one mipmap
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], header)
	buf = append(buf, tmp[:]...)
	binary.LittleEndian.PutUint16(tmp[:2], uint16(width))
	buf = append(buf, tmp[:2]...)
	binary.LittleEndian.PutUint16(tmp[:2], uint16(height))
	buf = append(buf, tmp[:2]...)
	binary.LittleEndian.PutUint16(tmp[:2], uint16(width*4))
	buf = append(buf, tmp[:2]...)
	binary.LittleEndian.PutUint32(tmp[:], uint32(dataSize))
	buf = append(buf, tmp[:]...)
	block := make([]byte, 16)
	block[0] = 0xFF // alpha0
	block[1] = 0x00 // alpha1; index 0 => 255
	binary.LittleEndian.PutUint16(block[8:10], 0xF800)
	binary.LittleEndian.PutUint16(block[10:12], 0xF800)
	for i := 0; i < blocksWide*blocksHigh; i++ {
		buf = append(buf, block...)
	}
	return buf
}

func writeZip(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for zip: %v", err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(file)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	// Sort for deterministic archives.
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, name := range names {
		writer, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := writer.Write(files[name]); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close file: %v", err)
	}
}

func makeTestDSTInstall(t *testing.T, version string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "version.txt"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	scrapbook := `return {
    test_item = {type="item", subcat="tool", name="test_item", tex="test_item.tex"},
    twigs = {type="item", subcat="material", name="twigs", tex="twigs.tex"},
}`
	prefab := `local a = Prefab("test_item", fn)
local b = Prefab("twigs", fn)
local c = Prefab("MODPREFIX_"..name, fn)
local d = Prefab("other_thing", fn)`
	po := `msgctxt "STRINGS.NAMES.TEST_ITEM"
msgid "Test Item"
msgstr "测试物品"

msgctxt "STRINGS.NAMES.TWIGS"
msgid "Twigs"
msgstr "树枝"
`
	writeZip(t, filepath.Join(root, "data", "databundles", "scripts.zip"), map[string][]byte{
		"scripts/screens/redux/scrapbookdata.lua": []byte(scrapbook),
		"scripts/languages/chinese_s.po":          []byte(po),
		"scripts/prefabs/test.lua":                []byte(prefab),
	})
	atlasXML := `<?xml version="1.0" encoding="utf-8"?>
<Atlas><Texture filename="scrapbook_icons1.tex" /><Elements>
<Element name="test_item.tex" u1="0.0625" u2="0.4375" v1="0.0625" v2="0.4375" />
</Elements></Atlas>`
	writeZip(t, filepath.Join(root, "data", "databundles", "images.zip"), map[string][]byte{
		"images/scrapbook_icons1.xml": []byte(atlasXML),
		"images/scrapbook_icons1.tex": encodeTestKTEXRed(8, 8),
	})
	return root
}

func TestServiceSyncGeneratesExternalPack(t *testing.T) {
	installDir := makeTestDSTInstall(t, "test-build")
	dataDir := t.TempDir()
	svc := New(dataDir)
	svc.SetInstallDirResolver(func(cluster string) (string, error) {
		if cluster != "Master" && cluster != "" {
			t.Fatalf("unexpected cluster %q", cluster)
		}
		return installDir, nil
	})
	status, err := svc.Sync(context.Background(), "Master", false)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if !status.Ready || status.GameVersion != "test-build" || status.Version != "test-build.1" || status.Entities != 3 || status.Illustrated != 1 || status.Images != 1 {
		t.Fatalf("unexpected sync status: %+v", status)
	}
	catalog, err := svc.Catalog()
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	byID := map[string]Entry{}
	for _, item := range catalog.Items {
		byID[item.ID] = item
	}
	if _, exists := byID["modprefix_"]; exists {
		t.Fatal("concatenated prefab prefix should not be indexed")
	}
	testItem, ok := byID["test_item"]
	if !ok {
		t.Fatalf("missing test_item in catalog: %+v", catalog.Items)
	}
	if testItem.NameZhCN != "测试物品" || testItem.NameEn != "Test Item" || testItem.Type != "equipment" || testItem.ImageURL == "" {
		t.Fatalf("unexpected test_item entry: %+v", testItem)
	}
	twigs := byID["twigs"]
	if twigs.NameZhCN != "树枝" || twigs.Type != "item" || twigs.ImageURL != "" {
		t.Fatalf("unexpected twigs entry: %+v", twigs)
	}
	other := byID["other_thing"]
	if other.Type != "other" || other.ImageURL != "" {
		t.Fatalf("unexpected other_thing entry: %+v", other)
	}

	art, ok, err := svc.Artwork("test_item")
	if err != nil || !ok {
		t.Fatalf("Artwork(test_item) ok=%v err=%v", ok, err)
	}
	decoded, err := png.Decode(bytes.NewReader(art.Data))
	if err != nil {
		t.Fatalf("decode generated png: %v", err)
	}
	if decoded.Bounds().Dx() != 4 || decoded.Bounds().Dy() != 4 {
		t.Fatalf("generated icon size = %v", decoded.Bounds())
	}
	r, g, b, a := decoded.At(0, 0).RGBA()
	if r>>8 != 0xFF || g>>8 != 0 || b>>8 != 0 || a>>8 != 0xFF {
		t.Fatalf("unexpected generated pixel: r=%d g=%d b=%d a=%d", r>>8, g>>8, b>>8, a>>8)
	}

	// Same build is a no-op and keeps the active pack.
	before := svc.Status().UpdatedAt
	second, err := svc.Sync(context.Background(), "Master", false)
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if second.UpdatedAt != before {
		t.Fatalf("same build regenerated pack: before=%q after=%q", before, second.UpdatedAt)
	}

	// A new game build regenerates and switches the active pack.
	if err := os.WriteFile(filepath.Join(installDir, "version.txt"), []byte("test-build-2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	updated, err := svc.Sync(context.Background(), "Master", false)
	if err != nil {
		t.Fatalf("update Sync: %v", err)
	}
	if updated.GameVersion != "test-build-2" || updated.Version != "test-build-2.1" {
		t.Fatalf("unexpected updated status: %+v", updated)
	}
	if catalog, _ := svc.Catalog(); catalog.GameVersion != "test-build-2" {
		t.Fatalf("catalog not switched: %+v", catalog)
	}
	// Old pack directories are pruned after the switch.
	entries, err := os.ReadDir(filepath.Join(dataDir, storeDirName, packsDirName))
	if err != nil {
		t.Fatalf("read packs dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly one pack dir after sync, got %d", len(entries))
	}
}
