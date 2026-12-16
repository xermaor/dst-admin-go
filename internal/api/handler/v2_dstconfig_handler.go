package handler

import (
	"strings"

	pkgcontext "dst-admin-go/internal/pkg/context"
	pkgvalidate "dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/platform/audit"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/dstConfig"

	"github.com/gin-gonic/gin"
)

// V2DstConfigHandler exposes the v2 DST global configuration endpoints.
type V2DstConfigHandler struct {
	dstCfg dstConfig.Config
	audits *audit.Service
}

// NewV2DstConfigHandler constructs a V2DstConfigHandler.
func NewV2DstConfigHandler(dstCfg dstConfig.Config, audits *audit.Service) *V2DstConfigHandler {
	return &V2DstConfigHandler{dstCfg: dstCfg, audits: audits}
}

// RegisterProtected mounts authenticated DST configuration routes.
func (h *V2DstConfigHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/dst-config", h.Get)
	p.PUT("/dst-config", h.Update)
}

func (h *V2DstConfigHandler) available(c *gin.Context) bool {
	if h == nil || h.dstCfg == nil {
		response.Fail(c, apperrors.Internal("DST 配置服务未初始化", nil))
		return false
	}
	return true
}

// v2DstConfigDTO is the camelCase v2 representation of the DST configuration.
type v2DstConfigDTO struct {
	Steamcmd                   string `json:"steamcmd"`
	ForceInstallDir            string `json:"forceInstallDir"`
	DoNotStarveServerDirectory string `json:"doNotStarveServerDirectory"`
	Cluster                    string `json:"cluster"`
	Backup                     string `json:"backup"`
	ModDownloadPath            string `json:"modDownloadPath"`
	Bin                        int    `json:"bin"`
	Beta                       int    `json:"beta"`
	UgcDirectory               string `json:"ugcDirectory"`
	PersistentStorageRoot      string `json:"persistentStorageRoot"`
	ConfDir                    string `json:"confDir"`
	ContainerMode              bool   `json:"containerMode"`
	FlPatchSupported           bool   `json:"flPatchSupported"`
}

func v2DstConfigDTOOf(cfg dstConfig.DstConfig) v2DstConfigDTO {
	return v2DstConfigDTO{
		Steamcmd:                   cfg.Steamcmd,
		ForceInstallDir:            cfg.Force_install_dir,
		DoNotStarveServerDirectory: cfg.DoNotStarveServerDirectory,
		Cluster:                    cfg.Cluster,
		Backup:                     cfg.Backup,
		ModDownloadPath:            cfg.Mod_download_path,
		Bin:                        cfg.Bin,
		Beta:                       cfg.Beta,
		UgcDirectory:               cfg.Ugc_directory,
		PersistentStorageRoot:      cfg.Persistent_storage_root,
		ConfDir:                    cfg.Conf_dir,
		ContainerMode:              cfg.ContainerMode,
		FlPatchSupported:           cfg.FlPatchSupported,
	}
}

// v2DstConfigUpdate uses pointers so omitted fields keep their stored values.
type v2DstConfigUpdate struct {
	Steamcmd                   *string `json:"steamcmd"`
	ForceInstallDir            *string `json:"forceInstallDir"`
	DoNotStarveServerDirectory *string `json:"doNotStarveServerDirectory"`
	Cluster                    *string `json:"cluster"`
	Backup                     *string `json:"backup"`
	ModDownloadPath            *string `json:"modDownloadPath"`
	Bin                        *int    `json:"bin"`
	Beta                       *int    `json:"beta"`
	UgcDirectory               *string `json:"ugcDirectory"`
	PersistentStorageRoot      *string `json:"persistentStorageRoot"`
	ConfDir                    *string `json:"confDir"`
}

func (u *v2DstConfigUpdate) validate() error {
	for name, value := range map[string]*string{
		"steamcmd":                   u.Steamcmd,
		"forceInstallDir":            u.ForceInstallDir,
		"doNotStarveServerDirectory": u.DoNotStarveServerDirectory,
		"backup":                     u.Backup,
		"modDownloadPath":            u.ModDownloadPath,
		"ugcDirectory":               u.UgcDirectory,
		"persistentStorageRoot":      u.PersistentStorageRoot,
		"confDir":                    u.ConfDir,
	} {
		if value != nil && strings.ContainsAny(*value, "\r\n") {
			return apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, name+" 不能包含换行符")
		}
	}
	if u.Cluster != nil && *u.Cluster != "" && !pkgvalidate.SafeName(*u.Cluster) {
		return apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "集群名称无效")
	}
	if u.Bin != nil {
		switch *u.Bin {
		case 32, 64, 100, 164, 200:
		default:
			return apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "bin 必须为 32、64、100、164 或 200")
		}
	}
	if u.Beta != nil && *u.Beta != 0 && *u.Beta != 1 {
		return apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "beta 必须为 0 或 1")
	}
	return nil
}

func (u *v2DstConfigUpdate) applyTo(cfg *dstConfig.DstConfig) {
	if u.Steamcmd != nil {
		cfg.Steamcmd = *u.Steamcmd
	}
	if u.ForceInstallDir != nil {
		cfg.Force_install_dir = *u.ForceInstallDir
	}
	if u.DoNotStarveServerDirectory != nil {
		cfg.DoNotStarveServerDirectory = *u.DoNotStarveServerDirectory
	}
	if u.Cluster != nil {
		cfg.Cluster = *u.Cluster
	}
	if u.Backup != nil {
		cfg.Backup = *u.Backup
	}
	if u.ModDownloadPath != nil {
		cfg.Mod_download_path = *u.ModDownloadPath
	}
	if u.Bin != nil {
		cfg.Bin = *u.Bin
	}
	if u.Beta != nil {
		cfg.Beta = *u.Beta
	}
	if u.UgcDirectory != nil {
		cfg.Ugc_directory = *u.UgcDirectory
	}
	if u.PersistentStorageRoot != nil {
		cfg.Persistent_storage_root = *u.PersistentStorageRoot
	}
	if u.ConfDir != nil {
		cfg.Conf_dir = *u.ConfDir
	}
}

// Get returns the effective DST configuration.
func (h *V2DstConfigHandler) Get(c *gin.Context) {
	if !h.available(c) {
		return
	}
	cfg, err := h.dstCfg.GetDstConfig("")
	if err != nil {
		response.Fail(c, apperrors.Internal("获取 DST 配置失败", err))
		return
	}
	response.OK(c, v2DstConfigDTOOf(cfg))
}

// Update partially updates the DST configuration. containerMode and
// flPatchSupported are derived read-only fields and any supplied values are
// ignored.
func (h *V2DstConfigHandler) Update(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var update v2DstConfigUpdate
	if err := c.ShouldBindJSON(&update); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	if err := update.validate(); err != nil {
		response.Fail(c, err)
		return
	}
	current, err := h.dstCfg.GetDstConfig("")
	if err != nil {
		v2Audit(h.audits, c, pkgcontext.GetClusterName(c), "dst_config.update", "dst-config", "", err)
		response.Fail(c, apperrors.Internal("获取 DST 配置失败", err))
		return
	}
	update.applyTo(&current)
	err = h.dstCfg.SaveDstConfig("", current)
	clusterName := strings.TrimSpace(current.Cluster)
	if clusterName == "" {
		clusterName = strings.TrimSpace(pkgcontext.GetClusterName(c))
	}
	v2Audit(h.audits, c, clusterName, "dst_config.update", "dst-config", "", err)
	if err != nil {
		response.Fail(c, apperrors.Internal("保存 DST 配置失败", err))
		return
	}
	updated, err := h.dstCfg.GetDstConfig("")
	if err != nil {
		response.Fail(c, apperrors.Internal("获取 DST 配置失败", err))
		return
	}
	response.OK(c, v2DstConfigDTOOf(updated))
}
