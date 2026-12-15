package config

import (
	"log"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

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
	ModCatalogURL     string `yaml:"modCatalogUrl"`
	AutoUpdateModinfo struct {
		Enable              bool `yaml:"enable"`
		CheckInterval       int  `yaml:"checkInterval"`
		UpdateCheckInterval int  `yaml:"updateCheckInterval"`
	} `yaml:"autoUpdateModinfo"`
}

const (
	DefaultConfigPath = "./config.yml"
	DefaultPort       = "8082"
	DefaultDataDir    = "./"
)

func Load() *Config {
	c := &Config{}
	yamlFile, err := os.ReadFile(DefaultConfigPath)
	if err != nil {
		log.Printf("读取配置文件 %s 失败: %v", DefaultConfigPath, err)
	} else if err = yaml.Unmarshal(yamlFile, c); err != nil {
		log.Printf("解析配置文件 %s 失败: %v", DefaultConfigPath, err)
		c = &Config{}
	}
	if c == nil {
		c = &Config{}
	}
	if c.Port == "" {
		c.Port = DefaultPort
	}
	if c.DataDir == "" {
		c.DataDir = DefaultDataDir
	}
	if c.AutoUpdateModinfo.UpdateCheckInterval == 0 {
		c.AutoUpdateModinfo.UpdateCheckInterval = 10
	}
	if c.AutoUpdateModinfo.CheckInterval == 0 {
		c.AutoUpdateModinfo.CheckInterval = 5
	}
	if c.DstVersionUrl == "" {
		c.DstVersionUrl = "http://ver.tugos.cn/getLocalVersion"
	}
	return c
}

// GetDbPath 获取数据库文件的完整路径
func (c *Config) GetDbPath() string {
	return filepath.Join(c.DataDir, c.Db)
}
