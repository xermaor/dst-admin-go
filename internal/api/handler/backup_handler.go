package handler

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/backup"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type BackupHandler struct {
	backupService *backup.BackupService
}

func NewBackupHandler(backupService *backup.BackupService) *BackupHandler {
	return &BackupHandler{
		backupService: backupService,
	}
}

func (h *BackupHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/game/backup", h.GetBackupList)
	router.POST("/api/game/backup", h.CreateBackup)
	router.DELETE("/api/game/backup", h.DeleteBackup)
	router.PUT("/api/game/backup", h.RenameBackup)
	router.GET("/api/game/backup/download", h.DownloadBackup)
	router.POST("/api/game/backup/upload", h.UploadBackup)
	router.POST("/api/game/backup/restore", h.RestoreBackup)
	router.POST("/backup/restore", h.RestoreBackup)
	router.POST("/api/game/backup/snapshot/setting", h.SaveBackupSnapshotsSetting)
	router.GET("/api/game/backup/snapshot/setting", h.GetBackupSnapshotsSetting)
	router.GET("/api/game/backup/snapshot/list", h.BackupSnapshotsList)
}

// DeleteBackup 删除备份
// @Summary 删除备份
// @Description 删除指定的备份文件
// @Tags backup
// @Accept json
// @Produce json
// @Param fileNames body []string true "要删除的文件名列表"
// @Success 200 {object} response.Response
// @Router /api/game/backup [delete]
func (h *BackupHandler) DeleteBackup(ctx *gin.Context) {
	var body struct {
		FileNames []string `json:"fileNames"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "参数解析失败: " + err.Error()})
		return
	}
	if err := h.backupService.DeleteBackup(context.GetClusterName(ctx), body.FileNames); err != nil {
		response.FailWithMessage("删除备份失败: "+err.Error(), ctx)
		return
	}
	response.OkWithMessage("delete backups success", ctx)
}

// DownloadBackup 下载备份
// @Summary 下载备份
// @Description 下载指定的备份文件
// @Tags backup
// @Accept json
// @Produce json
// @Param backupName query string true "备份文件名"
// @Success 200 {object} response.Response
// @Router /api/game/backup/download [get]
func (h *BackupHandler) DownloadBackup(ctx *gin.Context) {
	h.backupService.DownloadBackup(ctx)
}

// GetBackupList 获取备份列表
// @Summary 获取备份列表
// @Description 获取当前集群的所有备份文件列表
// @Tags backup
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/game/backup [get]
func (h *BackupHandler) GetBackupList(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	clusterName := context.GetClusterName(ctx)
	list, err := h.backupService.GetBackupList(clusterName)
	if err != nil {
		response.FailWithMessage("获取备份列表失败: "+err.Error(), ctx)
		return
	}
	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "get backup list success",
		Data: list,
	})
}

// RenameBackup 重命名备份
// @Summary 重命名备份
// @Description 重命名指定的备份文件
// @Tags backup
// @Accept json
// @Produce json
// @Param request body object true "请求体" schema-example({"fileName": "old_name", "newName": "new_name"})
// @Success 200 {object} response.Response
// @Router /api/game/backup [put]
func (h *BackupHandler) RenameBackup(ctx *gin.Context) {
	var body struct {
		FileName string `json:"fileName"`
		NewName  string `json:"newName"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "参数解析失败: " + err.Error()})
		return
	}
	if err := h.backupService.RenameBackup(context.GetClusterName(ctx), body.FileName, body.NewName); err != nil {
		response.FailWithMessage("重命名备份失败: "+err.Error(), ctx)
		return
	}
	response.OkWithMessage("rename backup success", ctx)
}

// RestoreBackup 恢复备份
// @Summary 恢复备份
// @Description 从备份文件恢复游戏存档
// @Tags backup
// @Accept json
// @Produce json
// @Param backupName query string true "备份文件名"
// @Success 200 {object} response.Response
// @Router /api/game/backup/restore [post]
func (h *BackupHandler) RestoreBackup(ctx *gin.Context) {
	backupName := ctx.Query("backupName")
	if err := h.backupService.RestoreBackup(context.GetClusterName(ctx), backupName); err != nil {
		response.FailWithMessage("恢复备份失败: "+err.Error(), ctx)
		return
	}
	response.OkWithMessage("restore backup success", ctx)
}

// UploadBackup 上传备份
// @Summary 上传备份
// @Description 上传新的备份文件
// @Tags backup
// @Accept multipart/form-data
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/game/backup/upload [post]
func (h *BackupHandler) UploadBackup(ctx *gin.Context) {
	if !h.backupService.UploadBackup(ctx) {
		return
	}
	response.OkWithMessage("upload backup success", ctx)
}

// CreateBackup 创建备份
// @Summary 创建备份
// @Description 创建新的游戏存档备份
// @Tags backup
// @Accept json
// @Produce json
// @Param backupName query string false "备份名称"
// @Success 200 {object} response.Response
// @Router /api/game/backup [post]
func (h *BackupHandler) CreateBackup(ctx *gin.Context) {
	var body struct {
		BackupName string `json:"backupName"`
	}
	if err := ctx.ShouldBind(&body); err != nil {
		body.BackupName = ""
	}
	clusterName := context.GetClusterName(ctx)
	if err := h.backupService.CreateBackup(clusterName, body.BackupName); err != nil {
		response.FailWithMessage("创建备份失败: "+err.Error(), ctx)
		return
	}
	response.OkWithMessage("create backup success", ctx)
}

// SaveBackupSnapshotsSetting 保存快照设置
// @Summary 保存快照设置
// @Description 保存自动快照备份的设置
// @Tags backup
// @Accept json
// @Produce json
// @Param setting body model.BackupSnapshot true "快照设置"
// @Success 200 {object} response.Response
// @Router /api/game/backup/snapshot/setting [post]
func (h *BackupHandler) SaveBackupSnapshotsSetting(ctx *gin.Context) {
	var backupSnapshot model.BackupSnapshot
	if err := ctx.ShouldBind(&backupSnapshot); err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "参数错误: " + err.Error()})
		return
	}
	saved, err := h.backupService.SaveSnapshotSetting(backupSnapshot)
	if err != nil {
		response.FailWithMessage("保存快照设置失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(saved, ctx)
}

// GetBackupSnapshotsSetting 获取快照设置
// @Summary 获取快照设置
// @Description 获取自动快照备份的设置
// @Tags backup
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/game/backup/snapshot/setting [get]
func (h *BackupHandler) GetBackupSnapshotsSetting(ctx *gin.Context) {
	setting, err := h.backupService.GetSnapshotSetting()
	if err != nil {
		response.FailWithMessage("获取快照设置失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(setting, ctx)
}

// BackupSnapshotsList 获取快照列表
// @Summary 获取快照列表
// @Description 获取当前集群的所有快照备份列表
// @Tags backup
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/game/backup/snapshot/list [get]
func (h *BackupHandler) BackupSnapshotsList(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	clusterName := context.GetClusterName(ctx)

	backupList, err := h.backupService.GetBackupList(clusterName)
	if err != nil {
		response.FailWithMessage("获取快照列表失败: "+err.Error(), ctx)
		return
	}
	snapshotBackupList := make([]backup.BackupInfo, 0)
	for i := range backupList {
		name := backupList[i].FileName
		if strings.HasPrefix(name, "(snapshot)") && strings.Contains(name, clusterName) {
			snapshotBackupList = append(snapshotBackupList, backupList[i])
		}
	}
	response.OkWithData(snapshotBackupList, ctx)
}
