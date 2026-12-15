package handler

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/backup"
	"dst-admin-go/internal/service/game"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

type PreinstallHandler struct {
	archive       *archive.PathResolver
	backupService *backup.BackupService
	gameProcess   game.Process
}

func NewPreinstallHandler(archiveResolver *archive.PathResolver, backupService *backup.BackupService, gameProcess game.Process) *PreinstallHandler {
	return &PreinstallHandler{
		archive:       archiveResolver,
		backupService: backupService,
		gameProcess:   gameProcess,
	}
}

func (h *PreinstallHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/game/preinstall", h.UsePreinstall)
}

// UsePreinstall 使用世界模板替换当前集群存档
// @Summary 使用世界模板替换当前集群存档
// @Description 停止当前集群游戏，备份当前存档，并使用 static/preinstall 下的指定模板替换存档目录
// @Tags preinstall
// @Accept json
// @Produce json
// @Param name query string false "模板名称，对应 static/preinstall 下的目录名" default(default)
// @Success 200 {object} response.Response
// @Router /api/game/preinstall [get]
func (h *PreinstallHandler) UsePreinstall(ctx *gin.Context) {
	clusterName := context.GetClusterName(ctx)
	name := strings.TrimSpace(ctx.DefaultQuery("name", "default"))
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		response.FailWithMessage("无效的模板名称", ctx)
		return
	}

	presetPath := filepath.Join("static", "preinstall", name)
	if !fileUtils.Exists(presetPath) {
		response.FailWithMessage("模板不存在: "+presetPath, ctx)
		return
	}

	if err := h.gameProcess.StopAll(clusterName); err != nil {
		log.Println("stop game before preinstall failed:", err)
	}

	clusterPath := h.archive.ClusterPath(clusterName)
	if fileUtils.Exists(clusterPath) {
		h.backupService.CreateBackup(clusterName, "")
	}

	parentDir := filepath.Dir(clusterPath)
	fileUtils.CreateDirIfNotExists(parentDir)
	tmpParent, err := os.MkdirTemp(parentDir, ".preinstall-*")
	if err != nil {
		response.FailWithMessage("创建临时目录失败: "+err.Error(), ctx)
		return
	}
	defer os.RemoveAll(tmpParent)

	if err := fileUtils.Copy(presetPath, tmpParent); err != nil {
		response.FailWithMessage("复制模板失败: "+err.Error(), ctx)
		return
	}
	copiedPath := filepath.Join(tmpParent, filepath.Base(presetPath))
	if !fileUtils.Exists(copiedPath) {
		response.FailWithMessage("复制模板失败: 模板目录为空", ctx)
		return
	}

	if err := fileUtils.DeleteDir(clusterPath); err != nil {
		response.FailWithMessage("删除旧存档失败: "+err.Error(), ctx)
		return
	}
	if err := os.Rename(copiedPath, clusterPath); err != nil {
		response.FailWithMessage("替换模板失败: "+err.Error(), ctx)
		return
	}

	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "success",
		Data: nil,
	})
}
