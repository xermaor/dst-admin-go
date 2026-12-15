# 真实 DST 进程集成测试

测试文件：`internal/service/game/dst_integration_test.go`

## 默认流程测试（跨平台可用 `screen` 时）

`TestLinuxProcessScreenLifecycle` 会编译一个临时的伪 DST 可执行文件，通过真实的 `screen` 会话验证：

- `LinuxProcess.Start` 启动
- `Status` 进程识别
- `Command` 向 screen 会话发送控制台命令
- `Stop` 优雅关闭与强制清理

运行：

```bash
go test -v ./internal/service/game -run TestLinuxProcessScreenLifecycle
```

## 真实 DST 进程测试（Linux）

`TestRealDSTLifecycle` 需要 Linux x86-64 的真实 DST Dedicated Server 与 `screen`。测试会创建临时集群配置文件、启动真实服务器、等待进程运行、采集进程指标、发送 `c_announce` 控制台命令并停止服务器。

环境变量：

- `DST_INTEGRATION=1`：显式启用真实 DST 测试
- `DST_INTEGRATION_INSTALL_DIR`：DST Dedicated Server 安装目录，需存在 `bin64/dontstarve_dedicated_server_nullrenderer_x64`
- `DST_INTEGRATION_TOKEN`：用于测试集群的 `cluster_token.txt` 内容

运行：

```bash
DST_INTEGRATION=1 \
DST_INTEGRATION_INSTALL_DIR=/opt/dst-dedicated-server \
DST_INTEGRATION_TOKEN=your-token \
go test -v ./internal/service/game -run TestRealDSTLifecycle
```

未设置 `DST_INTEGRATION=1` 或非 Linux 环境时测试会自动跳过；普通 `go test ./...` 仍会执行跨平台 `screen` 流程测试。
