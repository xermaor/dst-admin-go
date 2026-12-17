package luajit

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestNewStoreCleansStaleEntries(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".download-abc", ".validate-xyz", "keep.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, ".validate-dir"), 0700); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for _, name := range []string{".download-abc", ".validate-xyz", ".validate-dir"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("stale entry %q not removed", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.txt")); err != nil {
		t.Fatalf("regular file removed: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0700 {
			t.Fatalf("cache dir mode = %v, want 0700", info.Mode().Perm())
		}
	}
	wantBundle := "18db56f41410ee7be86cd03e2e175aa6e95c5c795c0052346961ee42500167a5"
	for _, bundles := range [][]BundledPackage{BundledPackages(), store.BundledPackages()} {
		if len(bundles) != 1 {
			t.Fatalf("expected one embedded bundle, got %d", len(bundles))
		}
		rel := bundles[0].Release
		if rel.ID != wantBundle || rel.Channel != ChannelCompatibility || rel.Revision != "4aed5dc-debian12" {
			t.Fatalf("unexpected embedded bundle: %+v", rel)
		}
	}
}

func TestStoreSaveGetListPath(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	zipData, sha := validPackageZip(t)
	release, err := store.Save(context.Background(), bytes.NewReader(zipData), sha)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if release.ID != sha || release.SHA256 != sha || release.Version != "3.4.3" ||
		release.OS != "linux" || release.Arch != "amd64" || release.Channel != ChannelUpstream ||
		release.Size != int64(len(zipData)) {
		t.Fatalf("unexpected release: %+v", release)
	}
	zipPath := filepath.Join(store.cacheDir, sha+".zip")
	metaPath := filepath.Join(store.cacheDir, sha+".json")
	if _, err := os.Stat(zipPath); err != nil {
		t.Fatalf("zip not cached: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(metaPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("metadata mode = %v, want 0600", info.Mode().Perm())
		}
	}
	got, ok := store.Get(sha)
	if !ok || got.ID != sha || got.Version != "3.4.3" {
		t.Fatalf("Get = %+v, %v", got, ok)
	}
	if _, ok := store.Get("not-a-sha"); ok {
		t.Fatal("Get accepted invalid id")
	}
	list := store.List()
	if len(list) != 1 || list[0].ID != sha {
		t.Fatalf("List = %+v", list)
	}
	path, ok := store.Path(sha)
	if !ok || path != zipPath {
		t.Fatalf("Path = %q, %v", path, ok)
	}
	// Saving the same archive again is idempotent.
	if _, err := store.Save(context.Background(), bytes.NewReader(zipData), ""); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	// Corrupt metadata is ignored by Get/List and invalidates Path.
	if err := os.WriteFile(metaPath, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Get(sha); ok {
		t.Fatal("Get accepted corrupt metadata")
	}
	if len(store.List()) != 0 {
		t.Fatal("List included corrupt metadata")
	}
	if _, ok := store.Path(sha); ok {
		t.Fatal("Path accepted corrupt metadata")
	}
	// Missing zip invalidates Path.
	if _, err := store.Save(context.Background(), bytes.NewReader(zipData), sha); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(zipPath); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Path(sha); ok {
		t.Fatal("Path accepted missing zip")
	}
}

func TestStoreSaveRejectionsLeaveNoFinalFiles(t *testing.T) {
	zipData, sha := validPackageZip(t)
	t.Run("sha mismatch", func(t *testing.T) {
		store, err := NewStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		wrong := fakeSHA("deadbeef")
		if _, err := store.Save(context.Background(), bytes.NewReader(zipData), wrong); !errors.Is(err, ErrInvalidPackage) {
			t.Fatalf("Save error = %v", err)
		}
		assertStoreEmpty(t, store)
	})
	t.Run("invalid expected sha format", func(t *testing.T) {
		store, _ := NewStore(t.TempDir())
		if _, err := store.Save(context.Background(), bytes.NewReader(zipData), strings.ToUpper(sha)); !errors.Is(err, ErrInvalidPackage) {
			t.Fatalf("Save error = %v", err)
		}
		assertStoreEmpty(t, store)
	})
	t.Run("invalid archive", func(t *testing.T) {
		store, _ := NewStore(t.TempDir())
		bad := zipBytes(t, mutateFiles(func(files map[string][]byte) { delete(files, "modmain.lua") }))
		if _, err := store.Save(context.Background(), bytes.NewReader(bad), ""); !errors.Is(err, ErrInvalidPackage) {
			t.Fatalf("Save error = %v", err)
		}
		assertStoreEmpty(t, store)
	})
	t.Run("canceled context", func(t *testing.T) {
		store, _ := NewStore(t.TempDir())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := store.Save(ctx, bytes.NewReader(zipData), sha); err == nil {
			t.Fatal("expected context error")
		}
		assertStoreEmpty(t, store)
	})
}

func assertStoreEmpty(t *testing.T, store *Store) {
	t.Helper()
	entries, err := os.ReadDir(store.cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("cache not cleaned: %v", names)
	}
}

func TestStoreEnsureAvailable(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnsureAvailable("bad"); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("invalid id error = %v", err)
	}
	missingID := fakeSHA("abc123")
	if _, err := store.EnsureAvailable(missingID); !errors.Is(err, ErrNotCached) {
		t.Fatalf("not cached error = %v", err)
	}
	store.bundled = append(store.bundled, BundledPackage{
		File: "missing.zip",
		Release: Release{
			ID: missingID, SHA256: missingID, Version: "3.4.3", OS: "linux", Arch: "amd64",
			Channel: ChannelCompatibility, Size: 10,
		},
	})
	if _, err := store.EnsureAvailable(missingID); !errors.Is(err, ErrBundledUnavailable) {
		t.Fatalf("bundled unavailable error = %v", err)
	}

	zipData, sha := validPackageZip(t)
	if _, err := store.Save(context.Background(), bytes.NewReader(zipData), sha); err != nil {
		t.Fatal(err)
	}
	path, err := store.EnsureAvailable(sha)
	if err != nil {
		t.Fatalf("EnsureAvailable cached: %v", err)
	}
	if path == "" {
		t.Fatal("expected cached path")
	}
}

func TestBundledCompatibilityPackageAvailable(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "18db56f41410ee7be86cd03e2e175aa6e95c5c795c0052346961ee42500167a5"
	zipPath, err := store.EnsureAvailable(id)
	if err != nil {
		t.Fatalf("EnsureAvailable embedded compatibility package: %v", err)
	}
	info, err := os.Stat(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 53495632 {
		t.Fatalf("embedded package size = %d, want 53495632", info.Size())
	}
	rel, ok := store.Get(id)
	if !ok || rel.Channel != ChannelCompatibility || rel.Revision != "4aed5dc-debian12" || rel.Version != "3.4.3" {
		t.Fatalf("unexpected embedded release metadata: %+v ok=%v", rel, ok)
	}
}

func TestStoreAvailable(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	zipData, cachedSHA := validPackageZip(t)
	if _, err := store.Save(context.Background(), bytes.NewReader(zipData), cachedSHA); err != nil {
		t.Fatal(err)
	}
	bundledID := fakeSHA("b001")
	store.bundled = append(store.bundled, BundledPackage{
		File: "compat.zip",
		Release: Release{
			ID: bundledID, SHA256: bundledID, Version: "3.4.3", Revision: "r", OS: "linux", Arch: "amd64",
			Channel: ChannelCompatibility, Size: 20,
		},
	})
	upstreamNewID := fakeSHA("b002")
	compatNewID := fakeSHA("b003")
	conflictExtra := []Release{
		{ID: cachedSHA, SHA256: cachedSHA, Version: "9.9.9", OS: "linux", Arch: "amd64", Channel: ChannelUpstream, Size: int64(len(zipData))},
		{ID: upstreamNewID, SHA256: upstreamNewID, Version: "3.10.0", Revision: "v3.10.0", OS: "linux", Arch: "amd64", Channel: ChannelUpstream, Size: 30, SourceURL: "https://example.com/a.zip"},
		{ID: upstreamNewID, SHA256: upstreamNewID, Version: "1.0.0", OS: "linux", Arch: "amd64", Channel: ChannelUpstream, Size: 30},
		{ID: compatNewID, SHA256: compatNewID, Version: "9.0.0", OS: "linux", Arch: "amd64", Channel: ChannelCompatibility, Size: 40},
		{ID: "not-valid", Version: "1.0.0"},
	}
	got := store.Available(conflictExtra)
	ids := make([]string, 0, len(got))
	for _, rel := range got {
		ids = append(ids, rel.ID)
	}
	embeddedUpstreamID := "ffcd56105b119d152264def40e3236f778ca9b1b86077b19f56f24b8dfd8cb21"
	embeddedCompatID := "18db56f41410ee7be86cd03e2e175aa6e95c5c795c0052346961ee42500167a5"
	want := []string{upstreamNewID, cachedSHA, embeddedUpstreamID, compatNewID, bundledID, embeddedCompatID}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("Available order = %v, want %v", ids, want)
	}
	if got[1].Version != "3.4.3" {
		t.Fatalf("conflicting extra replaced authoritative metadata: %+v", got[1])
	}
	if got[0].Version != "3.10.0" || got[0].SourceURL != "https://example.com/a.zip" {
		t.Fatalf("unexpected extra release: %+v", got[0])
	}
	if again := store.AvailableWithBundled(); len(again) != 4 {
		t.Fatalf("AvailableWithBundled = %+v", again)
	}
}

func TestImportURL(t *testing.T) {
	zipData, sha := validPackageZip(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/package.zip" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Write(zipData)
	}))
	defer srv.Close()

	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var lastCurrent, lastTotal int64
	release, err := store.ImportURLWithProgress(context.Background(), srv.URL+"/package.zip", sha, srv.Client(), func(current, total int64) {
		lastCurrent, lastTotal = current, total
	})
	if err != nil {
		t.Fatalf("ImportURL: %v", err)
	}
	if release.ID != sha || release.Version != "3.4.3" || release.Size != int64(len(zipData)) {
		t.Fatalf("unexpected release: %+v", release)
	}
	if lastCurrent != int64(len(zipData)) || lastTotal != int64(len(zipData)) {
		t.Fatalf("progress = %d/%d, want %d", lastCurrent, lastTotal, len(zipData))
	}
	if _, ok := store.Path(sha); !ok {
		t.Fatal("imported package not cached")
	}
}

func TestImportURLValidation(t *testing.T) {
	store, _ := NewStore(t.TempDir())
	_, sha := validPackageZip(t)
	validSHA := sha
	cases := []struct {
		name string
		url  string
		sha  string
	}{
		{"http url", "http://example.com/package.zip", validSHA},
		{"userinfo", "https://user:pass@example.com/package.zip", validSHA},
		{"fragment", "https://example.com/package.zip#frag", validSHA},
		{"too long", "https://example.com/" + strings.Repeat("a", 2048), validSHA},
		{"bad sha", "https://example.com/package.zip", "abc"},
		{"empty sha", "https://example.com/package.zip", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := store.ImportURL(context.Background(), tc.url, tc.sha, nil)
			if !errors.Is(err, ErrInvalidPackage) {
				t.Fatalf("error = %v, want ErrInvalidPackage", err)
			}
		})
	}
}

func TestImportURLFailures(t *testing.T) {
	zipData, sha := validPackageZip(t)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zip":
			w.Write(zipData)
		case "/notfound":
			http.NotFound(w, r)
		case "/oversize":
			w.Header().Set("Content-Length", strconv.FormatInt(MaxArchiveBytes+1, 10))
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("tiny"))
		default:
			if strings.HasPrefix(r.URL.Path, "/r") {
				n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/r"))
				if n < 8 {
					http.Redirect(w, r, "/r"+strconv.Itoa(n+1), http.StatusFound)
					return
				}
				w.Write(zipData)
				return
			}
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewTLSServer(handler)
	defer srv.Close()

	t.Run("status", func(t *testing.T) {
		store, _ := NewStore(t.TempDir())
		if _, err := store.ImportURL(context.Background(), srv.URL+"/notfound", sha, srv.Client()); err == nil {
			t.Fatal("expected status error")
		}
		assertStoreEmpty(t, store)
	})
	t.Run("sha mismatch", func(t *testing.T) {
		store, _ := NewStore(t.TempDir())
		wrong := fakeSHA("1234")
		if _, err := store.ImportURL(context.Background(), srv.URL+"/zip", wrong, srv.Client()); !errors.Is(err, ErrInvalidPackage) {
			t.Fatalf("error = %v", err)
		}
		assertStoreEmpty(t, store)
	})
	t.Run("redirect limit", func(t *testing.T) {
		store, _ := NewStore(t.TempDir())
		if _, err := store.ImportURL(context.Background(), srv.URL+"/r0", sha, srv.Client()); err == nil {
			t.Fatal("expected redirect error")
		}
		assertStoreEmpty(t, store)
	})
	t.Run("oversize content length", func(t *testing.T) {
		store, _ := NewStore(t.TempDir())
		if _, err := store.ImportURL(context.Background(), srv.URL+"/oversize", sha, srv.Client()); !errors.Is(err, ErrInvalidPackage) {
			t.Fatalf("error = %v", err)
		}
		assertStoreEmpty(t, store)
	})
	t.Run("redirect to http rejected", func(t *testing.T) {
		redirectSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://example.com/package.zip", http.StatusFound)
		}))
		defer redirectSrv.Close()
		store, _ := NewStore(t.TempDir())
		if _, err := store.ImportURL(context.Background(), redirectSrv.URL+"/package.zip", sha, redirectSrv.Client()); err == nil {
			t.Fatal("expected insecure redirect rejection")
		}
		assertStoreEmpty(t, store)
	})
}
