package handler

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstMap"
	"dst-admin-go/internal/service/operation"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type DstMapHandler struct {
	generator       *dstMap.DSTMapGenerator
	archiveResolver *archive.PathResolver
	jobs            *operation.JobService
}

func NewDstMapHandler(archiveResolver *archive.PathResolver, generator *dstMap.DSTMapGenerator) *DstMapHandler {
	return &DstMapHandler{
		archiveResolver: archiveResolver,
		generator:       generator,
	}
}

func (d *DstMapHandler) SetJobService(jobs *operation.JobService) {
	d.jobs = jobs
}

func (d *DstMapHandler) RegisterRoute(router *gin.RouterGroup) {
	router.POST("/api/dst/map/gen", d.GenDstMap)
	router.POST("/api/dst/map/render", d.RenderDstMapAsync)
	router.GET("/api/dst/map/image", d.GetDstMapImage)
	router.GET("/api/dst/map/has/walrusHut/plains", d.HasWalrusHutPlains)
	router.GET("/api/dst/map/session/file", d.GetSessionFile)
	router.GET("/api/dst/map/player/session/file", d.GetPlayerSessionFile)
}

func (d *DstMapHandler) mapPaths(clusterName, levelName string) (sessionPath, outputImage string) {
	clusterPath := d.archiveResolver.ClusterPath(clusterName)
	return filepath.Join(clusterPath, levelName, "save", "session"),
		filepath.Join(clusterPath, "dst_map_"+levelName+".jpg")
}

func (d *DstMapHandler) generateIfNeeded(clusterName, levelName string) (string, error) {
	sessionPath, outputImage := d.mapPaths(clusterName, levelName)
	filePath, err := findLatestMetaFile(sessionPath)
	if err != nil {
		return "", err
	}
	if outInfo, err := os.Stat(outputImage); err == nil && !outInfo.IsDir() {
		if saveInfo, err := os.Stat(filePath); err == nil && !saveInfo.ModTime().After(outInfo.ModTime()) {
			return outputImage, nil
		}
	}
	height, width, err := dstMap.ExtractDimensions(filePath)
	if err != nil {
		return "", err
	}
	if err := d.generator.GenerateMap(filePath, outputImage, height, width); err != nil {
		return "", err
	}
	return outputImage, nil
}

// GenDstMap 生成地图
// @Summary 生成地图
// @Description 根据最新存档生成世界地图 PNG（缓存于存档更新前）
// @Tags dstMap
// @Param levelName query string true "levelName"
// @Success 200 {object} response.Response
// @Failure 400 {object} response.Response
// @Router /api/dst/map/gen [post]
func (d *DstMapHandler) GenDstMap(ctx *gin.Context) {
	levelName := ctx.Query("levelName")
	if !validateLevelName(ctx, levelName) {
		return
	}
	clusterName := context.GetClusterName(ctx)
	if _, err := d.generateIfNeeded(clusterName, levelName); err != nil {
		response.FailWithMessage("生成地图失败: "+err.Error(), ctx)
		return
	}
	response.OkWithMessage("success", ctx)
}

// RenderDstMapAsync 异步生成地图任务
// @Summary 异步生成地图
// @Description 创建后台地图渲染任务，可通过 /api/operations/jobs/{id} 查询进度
// @Tags dstMap
// @Accept json
// @Produce json
// @Param levelName query string true "levelName"
// @Success 200 {object} response.Response{data=model.OperationJob}
// @Router /api/dst/map/render [post]
func (d *DstMapHandler) RenderDstMapAsync(ctx *gin.Context) {
	levelName := ctx.Query("levelName")
	if !validateLevelName(ctx, levelName) {
		return
	}
	clusterName := context.GetClusterName(ctx)
	if d.jobs == nil {
		if _, err := d.generateIfNeeded(clusterName, levelName); err != nil {
			response.FailWithMessage("生成地图失败: "+err.Error(), ctx)
			return
		}
		response.OkWithMessage("success", ctx)
		return
	}
	job, err := d.jobs.Create("map.render", clusterName, levelName)
	if err != nil {
		response.FailWithMessage("创建渲染任务失败: "+err.Error(), ctx)
		return
	}
	_ = d.jobs.Start(job.ID)
	go func(jobID uint, cluster, level string) {
		_ = d.jobs.Update(jobID, 20, "读取存档")
		output, err := d.generateIfNeeded(cluster, level)
		if err != nil {
			_ = d.jobs.Fail(jobID, err)
			return
		}
		_ = d.jobs.Succeed(jobID, map[string]string{"image": output})
	}(job.ID, clusterName, levelName)
	refreshed, err := d.jobs.Get(job.ID)
	if err == nil {
		job = refreshed
	}
	response.OkWithData(job, ctx)
}

// GetDstMapImage 获取地图图片
// @Summary 获取地图图片
// @Description 获取地图图片，缓存过期或不存在时自动生成
// @Tags dstMap
// @Param levelName query string true "levelName"
// @Success 200 {file} file "PNG 图片"
// @Router /api/dst/map/image [get]
func (d *DstMapHandler) GetDstMapImage(ctx *gin.Context) {
	levelName := ctx.Query("levelName")
	if !validateLevelName(ctx, levelName) {
		return
	}
	clusterName := context.GetClusterName(ctx)
	outputImage, err := d.generateIfNeeded(clusterName, levelName)
	if err != nil {
		response.FailWithMessage("获取地图失败: "+err.Error(), ctx)
		return
	}
	ctx.Header("Content-Type", "image/png")
	ctx.File(outputImage)
}

// HasWalrusHutPlains 检测地图中是否有 walrusHutPlains
// @Summary 检测地图中是否有walrusHutPlains
// @Description 检测地图中是否有walrusHutPlains
// @Tags dstMap
// @Param levelName query string true "levelName"
// @Success 200 {object} response.Response
// @Failure 400 {object} response.Response
// @Router /api/dst/map/has/walrusHut/plains [get]
func (d *DstMapHandler) HasWalrusHutPlains(ctx *gin.Context) {
	levelName := ctx.Query("levelName")
	if !validateLevelName(ctx, levelName) {
		return
	}
	clusterName := context.GetClusterName(ctx)
	sessionPath, _ := d.mapPaths(clusterName, levelName)
	filePath, err := findLatestMetaFile(sessionPath)
	if err != nil {
		response.FailWithMessage("读取存档失败: "+err.Error(), ctx)
		return
	}
	file, err := fileUtils.ReadFile(filePath)
	if err != nil {
		response.FailWithMessage("读取存档失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(strings.Contains(file, "WalrusHut_Plains"), ctx)
}

// GetSessionFile 获取存档文件
// @Summary 获取存档文件
// @Description 获取最新存档文件内容
// @Tags dstMap
// @Param levelName query string true "levelName"
// @Success 200 {object} response.Response
// @Failure 400 {object} response.Response
// @Router /api/dst/map/session/file [get]
func (d *DstMapHandler) GetSessionFile(ctx *gin.Context) {
	levelName := ctx.Query("levelName")
	if !validateLevelName(ctx, levelName) {
		return
	}
	clusterName := context.GetClusterName(ctx)
	sessionPath, _ := d.mapPaths(clusterName, levelName)
	filePath, err := findLatestMetaFile(sessionPath)
	if err != nil {
		response.FailWithMessage("读取存档失败: "+err.Error(), ctx)
		return
	}
	file, err := fileUtils.ReadFile(filePath)
	if err != nil {
		response.FailWithMessage("读取存档失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(file, ctx)
}

// GetPlayerSessionFile 获取玩家存档文件
// @Summary 获取玩家存档文件
// @Description 获取指定玩家最新存档文件内容
// @Tags dstMap
// @Param levelName query string true "levelName"
// @Param kuId query string true "kuId"
// @Success 200 {object} response.Response
// @Failure 400 {object} response.Response
// @Router /api/dst/map/player/session/file [get]
func (d *DstMapHandler) GetPlayerSessionFile(ctx *gin.Context) {
	clusterName := context.GetClusterName(ctx)
	levelName := ctx.Query("levelName")
	if !validateLevelName(ctx, levelName) {
		return
	}
	kuId := ctx.Query("kuId")
	if kuId == "" {
		response.FailWithCode(http.StatusBadRequest, "kuId 参数不能为空", ctx)
		return
	}
	if !validate.KuID(kuId) {
		response.FailWithCode(http.StatusBadRequest, "kuId 参数无效", ctx)
		return
	}
	baseSessionFile, _ := d.mapPaths(clusterName, levelName)
	latestMetaFile, err := findLatestMetaFile(baseSessionFile)
	if err != nil {
		response.FailWithMessage("读取存档失败: "+err.Error(), ctx)
		return
	}
	sessionID := extractSessionID(latestMetaFile)
	if sessionID == "" {
		response.FailWithCode(http.StatusBadRequest, "无法解析 session ID", ctx)
		return
	}
	sessionPath := filepath.Join(baseSessionFile, sessionID, kuId+"_")
	filePath, err := findLatestPlayerFile(sessionPath)
	if err != nil {
		response.FailWithMessage("读取玩家存档失败: "+err.Error(), ctx)
		return
	}
	file, err := fileUtils.ReadFile(filePath)
	if err != nil {
		response.FailWithMessage("读取玩家存档失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(file, ctx)
}

func findLatestPlayerFile(directory string) (string, error) {
	if _, err := os.Stat(directory); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("目录不存在：%s", directory)
		}
		return "", err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", fmt.Errorf("读取目录失败：%s", err)
	}
	var latestFile string
	var latestTime time.Time
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(latestTime) {
			latestFile = filepath.Join(directory, entry.Name())
			latestTime = info.ModTime()
		}
	}
	if latestFile == "" {
		return "", fmt.Errorf("未找到文件")
	}
	return latestFile, nil
}

const sessionPrefix = "/save/session/"

func extractSessionID(p string) string {
	i := strings.Index(p, sessionPrefix)
	if i < 0 {
		return ""
	}
	rest := p[i+len(sessionPrefix):]
	if j := strings.Index(rest, "/"); j != -1 {
		return rest[:j]
	}
	return rest
}

func findLatestMetaFile(directory string) (string, error) {
	if _, err := os.Stat(directory); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("目录不存在：%s", directory)
		}
		return "", err
	}
	subdirs, err := os.ReadDir(directory)
	if err != nil {
		return "", fmt.Errorf("读取目录失败：%s", err)
	}
	var latestMetaFile string
	var latestMetaFileTime time.Time
	for _, subdir := range subdirs {
		if !subdir.IsDir() {
			continue
		}
		subdirPath := filepath.Join(directory, subdir.Name())
		files, err := os.ReadDir(subdirPath)
		if err != nil {
			continue
		}
		for _, file := range files {
			if file.IsDir() || filepath.Ext(file.Name()) == ".meta" {
				continue
			}
			info, err := file.Info()
			if err != nil {
				continue
			}
			if info.ModTime().After(latestMetaFileTime) {
				latestMetaFile = filepath.Join(subdirPath, file.Name())
				latestMetaFileTime = info.ModTime()
			}
		}
	}
	if latestMetaFile == "" {
		return "", fmt.Errorf("未找到文件")
	}
	return latestMetaFile, nil
}
