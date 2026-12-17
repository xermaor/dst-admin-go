package dstConfig

type DstConfig struct {
	Steamcmd                   string `json:"steamcmd"`
	Force_install_dir          string `json:"force_install_dir"`
	DoNotStarveServerDirectory string `json:"donot_starve_server_directory"`
	Cluster                    string `json:"cluster"`
	Backup                     string `json:"backup"`
	Mod_download_path          string `json:"mod_download_path"`
	// Arch is the canonical server launcher architecture (32 or 64).
	Arch int `json:"arch"`
	// FlPatchEnabled controls the FL performance patch on 64-bit Linux x86-64.
	FlPatchEnabled bool `json:"fl_patch_enabled"`
	// Bin is a deprecated compatibility field derived from Arch and FlPatchEnabled.
	// Legacy files may still contain 100/200; see LegacyDefaultRuntimeMode.
	Bin  int `json:"bin"`
	Beta int `json:"beta"`

	// LegacyDefaultRuntimeMode is populated when a legacy bin=100/200 file is
	// read and the world runtime modes have not been migrated yet.
	LegacyDefaultRuntimeMode string `json:"-"`
	// LegacyConfig reports whether the file predates the structured launch fields.
	LegacyConfig bool `json:"-"`

	Ugc_directory string `json:"ugc_directory"`
	// 根目录位置
	Persistent_storage_root string `json:"persistent_storage_root"`
	// 存档相对位置
	Conf_dir string `json:"conf_dir"`

	// ContainerMode 由 DST_ADMIN_CONTAINER_MODE 环境变量决定，不写入配置文件。
	// 为 true 时，前端会锁定 steamcmd/force_install_dir/cluster 等由 Docker 镜像
	// 固定路径决定的字段，改用 volume 挂载来适配不同的存档/安装路径。
	ContainerMode    bool `json:"container_mode"`
	FlPatchSupported bool `json:"fl_patch_supported"`
}

type Config interface {
	GetDstConfig(clusterName string) (DstConfig, error)
	SaveDstConfig(clusterName string, config DstConfig) error
}
