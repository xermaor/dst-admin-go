package dstMap

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGenerateMapValidatesDimensionsBeforeReading(t *testing.T) {
	g := NewDSTMapGenerator()
	out := filepath.Join(t.TempDir(), "map.png")
	if err := g.GenerateMap("/nonexistent", out, 0, 10); err == nil {
		t.Fatal("zero height should be rejected")
	}
	if err := g.GenerateMap("/nonexistent", out, 5000, 10); err == nil {
		t.Fatal("oversized dimension should be rejected")
	}
	if err := g.GenerateMap("/nonexistent", out, 2048, 2048); err == nil {
		t.Fatal("oversized pixel count should be rejected")
	}
}

func TestExtractDimensions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "save")
	if err := os.WriteFile(path, []byte("height=10,width=20"), 0644); err != nil {
		t.Fatal(err)
	}
	height, width, err := ExtractDimensions(path)
	if err != nil || height != 10 || width != 20 {
		t.Fatalf("got %d,%d err=%v", height, width, err)
	}
}
