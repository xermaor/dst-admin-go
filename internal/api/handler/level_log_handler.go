package handler

import (
	"bufio"
	"bytes"
	"context"
	"dst-admin-go/internal/config"
	clusterContext "dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/archive"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type LevelLogHandler struct {
	archive *archive.PathResolver
	cfg     *config.Config
	reader  *FileLogReader
}

func NewLevelLogHandler(archive *archive.PathResolver, cfg *config.Config) *LevelLogHandler {
	return &LevelLogHandler{
		archive: archive,
		cfg:     cfg,
		reader:  NewFileLogReader(),
	}
}
func (h *LevelLogHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/game/log/stream", h.Stream)
	router.GET("/api/game/level/server/log", h.GetServerLog)
	router.GET("/api/game/level/server/download", h.DownloadServerLog)
	router.GET("/api/game/dst-admin-go/log", h.GetPanelLog)
	router.GET("/api/game/dst-admin-go/log/download", h.DownloadPanelLog)
}

func (h *LevelLogHandler) panelLogPath() string {
	if fileUtils.Exists("dst-admin-go.log") {
		return "dst-admin-go.log"
	}
	if h.cfg != nil && h.cfg.DataDir != "" {
		candidate := filepath.Join(h.cfg.DataDir, "dst-admin-go.log")
		if fileUtils.Exists(candidate) {
			return candidate
		}
	}
	return "dst-admin-go.log"
}

// GetPanelLog 获取面板运行日志
// @Summary 获取面板运行日志
// @Description 反向读取面板日志文件 dst-admin-go.log 的最近若干行（最新在前）
// @Tags log
// @Produce json
// @Param lines query int false "返回日志行数，默认 100"
// @Success 200 {object} response.Response{data=[]string}
// @Router /api/game/dst-admin-go/log [get]
func (h *LevelLogHandler) GetPanelLog(ctx *gin.Context) {
	lineCount := 100
	if raw := ctx.DefaultQuery("lines", "100"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "lines 必须为正整数"})
			return
		}
		lineCount = n
	}
	if lineCount > 5000 {
		lineCount = 5000
	}

	path := h.panelLogPath()
	if !fileUtils.Exists(path) {
		response.OkWithData([]string{}, ctx)
		return
	}
	lines, err := fileUtils.ReverseRead(path, uint(lineCount))
	if err != nil {
		response.FailWithMessage("读取面板日志失败: "+err.Error(), ctx)
		return
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	if lines == nil {
		lines = []string{}
	}
	response.OkWithData(lines, ctx)
}

// DownloadPanelLog 下载面板运行日志
// @Summary 下载面板运行日志
// @Description 下载完整的面板日志文件 dst-admin-go.log
// @Tags log
// @Produce application/octet-stream
// @Success 200 {file} file "面板日志文件"
// @Router /api/game/dst-admin-go/log/download [get]
func (h *LevelLogHandler) DownloadPanelLog(ctx *gin.Context) {
	path := h.panelLogPath()
	if !fileUtils.Exists(path) {
		ctx.JSON(http.StatusNotFound, response.Response{Code: http.StatusNotFound, Msg: "面板日志文件不存在: " + path})
		return
	}
	ctx.Header("Content-Type", "application/octet-stream")
	ctx.Header("Content-Disposition", "attachment; filename=dst-admin-go.log")
	ctx.File(path)
}

// Stream 服务器日志流
// @Summary 服务器日志流
// @Description 获取指定世界的实时日志流 (SSE)
// @Tags log
// @Accept text/event-stream
// @Produce text/event-stream
// @Param clusterName query string false "集群名称"
// @Param levelName query string true "世界名称"
// @Success 200 {string} string "SSE 格式的日志流"
// @Router /api/game/log/stream [get]
func (h *LevelLogHandler) Stream(c *gin.Context) {
	clusterName := clusterContext.GetClusterName(c)
	levelName := c.Query("levelName")
	if !validateLevelName(c, levelName) {
		return
	}
	if clusterName == "" || levelName == "" {
		c.JSON(400, gin.H{"error": "cluster and level required"})
		return
	}

	w := c.Writer
	flusher, ok := w.(http.Flusher)
	if !ok {
		c.JSON(500, gin.H{"error": "streaming unsupported"})
		return
	}

	// SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // nginx

	ctx := c.Request.Context()

	// 1️⃣ snapshot
	serverLogPath := h.archive.ServerLogPath(clusterName, levelName)
	lines, err := h.reader.Snapshot(serverLogPath, 100)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	for _, line := range lines {
		writeSSE(w, "log", line)
	}
	flusher.Flush()

	// 2️⃣ follow
	ch, cancel, err := h.reader.Follow(serverLogPath)
	if err != nil {
		writeSSE(w, "error", err.Error())
		flusher.Flush()
		return
	}
	defer cancel()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case line, ok := <-ch:
			if !ok {
				return
			}
			writeSSE(w, "log", line)
			flusher.Flush()

		case <-heartbeat.C:
			writeSSE(w, "ping", "")
			flusher.Flush()
		}
	}
}

// GetServerLog 获取服务器日志 swagger 注释
// @Summary 获取服务器日志
// @Description 获取指定世界的服务器日志（默认最近100行）
// @Tags log
// @Produce application/json
// @Param clusterName query string false "集群名称"
// @Param levelName query string true "世界名称"
// @Param lines query string false "返回日志行数，默认为100"
// @Success 200 {object} response.Response{data=[]string} "服务器日志列表"
// @Router /api/game/level/server/log [get]
func (h *LevelLogHandler) GetServerLog(ctx *gin.Context) {
	clusterName := clusterContext.GetClusterName(ctx)
	levelName := ctx.Query("levelName")
	if !validateLevelName(ctx, levelName) {
		return
	}
	lines := ctx.DefaultQuery("lines", "100")
	if clusterName == "" || levelName == "" {
		ctx.JSON(400, gin.H{"error": "cluster and level required"})
		return
	}
	serverLogPath := h.archive.ServerLogPath(clusterName, levelName)
	linesInt, err := strconv.Atoi(lines)
	if err != nil || linesInt <= 0 {
		ctx.JSON(400, gin.H{"error": "lines must be a positive number"})
		return
	}
	if linesInt > 5000 {
		linesInt = 5000
	}
	read, err := fileUtils.ReverseRead(serverLogPath, uint(linesInt))
	if err != nil {
		ctx.JSON(200, response.Response{
			Code: 500,
			Msg:  "failed to read server log: " + err.Error(),
			Data: nil,
		})
		return
	}
	ctx.JSON(200, response.Response{
		Code: 200,
		Data: read,
		Msg:  "success",
	})
}

// DownloadServerLog 下载服务器日志 swagger 注释
// @Summary 下载服务器日志
// @Description 下载指定世界的完整服务器日志文件
// @Tags log
// @Produce application/octet-stream
// @Param clusterName query string false "集群名称"
// @Param levelName query string true "世界名称"
// @Success 200 {file} file "服务器日志文件"
// @Router /api/game/level/server/download [get]
func (h *LevelLogHandler) DownloadServerLog(ctx *gin.Context) {
	if fileName, supplied := ctx.GetQuery("fileName"); supplied && fileName != "server_log.txt" {
		ctx.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  "fileName 必须为 server_log.txt",
		})
		return
	}
	clusterName := clusterContext.GetClusterName(ctx)
	levelName := ctx.Query("levelName")
	if !validateLevelName(ctx, levelName) {
		return
	}
	if clusterName == "" || levelName == "" {
		ctx.JSON(400, gin.H{"error": "cluster and level required"})
		return
	}
	serverLogPath := h.archive.ServerLogPath(clusterName, levelName)
	ctx.Header("Content-Type", "application/octet-stream")
	ctx.Header("Content-Disposition", "attachment; filename="+"server_log.txt")
	ctx.Header("Content-Transfer-Encoding", "binary")
	ctx.File(serverLogPath)
}

func writeSSE(w io.Writer, event, data string) {
	if event != "" {
		fmt.Fprintf(w, "event: %s\n", event)
	}

	// data 可能包含换行，必须逐行写
	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		fmt.Fprintf(w, "data: %s\n", scanner.Text())
	}

	fmt.Fprint(w, "\n")
}

type FileLogReader struct {
	interval time.Duration
}

func NewFileLogReader() *FileLogReader {
	return &FileLogReader{
		interval: time.Second,
	}
}

func (r *FileLogReader) Snapshot(
	serverLogPath string,
	n int,
) ([]string, error) {

	path := serverLogPath

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}

	var (
		size   = stat.Size()
		offset = size
		lines  []string
		buf    []byte
	)

	for offset > 0 && len(lines) < n {
		readSize := int64(4096)
		if offset < readSize {
			readSize = offset
		}

		offset -= readSize
		chunk := make([]byte, readSize)

		_, err := f.ReadAt(chunk, offset)
		if err != nil && err != io.EOF {
			return nil, err
		}

		buf = append(chunk, buf...)

		for {
			idx := bytes.LastIndexByte(buf, '\n')
			if idx < 0 {
				break
			}

			line := strings.TrimRight(string(buf[idx+1:]), "\r")
			lines = append(lines, line)
			buf = buf[:idx]

			if len(lines) >= n {
				break
			}
		}
	}

	// 反转
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}

	return lines, nil
}

func (r *FileLogReader) Follow(
	serverLogPath string,
) (<-chan string, func(), error) {

	path := serverLogPath

	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}

	stat, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}

	out := make(chan string, 100)
	ctx, cancel := context.WithCancel(context.Background())

	offset := stat.Size()

	go func() {
		defer close(out)
		defer f.Close()

		reader := bufio.NewReader(f)
		ticker := time.NewTicker(r.interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				stat, err := f.Stat()
				if err != nil {
					continue
				}

				// 文件被 truncate
				if stat.Size() < offset {
					offset = 0
					f.Seek(0, io.SeekStart)
					reader.Reset(f)
				}

				if stat.Size() == offset {
					continue
				}

				f.Seek(offset, io.SeekStart)
				reader.Reset(f)

				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						break
					}
					offset += int64(len(line))
					select {
					case out <- strings.TrimRight(line, "\r\n"):
					case <-ctx.Done():
						return
					}
				}
			}
		}
	}()

	return out, cancel, nil
}
