package luajit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func githubPayload(tag string, mutate func(*githubRelease)) []byte {
	digest := strings.Repeat("a", 64)
	rel := githubRelease{
		TagName: tag,
		Assets: []githubAsset{
			{
				Name:               upstreamAssetName,
				Size:               2 << 20,
				Digest:             "sha256:" + digest,
				BrowserDownloadURL: defaultDownloadBaseURL + "/" + tag + "/" + upstreamAssetName,
			},
		},
	}
	if mutate != nil {
		mutate(&rel)
	}
	data, _ := json.Marshal(rel)
	return data
}

func TestFetchLatestSuccess(t *testing.T) {
	var gotAccept, gotAgent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAccept = r.Header.Get("Accept")
		gotAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		w.Write(githubPayload("v3.4.3", nil))
	}))
	defer srv.Close()

	uc := NewUpstreamClient("direct")
	uc.HTTPClient = srv.Client()
	uc.APIBaseURL = srv.URL + "/releases/latest"
	uc.DownloadBaseURL = defaultDownloadBaseURL
	rel, err := uc.FetchLatest(context.Background())
	if err != nil {
		t.Fatalf("FetchLatest: %v", err)
	}
	if rel.Version != "3.4.3" || rel.Revision != "v3.4.3" || rel.ID != strings.Repeat("a", 64) ||
		rel.SHA256 != rel.ID || rel.Size != 2<<20 || rel.OS != "linux" || rel.Arch != "amd64" ||
		rel.Channel != ChannelUpstream || rel.SourceURL != defaultDownloadBaseURL+"/v3.4.3/"+upstreamAssetName {
		t.Fatalf("unexpected release: %+v", rel)
	}
	if gotAccept != "application/vnd.github+json" {
		t.Fatalf("Accept = %q", gotAccept)
	}
	if gotAgent == "" {
		t.Fatal("missing User-Agent")
	}
}

func TestFetchLatestRejections(t *testing.T) {
	validDigest := strings.Repeat("a", 64)
	cases := []struct {
		name    string
		payload []byte
	}{
		{"draft", githubPayload("v3.4.3", func(r *githubRelease) { r.Draft = true })},
		{"prerelease", githubPayload("v3.4.3", func(r *githubRelease) { r.Prerelease = true })},
		{"empty tag", githubPayload("", nil)},
		{"non-semver tag", githubPayload("v3.4", func(r *githubRelease) {
			r.Assets[0].BrowserDownloadURL = defaultDownloadBaseURL + "/v3.4/" + upstreamAssetName
		})},
		{"missing asset", githubPayload("v3.4.3", func(r *githubRelease) { r.Assets = nil })},
		{"wrong asset name", githubPayload("v3.4.3", func(r *githubRelease) { r.Assets[0].Name = "windows_Mod.zip" })},
		{"wrong asset url tag", githubPayload("v3.4.3", func(r *githubRelease) {
			r.Assets[0].BrowserDownloadURL = defaultDownloadBaseURL + "/v3.4.2/" + upstreamAssetName
		})},
		{"wrong asset host", githubPayload("v3.4.3", func(r *githubRelease) {
			r.Assets[0].BrowserDownloadURL = "https://evil.example/v3.4.3/linux_Mod.zip"
		})},
		{"missing digest prefix", githubPayload("v3.4.3", func(r *githubRelease) { r.Assets[0].Digest = validDigest })},
		{"uppercase digest", githubPayload("v3.4.3", func(r *githubRelease) {
			r.Assets[0].Digest = "sha256:" + strings.ToUpper(validDigest)
		})},
		{"short digest", githubPayload("v3.4.3", func(r *githubRelease) { r.Assets[0].Digest = "sha256:abcd" })},
		{"size too small", githubPayload("v3.4.3", func(r *githubRelease) { r.Assets[0].Size = 1 << 19 })},
		{"size too large", githubPayload("v3.4.3", func(r *githubRelease) { r.Assets[0].Size = MaxArchiveBytes + 1 })},
		{"malformed json", []byte("{not-json")},
		{"oversized body", bytes.Repeat([]byte(" "), maxUpstreamMetadataSize+10)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Write(tc.payload)
			}))
			defer srv.Close()
			uc := NewUpstreamClient("direct")
			uc.HTTPClient = srv.Client()
			uc.APIBaseURL = srv.URL + "/releases/latest"
			if _, err := uc.FetchLatest(context.Background()); !errors.Is(err, ErrInvalidPackage) {
				t.Fatalf("error = %v, want ErrInvalidPackage", err)
			}
		})
	}
}

func TestFetchLatestProxyFallbackModes(t *testing.T) {
	validPayload := githubPayload("v3.4.3", nil)
	var directCount, proxyCount atomic.Int32
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directCount.Add(1)
		http.Error(w, "upstream down", http.StatusInternalServerError)
	}))
	defer direct.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCount.Add(1)
		if !strings.Contains(r.URL.Path, "releases/latest") {
			http.NotFound(w, r)
			return
		}
		w.Write(validPayload)
	}))
	defer proxy.Close()

	newClient := func(mode string) *UpstreamClient {
		uc := NewUpstreamClient(mode)
		uc.HTTPClient = direct.Client()
		uc.APIBaseURL = direct.URL + "/releases/latest"
		uc.proxyAPIBase = proxy.URL + "/"
		return uc
	}

	rel, err := newClient("auto").FetchLatest(context.Background())
	if err != nil {
		t.Fatalf("auto FetchLatest: %v", err)
	}
	if rel.Version != "3.4.3" || directCount.Load() != 1 || proxyCount.Load() != 1 {
		t.Fatalf("auto counts direct=%d proxy=%d rel=%+v", directCount.Load(), proxyCount.Load(), rel)
	}

	directCount.Store(0)
	proxyCount.Store(0)
	ucDirect := newClient("direct")
	if _, err := ucDirect.FetchLatest(context.Background()); err == nil {
		t.Fatal("direct mode should fail when upstream returns 500")
	}
	if directCount.Load() != 1 || proxyCount.Load() != 0 {
		t.Fatalf("direct mode counts direct=%d proxy=%d", directCount.Load(), proxyCount.Load())
	}

	directCount.Store(0)
	proxyCount.Store(0)
	ucProxy := newClient("proxy")
	if _, err := ucProxy.FetchLatest(context.Background()); err != nil {
		t.Fatalf("proxy mode FetchLatest: %v", err)
	}
	if directCount.Load() != 0 || proxyCount.Load() != 1 {
		t.Fatalf("proxy mode counts direct=%d proxy=%d", directCount.Load(), proxyCount.Load())
	}
}

func TestFetchLatestNoFallbackOnClientError(t *testing.T) {
	var proxyCount atomic.Int32
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer direct.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCount.Add(1)
		w.Write(githubPayload("v3.4.3", nil))
	}))
	defer proxy.Close()

	uc := NewUpstreamClient("auto")
	uc.HTTPClient = direct.Client()
	uc.APIBaseURL = direct.URL + "/releases/latest"
	uc.proxyAPIBase = proxy.URL + "/"
	if _, err := uc.FetchLatest(context.Background()); err == nil {
		t.Fatal("expected 403 error")
	}
	if proxyCount.Load() != 0 {
		t.Fatalf("proxy should not be called on 4xx, got %d calls", proxyCount.Load())
	}
}

func TestDownloadRelease(t *testing.T) {
	zipData, sha := validPackageZip(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3.4.3/"+upstreamAssetName {
			http.NotFound(w, r)
			return
		}
		w.Write(zipData)
	}))
	defer srv.Close()

	rel := Release{
		ID: sha, SHA256: sha, Version: "3.4.3", Revision: "v3.4.3", OS: "linux", Arch: "amd64",
		Size: int64(len(zipData)), Channel: ChannelUpstream, SourceURL: srv.URL + "/v3.4.3/" + upstreamAssetName,
	}
	uc := NewUpstreamClient("direct")
	uc.HTTPClient = srv.Client()
	uc.DownloadBaseURL = srv.URL
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, err := uc.DownloadRelease(context.Background(), rel, store)
	if err != nil {
		t.Fatalf("DownloadRelease: %v", err)
	}
	if got.ID != sha || got.SourceURL != rel.SourceURL || got.Size != int64(len(zipData)) {
		t.Fatalf("unexpected release: %+v", got)
	}
	if _, ok := store.Path(sha); !ok {
		t.Fatal("downloaded package not cached")
	}
}

func TestDownloadReleaseRejectsUntrustedURL(t *testing.T) {
	var requestCount, proxyCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer srv.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCount.Add(1)
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer proxy.Close()

	sha := fakeSHA("abcd")
	store, _ := NewStore(t.TempDir())
	uc := NewUpstreamClient("auto")
	uc.HTTPClient = srv.Client()
	uc.DownloadBaseURL = srv.URL
	uc.proxyDownloadBase = proxy.URL + "/"

	cases := []struct {
		name   string
		base   string
		source string
	}{
		{"other host", srv.URL, "https://example.com/v3.4.3/" + upstreamAssetName},
		{"prefix mismatch", srv.URL + "/download", srv.URL + "/download-other/v3.4.3/" + upstreamAssetName},
		{"insecure remote", "http://example.com", "http://example.com/v3.4.3/" + upstreamAssetName},
		{"path traversal", srv.URL, srv.URL + "/../other/" + upstreamAssetName},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uc.DownloadBaseURL = tc.base
			rel := Release{
				ID: sha, SHA256: sha, Version: "3.4.3", Revision: "v3.4.3", OS: "linux", Arch: "amd64",
				Size: 10, Channel: ChannelUpstream, SourceURL: tc.source,
			}
			if _, err := uc.DownloadRelease(context.Background(), rel, store); !errors.Is(err, ErrInvalidPackage) {
				t.Fatalf("error = %v, want ErrInvalidPackage", err)
			}
		})
	}
	if requestCount.Load() != 0 || proxyCount.Load() != 0 {
		t.Fatalf("untrusted URL triggered requests direct=%d proxy=%d", requestCount.Load(), proxyCount.Load())
	}
}

func TestDownloadReleaseProxyFallbackAndModes(t *testing.T) {
	zipData, sha := validPackageZip(t)
	var directCount, proxyCount atomic.Int32
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directCount.Add(1)
		http.Error(w, "gone", http.StatusInternalServerError)
	}))
	defer direct.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCount.Add(1)
		w.Write(zipData)
	}))
	defer proxy.Close()

	newRelease := func() Release {
		return Release{
			ID: sha, SHA256: sha, Version: "3.4.3", Revision: "v3.4.3", OS: "linux", Arch: "amd64",
			Size: int64(len(zipData)), Channel: ChannelUpstream, SourceURL: direct.URL + "/v3.4.3/" + upstreamAssetName,
		}
	}
	newClient := func(mode string) *UpstreamClient {
		uc := NewUpstreamClient(mode)
		uc.HTTPClient = direct.Client()
		uc.DownloadBaseURL = direct.URL
		uc.proxyDownloadBase = proxy.URL + "/"
		return uc
	}

	store, _ := NewStore(t.TempDir())
	if _, err := newClient("auto").DownloadRelease(context.Background(), newRelease(), store); err != nil {
		t.Fatalf("auto DownloadRelease: %v", err)
	}
	if directCount.Load() != 1 || proxyCount.Load() != 1 {
		t.Fatalf("auto counts direct=%d proxy=%d", directCount.Load(), proxyCount.Load())
	}

	directCount.Store(0)
	proxyCount.Store(0)
	if _, err := newClient("direct").DownloadRelease(context.Background(), newRelease(), store); err == nil {
		t.Fatal("direct mode should fail")
	}
	if directCount.Load() != 1 || proxyCount.Load() != 0 {
		t.Fatalf("direct counts direct=%d proxy=%d", directCount.Load(), proxyCount.Load())
	}

	directCount.Store(0)
	proxyCount.Store(0)
	store2, _ := NewStore(t.TempDir())
	if _, err := newClient("proxy").DownloadRelease(context.Background(), newRelease(), store2); err != nil {
		t.Fatalf("proxy DownloadRelease: %v", err)
	}
	if directCount.Load() != 0 || proxyCount.Load() != 1 {
		t.Fatalf("proxy counts direct=%d proxy=%d", directCount.Load(), proxyCount.Load())
	}
}

func TestDownloadReleaseSizeMismatch(t *testing.T) {
	zipData, sha := validPackageZip(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(zipData)
	}))
	defer srv.Close()
	rel := Release{
		ID: sha, SHA256: sha, Version: "3.4.3", Revision: "v3.4.3", OS: "linux", Arch: "amd64",
		Size: int64(len(zipData)) + 100, Channel: ChannelUpstream, SourceURL: srv.URL + "/v3.4.3/" + upstreamAssetName,
	}
	uc := NewUpstreamClient("direct")
	uc.HTTPClient = srv.Client()
	uc.DownloadBaseURL = srv.URL
	store, _ := NewStore(t.TempDir())
	if _, err := uc.DownloadRelease(context.Background(), rel, store); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("error = %v, want ErrInvalidPackage", err)
	}
	assertStoreEmpty(t, store)
}

func TestUpstreamCache(t *testing.T) {
	dir := t.TempDir()
	relA := Release{
		ID: fakeSHA("a1"), SHA256: fakeSHA("a1"), Version: "3.4.3", Revision: "v3.4.3",
		OS: "linux", Arch: "amd64", Size: 2 << 20, Channel: ChannelUpstream,
		SourceURL: defaultDownloadBaseURL + "/v3.4.3/" + upstreamAssetName,
	}
	if err := SaveUpstreamCache(dir, relA); err != nil {
		t.Fatalf("SaveUpstreamCache: %v", err)
	}
	path := filepath.Join(dir, "catalog", "upstream.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("upstream cache missing: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("upstream cache mode = %v, want 0600", info.Mode().Perm())
		}
	}
	relB := Release{
		ID: fakeSHA("b2"), SHA256: fakeSHA("b2"), Version: "3.10.0", Revision: "v3.10.0",
		OS: "linux", Arch: "amd64", Size: 2 << 20, Channel: ChannelUpstream,
		SourceURL: defaultDownloadBaseURL + "/v3.10.0/" + upstreamAssetName,
	}
	if err := SaveUpstreamCache(dir, relB); err != nil {
		t.Fatalf("SaveUpstreamCache second: %v", err)
	}
	loaded := LoadUpstreamCache(dir)
	if len(loaded) != 2 || loaded[0].ID != relB.ID || loaded[1].ID != relA.ID {
		t.Fatalf("LoadUpstreamCache = %+v", loaded)
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	} else if len(entries) != 1 {
		t.Fatalf("unexpected temp files left in catalog dir: %d", len(entries))
	}
	if err := os.WriteFile(path, []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := LoadUpstreamCache(dir); got != nil {
		t.Fatalf("corrupt cache should load nil, got %+v", got)
	}
	if err := SaveUpstreamCache(dir, Release{ID: "bad"}); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("invalid release error = %v", err)
	}
}
