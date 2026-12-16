package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config is the strongly typed panel configuration. Changes require a restart
// and are validated once at startup via Validate.
type Config struct {
	BindAddress       string `yaml:"bindAddress"`
	Port              string `yaml:"port"`
	Path              string `yaml:"path"`
	Db                string `yaml:"database"`
	DataDir           string `yaml:"dataDir"`
	SteamAPIKey       string `yaml:"steamAPIKey"`
	Flag              string `yaml:"flag"`
	WanIP             string `yaml:"wanip"`
	WhiteAdminIP      string `yaml:"whiteadminip"`
	Token             string `yaml:"token"`
	AgentToken        string `yaml:"agentToken"`
	DstVersionUrl     string `yaml:"dstVersionUrl"`
	LuaJitCatalogURL  string `yaml:"luajitCatalogUrl"`
	LuaJitReleaseDir  string `yaml:"luajitReleaseDir"`
	ModCatalogURL     string `yaml:"modCatalogUrl"`
	GitHubAccess      string `yaml:"githubAccess"` // auto|direct|proxy
	AutoUpdateModinfo struct {
		Enable              bool `yaml:"enable"`
		CheckInterval       int  `yaml:"checkInterval"`
		UpdateCheckInterval int  `yaml:"updateCheckInterval"`
	} `yaml:"autoUpdateModinfo"`
}

const (
	DefaultConfigPath       = "./config.yml"
	DefaultPort             = "8082"
	DefaultDataDir          = "./"
	DefaultDstVersionURL    = "http://ver.tugos.cn/getLocalVersion"
	DefaultGitHubAccessMode = "auto"
)

// Load reads ./config.yml, applies defaults and DST_ADMIN_* environment
// overrides, and returns the configuration. Validation errors are returned by
// Validate and surfaced by the composition root at startup.
func Load() *Config {
	c := &Config{}
	yamlFile, err := os.ReadFile(DefaultConfigPath)
	if err == nil {
		if err = yaml.Unmarshal(yamlFile, c); err != nil {
			c = &Config{}
		}
	} else if !os.IsNotExist(err) {
		c = &Config{}
	}
	if c == nil {
		c = &Config{}
	}
	c.applyDefaults()
	c.applyEnv()
	return c
}

func (c *Config) applyDefaults() {
	if c.Port == "" {
		c.Port = DefaultPort
	}
	if c.DataDir == "" {
		c.DataDir = DefaultDataDir
	}
	if c.Db == "" {
		c.Db = "dst-db"
	}
	if c.AutoUpdateModinfo.UpdateCheckInterval == 0 {
		c.AutoUpdateModinfo.UpdateCheckInterval = 10
	}
	if c.AutoUpdateModinfo.CheckInterval == 0 {
		c.AutoUpdateModinfo.CheckInterval = 5
	}
	if c.DstVersionUrl == "" {
		c.DstVersionUrl = DefaultDstVersionURL
	}
	if c.GitHubAccess == "" {
		c.GitHubAccess = DefaultGitHubAccessMode
	}
}

func (c *Config) applyEnv() {
	if v := os.Getenv("DST_ADMIN_PORT"); v != "" {
		c.Port = v
	}
	if v := os.Getenv("DST_ADMIN_BIND_ADDRESS"); v != "" {
		c.BindAddress = v
	}
	if v := os.Getenv("DST_ADMIN_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := os.Getenv("DST_ADMIN_DATABASE"); v != "" {
		c.Db = v
	}
	if v := os.Getenv("DST_ADMIN_AGENT_TOKEN"); v != "" {
		c.AgentToken = v
	}
	if v := os.Getenv("DST_ADMIN_LUAJIT_RELEASE_DIR"); v != "" {
		c.LuaJitReleaseDir = v
	}
	if v := os.Getenv("DST_ADMIN_GITHUB_ACCESS"); v != "" {
		c.GitHubAccess = strings.ToLower(strings.TrimSpace(v))
	}
	if v := os.Getenv("DST_ADMIN_WAN_IP"); v != "" {
		c.WanIP = v
	}
	if v := os.Getenv("DST_ADMIN_WHITE_ADMIN_IP"); v != "" {
		c.WhiteAdminIP = v
	}
	if v := os.Getenv("DST_ADMIN_STEAM_API_KEY"); v != "" {
		c.SteamAPIKey = v
	}
	if v := os.Getenv("DST_ADMIN_LUAJIT_CATALOG_URL"); v != "" {
		c.LuaJitCatalogURL = v
	}
	if v := os.Getenv("DST_ADMIN_MOD_CATALOG_URL"); v != "" {
		c.ModCatalogURL = v
	}
}

// Validate checks startup invariants: port range, writable data dir, valid
// GitHub access mode and HTTPS-only optional catalog URLs.
func (c *Config) Validate() error {
	port, err := strconv.Atoi(c.Port)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid port %q", c.Port)
	}
	if c.BindAddress != "" && net.ParseIP(c.BindAddress) == nil && c.BindAddress != "localhost" {
		// hostnames are allowed; reject obvious invalid characters
		if strings.ContainsAny(c.BindAddress, " \t\r\n/") {
			return fmt.Errorf("invalid bind address %q", c.BindAddress)
		}
	}
	dir := c.DataDir
	if dir == "" {
		dir = DefaultDataDir
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create data dir %q: %w", dir, err)
	}
	probe, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return fmt.Errorf("data dir %q is not writable: %w", dir, err)
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	switch strings.ToLower(c.GitHubAccess) {
	case "", "auto", "direct", "proxy":
	default:
		return fmt.Errorf("invalid githubAccess %q (want auto|direct|proxy)", c.GitHubAccess)
	}
	if c.LuaJitCatalogURL != "" && !strings.HasPrefix(strings.ToLower(c.LuaJitCatalogURL), "https://") {
		return fmt.Errorf("luajitCatalogUrl must use https")
	}
	if c.ModCatalogURL != "" && !strings.HasPrefix(strings.ToLower(c.ModCatalogURL), "https://") {
		return fmt.Errorf("modCatalogUrl must use https")
	}
	return nil
}

// GetDbPath 获取数据库文件的完整路径
func (c *Config) GetDbPath() string {
	return filepath.Join(c.DataDir, c.Db)
}

// GetLuaJitReleaseDir returns the LuaJIT package cache directory. The explicit
// environment/config override wins; otherwise it lives under the data dir.
func (c *Config) GetLuaJitReleaseDir() string {
	if c.LuaJitReleaseDir != "" {
		return c.LuaJitReleaseDir
	}
	return filepath.Join(c.DataDir, "luajit-releases")
}
