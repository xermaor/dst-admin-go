package handler

import (
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/statistics"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
)

type StatisticsHandler struct {
	service *statistics.Service
}

func NewStatisticsHandler(service *statistics.Service) *StatisticsHandler {
	return &StatisticsHandler{service: service}
}

func (s *StatisticsHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/statistics/active/user", s.CountActiveUser)
	router.GET("/api/statistics/top/death", s.TopDeaths)
	router.GET("/api/statistics/top/login", s.TopUserLoginimes)
	router.GET("/api/statistics/top/active", s.TopUserActiveTimes)
	router.GET("/api/statistics/rate/role", s.CountRoleRate)
	router.GET("/api/statistics/regenerate", s.LastThNRegenerate)
}

func parseStatDate(ctx *gin.Context, key string) (time.Time, error) {
	raw := ctx.Query(key)
	if raw == "" {
		return time.Time{}, nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed, nil
	}
	if parsed, err := time.Parse("2006-01-02T15:04:05.000Z", raw); err == nil {
		return parsed, nil
	}
	return time.Time{}, errors.New(key + " 时间格式无效")
}

func parseStatLimit(ctx *gin.Context) (int, error) {
	raw := ctx.Query("N")
	if raw == "" {
		return 0, nil
	}
	return strconv.Atoi(raw)
}

func (s *StatisticsHandler) fail(ctx *gin.Context, message string, err error) {
	message += ": " + err.Error()
	ctx.JSON(http.StatusInternalServerError, response.Response{Code: 500, Msg: message})
}

func (s *StatisticsHandler) CountActiveUser(ctx *gin.Context) {
	start, err := parseStatDate(ctx, "startDate")
	if err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error()})
		return
	}
	end, err := parseStatDate(ctx, "endDate")
	if err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error()})
		return
	}
	axis, err := s.service.CountActiveUser(ctx.Query("unit"), start, end)
	if err != nil {
		if errors.Is(err, statistics.ErrInvalidUnit) {
			ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error()})
			return
		}
		s.fail(ctx, "查询统计失败", err)
		return
	}
	response.OkWithData(axis, ctx)
}

func (s *StatisticsHandler) TopUserActiveTimes(ctx *gin.Context) {
	s.top(ctx, s.service.TopUserActiveTimes)
}

func (s *StatisticsHandler) TopUserLoginimes(ctx *gin.Context) {
	s.top(ctx, s.service.TopUserLoginTimes)
}

func (s *StatisticsHandler) TopDeaths(ctx *gin.Context) {
	s.top(ctx, s.service.TopDeaths)
}

func (s *StatisticsHandler) top(ctx *gin.Context, query func(time.Time, time.Time, int) ([]statistics.TopStatistics, error)) {
	start, err := parseStatDate(ctx, "startDate")
	if err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error()})
		return
	}
	end, err := parseStatDate(ctx, "endDate")
	if err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error()})
		return
	}
	limit, err := parseStatLimit(ctx)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "N 必须为整数"})
		return
	}
	data, err := query(start, end, limit)
	if err != nil {
		s.fail(ctx, "查询统计失败", err)
		return
	}
	response.OkWithData(data, ctx)
}

func (s *StatisticsHandler) CountRoleRate(ctx *gin.Context) {
	start, err := parseStatDate(ctx, "startDate")
	if err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error()})
		return
	}
	end, err := parseStatDate(ctx, "endDate")
	if err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error()})
		return
	}
	data, err := s.service.CountRoleRate(start, end)
	if err != nil {
		s.fail(ctx, "查询统计失败", err)
		return
	}
	response.OkWithData(data, ctx)
}

func (s *StatisticsHandler) LastThNRegenerate(ctx *gin.Context) {
	limit, err := parseStatLimit(ctx)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "N 必须为整数"})
		return
	}
	data, err := s.service.LastRegenerate(limit)
	if err != nil {
		s.fail(ctx, "查询统计失败", err)
		return
	}
	response.OkWithData(data, ctx)
}
