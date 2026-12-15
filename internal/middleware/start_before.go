package middleware

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/levelConfig"
	"log"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

func StartBeforeMiddleware(archive *archive.PathResolver, levelConfigUtils *levelConfig.LevelConfigUtils) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		makeRunVersion(ctx, archive, levelConfigUtils)
		customcommandsFile(ctx, archive, levelConfigUtils)
	}
}

func customcommandsFile(ctx *gin.Context, archive *archive.PathResolver, levelConfigUtils *levelConfig.LevelConfigUtils) {
	clusterName := context.GetClusterName(ctx)
	config, err := levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil || config == nil {
		log.Println("读取世界配置失败:", err)
		return
	}
	customcommands, err := fileUtils.ReadFile("./static/customcommands.lua")
	if err != nil {
		log.Println("读取 customcommands.lua 失败:", err)
		return
	}
	for _, item := range config.LevelList {
		levelName := item.File
		levelPath := archive.LevelPath(clusterName, levelName)
		path := filepath.Join(levelPath, "customcommands.lua")
		if err := fileUtils.CreateFileIfNotExists(path); err != nil {
			log.Println("创建 customcommands.lua 失败:", err)
			continue
		}
		if err := fileUtils.WriterTXT(path, customcommands); err != nil {
			log.Println("写入 customcommands.lua 失败:", err)
		}
	}
}

func makeRunVersion(ctx *gin.Context, archive *archive.PathResolver, levelConfigUtils *levelConfig.LevelConfigUtils) {
	clusterName := context.GetClusterName(ctx)
	version, _ := archive.GetLocalDstVersion(clusterName)
	urlPath := ctx.Request.URL.Path
	config, err := levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil || config == nil {
		log.Println("读取世界配置失败:", err)
		return
	}
	if strings.Contains(urlPath, "all") {
		for i := range config.LevelList {
			config.LevelList[i].RunVersion = version
			config.LevelList[i].Version = version
		}
	} else {
		levelName := ctx.Query("levelName")
		for i := range config.LevelList {
			if config.LevelList[i].File == levelName {
				config.LevelList[i].RunVersion = version
				config.LevelList[i].Version = version
			}
		}
	}
	if err := levelConfigUtils.SaveLevelConfig(clusterName, config); err != nil {
		log.Println(err)
	}
}
