package luajit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultAPIBaseURL       = "https://api.github.com/repos/fesily/DontStarveLuaJIT2/releases/latest"
	defaultDownloadBaseURL  = "https://github.com/fesily/DontStarveLuaJIT2/releases/download"
	defaultProxyAPIBase     = "https://gh-proxy.com/"
	defaultProxyDownload    = "https://ghfast.top/"
	maxUpstreamMetadataSize = 1 << 20
	minUpstreamPackageSize  = 1 << 20
	upstreamUserAgent       = "dst-admin-go-luajit"
	upstreamAssetName       = "linux_Mod.zip"

	accessAuto   = "auto"
	accessDirect = "direct"
	accessProxy  = "proxy"
)

type githubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	Digest             string `json:"digest"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName    string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []githubAsset `json:"assets"`
}

type httpStatusError struct {
	Code int
	URL  string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("unexpected HTTP status %d from %s", e.Code, e.URL)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// validateUpstreamEndpoint requires HTTPS, except for loopback HTTP endpoints
// used by local tests/overrides.
func validateUpstreamEndpoint(raw string) (*url.URL, error) {
	if raw == "" || len(raw) > 4096 {
		return nil, fmt.Errorf("%w: invalid upstream URL length", ErrInvalidPackage)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid upstream URL: %v", ErrInvalidPackage, err)
	}
	if u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("%w: upstream URL must not contain userinfo or fragment", ErrInvalidPackage)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return nil, fmt.Errorf("%w: upstream URL must use HTTPS", ErrInvalidPackage)
		}
	default:
		return nil, fmt.Errorf("%w: upstream URL must use HTTPS", ErrInvalidPackage)
	}
	return u, nil
}

func validateTrustedUpstreamURL(raw, base string) error {
	baseURL, err := validateUpstreamEndpoint(base)
	if err != nil {
		return fmt.Errorf("%w: invalid trusted download base", ErrInvalidPackage)
	}
	if _, err := validateUpstreamEndpoint(raw); err != nil {
		return err
	}
	prefix := strings.TrimRight(base, "/") + "/"
	if !strings.HasPrefix(raw, prefix) {
		return fmt.Errorf("%w: URL is not a trusted upstream release URL", ErrInvalidPackage)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host != baseURL.Host {
		return fmt.Errorf("%w: URL is not a trusted upstream release URL", ErrInvalidPackage)
	}
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment == ".." {
			return fmt.Errorf("%w: upstream URL contains path traversal", ErrInvalidPackage)
		}
	}
	return nil
}

func joinProxyURL(proxyBase, rawURL string) (string, error) {
	if _, err := validateUpstreamEndpoint(proxyBase); err != nil {
		return "", fmt.Errorf("%w: invalid proxy base URL", ErrInvalidPackage)
	}
	if _, err := validateUpstreamEndpoint(rawURL); err != nil {
		return "", err
	}
	return strings.TrimRight(proxyBase, "/") + "/" + rawURL, nil
}

func newUpstreamHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: -1}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		ExpectContinueTimeout: 0,
		DisableKeepAlives:     true,
		MaxIdleConns:          0,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return fmt.Errorf("%w: too many redirects", ErrInvalidPackage)
			}
			if _, err := validateUpstreamEndpoint(req.URL.String()); err != nil {
				return err
			}
			if req.URL.User != nil {
				return fmt.Errorf("%w: redirect must not contain userinfo", ErrInvalidPackage)
			}
			return nil
		},
	}
}

func normalizeAccessMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case accessDirect:
		return accessDirect
	case accessProxy:
		return accessProxy
	default:
		return accessAuto
	}
}

func readLimited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%w: response exceeds %d bytes", ErrInvalidPackage, max)
	}
	return data, nil
}

func parseUpstreamRelease(data []byte, downloadBase string) (Release, error) {
	var payload githubRelease
	if err := json.Unmarshal(data, &payload); err != nil {
		return Release{}, fmt.Errorf("%w: parse upstream metadata: %v", ErrInvalidPackage, err)
	}
	tag := strings.TrimSpace(payload.TagName)
	if tag == "" {
		return Release{}, fmt.Errorf("%w: upstream tag_name is empty", ErrInvalidPackage)
	}
	if payload.Draft || payload.Prerelease {
		return Release{}, fmt.Errorf("%w: upstream release is draft or prerelease", ErrInvalidPackage)
	}
	version := strings.TrimPrefix(tag, "v")
	if _, ok := ParseSemver(version); !ok {
		return Release{}, fmt.Errorf("%w: upstream tag_name %q is not semver", ErrInvalidPackage, tag)
	}

	var asset *githubAsset
	for i := range payload.Assets {
		if payload.Assets[i].Name == upstreamAssetName {
			asset = &payload.Assets[i]
			break
		}
	}
	if asset == nil {
		return Release{}, fmt.Errorf("%w: upstream release has no %s asset", ErrInvalidPackage, upstreamAssetName)
	}
	if !strings.HasPrefix(asset.Digest, "sha256:") {
		return Release{}, fmt.Errorf("%w: upstream asset digest is not sha256", ErrInvalidPackage)
	}
	digestHex := strings.TrimPrefix(asset.Digest, "sha256:")
	if !IsValidSHA256(digestHex) {
		return Release{}, fmt.Errorf("%w: upstream asset digest is invalid", ErrInvalidPackage)
	}
	if asset.Size < minUpstreamPackageSize || asset.Size > MaxArchiveBytes {
		return Release{}, fmt.Errorf("%w: upstream asset size %d is out of range", ErrInvalidPackage, asset.Size)
	}

	baseURL, err := validateUpstreamEndpoint(downloadBase)
	if err != nil {
		return Release{}, fmt.Errorf("%w: invalid download base", ErrInvalidPackage)
	}
	expectedURL := strings.TrimRight(downloadBase, "/") + "/" + tag + "/" + upstreamAssetName
	if asset.BrowserDownloadURL != expectedURL {
		return Release{}, fmt.Errorf("%w: upstream asset URL does not match trusted release URL", ErrInvalidPackage)
	}
	assetURL, err := validateUpstreamEndpoint(asset.BrowserDownloadURL)
	if err != nil {
		return Release{}, err
	}
	if assetURL.Host != baseURL.Host {
		return Release{}, fmt.Errorf("%w: upstream asset host mismatch", ErrInvalidPackage)
	}

	return Release{
		ID:        digestHex,
		Version:   version,
		Revision:  tag,
		OS:        "linux",
		Arch:      "amd64",
		SHA256:    digestHex,
		Size:      asset.Size,
		Channel:   ChannelUpstream,
		SourceURL: asset.BrowserDownloadURL,
	}, nil
}

func shouldProxyFallback(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) {
		return statusErr.Code >= 500
	}
	if errors.Is(err, ErrInvalidPackage) {
		return false
	}
	return true
}
