package handler

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/operation"
	"dst-admin-go/internal/service/update"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
)

type UpdateHandler struct {
	updateService update.Update
	leases        *operation.LeaseManager
	jobs          *operation.JobService
}

func NewUpdateHandler(update update.Update) *UpdateHandler {
	return &UpdateHandler{
		updateService: update,
	}
}

func (h *UpdateHandler) SetOperation(leases *operation.LeaseManager, jobs *operation.JobService) {
	h.leases = leases
	h.jobs = jobs
}

func (h *UpdateHandler) RegisterRoute(router *gin.RouterGroup) {
	router.POST("/api/game/update", h.Update)
}

// Update 生成 swagger 文档注释
// @Summary 更新游戏
// @Description 更新游戏
// @Tags update
// @Success 200 {object} response.Response
// @Router /api/game/update [post]
func (h *UpdateHandler) Update(ctx *gin.Context) {
	clusterName := context.GetClusterName(ctx)

	run := func() error {
		if h.jobs != nil {
			_, err := h.jobs.RunSync("game.update", clusterName, "game", func(update func(int, string)) (interface{}, error) {
				update(10, "开始更新游戏")
				if err := h.updateService.Update(clusterName); err != nil {
					return nil, err
				}
				update(100, "更新完成")
				return nil, nil
			})
			return err
		}
		return h.updateService.Update(clusterName)
	}

	var err error
	if h.leases != nil {
		err = h.leases.WithLease("game-update:"+clusterName, "update-handler", run)
	} else {
		err = run()
	}
	if err != nil {
		log.Println("更新游戏失败: ", err)
		response.FailWithMessage(err.Error(), ctx)
		return
	}
	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "update dst success",
		Data: nil,
	})
}
