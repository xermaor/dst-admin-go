package main

import (
	"context"
	"dst-admin-go/internal/agent"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	cfg := config.Load()
	if token := os.Getenv("DST_AGENT_TOKEN"); token != "" {
		cfg.AgentToken = token
	}
	if cfg.AgentToken == "" {
		log.Println("警告: agentToken 未配置，/api/agent 接口将拒绝请求")
	}
	db, err := database.InitDB(cfg)
	if err != nil {
		log.Fatalf("初始化数据库失败: %v", err)
	}
	srvObj := agent.NewServer(cfg, db)
	addr := cfg.BindAddress + ":" + cfg.Port
	srv := &http.Server{
		Addr:              addr,
		Handler:           srvObj.Engine,
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() {
		log.Printf("DST Agent 启动: %s", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()
	select {
	case err := <-errCh:
		if err != nil {
			log.Printf("Agent 服务异常退出: %v", err)
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("Agent 服务关闭失败: %v", err)
		}
	}
}
