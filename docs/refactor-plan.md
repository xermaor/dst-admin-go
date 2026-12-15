# DST Admin Go 审查、重构与新功能实施文档

更新日期：2026-12-15

## 1. 范围与验证基线

- 审查范围：`internal/` 全部 Go 代码（约 1.5 万行）、`cmd/server/main.go`、`config.yml`、`static/`、`.github/workflows/`。`web/` 为本地未跟踪目录，不纳入本次后端改造。
- 基线检查结果：
  - `go build ./cmd/server`：通过
  - `go build ./...` / `go vet ./...`：失败，`static/template/test.go` 引用已删除的 `dst-admin-go/vo`
  - `go test ./internal/...`：仅 `internal/pkg/utils/shellUtils` 有一个测试通过，其余包无测试
- 参考仓库：`https://github.com/lcy0828/dst-admin-go`（master 分支，模块名 `dont`，v2 重写）。只借鉴架构契约与功能拆分，不复制其 GORM v1/CGO 依赖、模块结构和实现细节。

## 2. 当前问题清单

### 2.1 P0：安全与数据丢失

| 编号 | 问题 | 证据 | 处理 |
|---|---|---|---|
| P0-1 | 认证绕过：`apiFilter` 放行所有不包含 `/api` 的路径，`/backup/restore` 无需登录 | `internal/middleware/auth.go:17-22`、`internal/api/handler/backup_handler.go:35` | 显式公开白名单，仅精确路径/前缀放行 |
| P0-2 | 会话密钥硬编码 `"secret"`，Cookie 未设置 SameSite/Secure 选项 | `internal/api/router.go:65` | 启动时随机密钥或配置注入；SameSite=Lax、HttpOnly |
| P0-3 | 密码明文写入 `password.txt`，登录失败 `log.Panicln`，无速率限制 | `internal/service/login/login_service.go:24,75,128,148` | PBKDF2-SHA256 加盐哈希 + 旧明文迁移；返回错误而非 panic |
| P0-4 | 修改用户信息会覆盖/清空密码，不校验旧密码 | `internal/api/handler/login_handler.go:141-166` | 移入 service，保留未提交密码字段，原子写 0600 |
| P0-5 | 首次初始化缺少 return、检查与写入竞态 | `internal/api/handler/login_handler.go:188-221` | 加锁、补 return、校验字段、事务内完成 |
| P0-6 | 白名单 IP 登录不保存 session，使用 `RemoteAddr` | `internal/service/login/login_service.go:108-116,168-175` | `session.Save()`；保留受信连接地址语义 |
| P0-7 | 备份名称未校验，Rename/Delete/Restore/Create 可路径穿越 | `internal/service/backup/backup_service.go:101,117,138,191` | 统一 `validate` 包拒绝路径分隔符/`..`/空名 |
| P0-8 | `DeleteLevel` 允许空 `levelName`，删除整个集群目录 | `internal/api/handler/level_name.go:19-27`、`internal/service/level/level.go:276` | 强制非空安全标识；service 层也校验；删除前校验存在性 |
| P0-9 | 模组 ID/workshopId/kuId 未校验直接拼路径，可删除/写入任意文件 | `internal/service/mod/mod_service.go:619,722,810,917`、`internal/api/handler/dst_map_handler.go:225,244` | 校验数字 workshop ID/安全名；统一 `SafeJoin` |
| P0-10 | `zip.Unzip/Unzip3/Unzip2` 无 Zip Slip 校验，解压可越界写文件 | `internal/pkg/utils/zip/zip.go:73,117,215` | 统一安全解压：拒绝绝对路径、`..`、反斜杠、符号链接，限制条目数与大小 |
| P0-11 | Lua 解析执行不受信任的 `modinfo.lua`/存档 `.meta`，gopher-lua 默认库含 `os.execute` | `internal/service/mod/mod_service.go:1052-1078`、`internal/pkg/utils/luaUtils/luaUtils.go:199-226` | 沙箱 state：不加载 os/io/package/debug，移除 load/loadfile/dofile/require，超时与大小限制 |
| P0-12 | Shell 命令拼接 cluster/level/path/modId，存在命令注入；`killLevel` 宽泛误杀 | `internal/service/game/linux_process.go:120,128,244,269`、`internal/service/mod/mod_service.go:905-911`、`internal/service/update/update.go:41-52` | 使用 argv 或严格校验；不含用户输入的固定命令；后续替换为 `/proc` 扫描 |
| P0-13 | 恢复备份先删集群目录再解压，无停止检查/临时目录/回滚 | `internal/service/backup/backup_service.go:129-163` | 校验 zip → 解压临时目录 → 校验 → 原目录回滚式替换 |
| P0-14 | 模板替换忽略停止失败与备份失败，仍删除存档 | `internal/api/handler/preinstall_handler.go:56-88` | 失败即中止；备份错误向上返回 |
| P0-15 | 业务代码大量 `log.Panicln`/`panic`，服务层失败时 handler 返回 200 success | 多处 | 错误向上返回；Recover 返回 HTTP 500 与统一 JSON |

### 2.2 P1：架构、并发与可靠性

- 全局可变状态：`config.Cfg`、`database.Db`、`collect.Collector`、`reader`、`SeasonMap`、`CollectorMap`。
- 多集群是伪实现：`OneDstConfig.GetDstConfig(clusterName)` 忽略 `clusterName`；模型 `ModInfo`、`BackupSnapshot`、`KV`、`WebLink` 无集群作用域。
- 后台任务无生命周期：collector 的 `ReCollect`/`Stop` 竞态与阻塞；tailer 错误后可能 nil 解引用崩溃；scheduler 构造即启动且从不停止；`ScheduleBackupSnapshots` 无调用方且硬编码 `"MyCluster"`；`autoCheck` 只有配置 CRUD 没有执行器；`FileLogReader.Follow` 消费者退出后 goroutine 可能永久阻塞。
- Handler 直接访问 DB/文件系统；`BackupService` 等 service 依赖 `*gin.Context`；响应结构和 HTTP 状态码不统一。
- SQLite 无 WAL/busy timeout/连接数配置，核心日志表缺少索引；写操作可并发冲突。
- 配置加载忽略读取/解析错误，文件缺失时 nil panic；`NewPathResolver` 错误被丢弃；`LoadHTMLGlob` 用 recover 吞掉异常。
- 测试与 CI：仅一个测试；发布工作流只构建 `cmd/server/main.go`，没有 test/vet 步骤。

### 2.3 P2：功能正确性缺陷

- `PlayerLogHandler`：`size == 0` 除零 panic；`steamId` 查询列名错误（应为 `steam_id`）；`DeletePlayerLogAll` 删除两次；查询错误被忽略。
- `StatisticsHandler`：直接使用全局 DB；`MONTH` 分支未填充轴刻度；`N` 无上限；日期解析失败静默为零值。
- `GameConfig`：`SaveConfig` 只保存 `ModData`；`SaveAdminList/BlackList/Whitelist` 只能追加不能删除；`GetClusterIni` 用字符串分割覆盖 ini 解析，密码含 `=` 会被截断；日志打印完整配置（含 token/password）。
- `LevelConfig`：读取时写文件；`SaveLevelConfig` 忽略写入错误且非原子；`UpdateLevel` 找不到 uuid 时静默无操作；`CreateLevel` 失败清理使用 `DeleteFile` 删除目录；`CleanLevel` 把 Status 错误当作未运行。
- `middleware/start_before.go`：`GetLevelConfig` 失败时遍历 nil config panic，并把 `null` 写入 `level.json`。
- `mod_service.go`：`UpdateAllModInfos` 使用错误索引 `modInfos[i]` 而非 `[j]`；更新错误被丢弃；Steam API 使用明文 `http://` 与硬编码 key；多个无超时 client；不安全类型断言；`getPublishedFileDetails` 死代码且 `InsecureSkipVerify`；解压限制不足。
- `dst_map_handler.go`/`dstMap`：`log.Panicln`；`.jpg` 文件实际写入 PNG 且响应头设置过晚；宽高无上限可 OOM；非 main 包内存在 `func main()` 死代码。
- `dst_api_handler.go`：代理响应体未关闭；client 无超时；转发敏感请求头到第三方；未校验 rowId。
- `LevelLogHandler`：负 `lines` 转 uint 变成极大值；`ReverseRead` 逐字节 Seek/Read 性能极差。
- 写操作大量使用 GET，存在 CSRF/预取风险；Swagger 注释与实际路径不一致。

### 2.4 P3：清理项

- `static/template/test.go` 破坏 `go build ./...` / `go vet ./...`。
- 未引用：`internal/service/dstPath/`、`SeasonMap`、`CollectorMap`、`LuaTable2Map`、`HomePath`、`backupPath`、`copyOsFile`、`CountLoginUser`、`getPublishedFileDetails`、`extractSessionPrefix`、`dstMap.main`；模型 `Backup`、`ModKV` 未迁移未使用。
- `windowGameCli.go` 622 行中约 332 行注释掉的旧代码。
- `dst_map_handler.go` 与 `gameArchive.go` 重复 `findLatestMetaFile`。
- 命名与日志噪声：`shellUitls`、`GetWhithList`、`CpuUage`、`MemUage`、`/adminilist`、`collectionUtils` 打印 key、大量 `fmt.Println`。

## 3. 重构路线

### 阶段 0：安全止血（本次实施）

1. 认证/会话/登录：显式白名单、随机会话密钥、SameSite/HttpOnly、密码哈希与旧数据迁移、去 panic、修复初始化与用户更新、登录限流（基础）。
2. 输入与路径：统一 `internal/pkg/validate`，所有备份名/世界名/UUID/模组 ID/workshopId/kuId/模板名走校验；使用 `SafeJoin`。
3. 文件与压缩：修复 Zip Slip、符号链接、条目数/解压大小限制；备份/恢复原子化与错误返回；模板替换失败中止。
4. Lua 沙箱：`luaUtils` 提供安全 state，模组与存档解析均使用，带超时/大小限制。
5. 明确 bug 修复：玩家日志分页与列名、配置加载、等级服务、启动中间件、模组更新索引与路径校验、地图与代理输入校验。
6. 工程基线：修复 `go build ./...`/`go vet ./...`；补充安全相关测试。

### 阶段 1：架构基础

1. 删除全局单例：`config.Cfg`、`database.Db`、`collect.Collector` 改为构造注入；`main` 建立应用容器与优雅退出。
2. 确定集群模型：若只支持单集群则移除伪 header 语义；若支持多集群则配置与数据表按 `cluster_name` 真实隔离。
3. 统一 HTTP 层：response/error 契约、request ID、HTTP 状态码、body 限制、超时、GET 写操作迁移、Swagger 同步。
4. 任务模型：引入 operation lease/job/progress/idempotency，覆盖启动/停止/备份/恢复/更新/模组操作。
5. 后台服务生命周期：collector 按世界/分片管理并批写库；scheduler 支持 Stop/重叠保护/并发安全；补齐或移除 autoCheck、snapshot backup。
6. 拆分 `mod_service.go`：steamclient / modmetadata / modstore / modfiles；复用 `moddownload` 与 `flpatch` 的校验与原子写模式。
7. SQLite 配置与索引：WAL、busy timeout、连接数、迁移管理、核心表索引。

### 阶段 2：功能路线（参考 `lcy0828/dst-admin-go`）

| 优先级 | 功能 | 参考 | 说明 |
|---|---|---|---|
| 1 | 操作租约、任务进度、幂等 | `internal/operationlease`、`internal/jobs`、`internal/operationprogress`、`internal/httpapi/idempotency.go` | 阶段 1 基础 |
| 2 | 备份/恢复/快照/存档导入健康检查 | `internal/backups`、`internal/saveimport`、`internal/savehealth`、`internal/automation` | 修复当前死功能 |
| 3 | 玩家背包只读查询 | `internal/playerinventory`、`docs/player-inventory.md` | 先本机存档解析，再在线查询 |
| 4 | 模组诊断/更新/版本 | `internal/modmetadata`、`internal/modupdates`、`internal/moddiagnostics` | 依赖模组拆分 |
| 5 | LuaJIT2 安装与运行模式 | `internal/luajit`、`docs/luajit-installation.md` | Linux x64，校验/回滚/锁 |
| 6 | 世界查询/控制台审计/生成记录 | `internal/worldquery`、`internal/dstruntime`、`internal/console` | 替代裸控制台命令 |
| 7 | 地图渲染服务化 | `internal/maprenderer`、`cmd/dst-map-renderer` | 异步任务、缓存、边界校验 |
| 8 | 日志与可观测性 | `internal/logstream`、`internal/structuredlogs`、`internal/requesttiming` | 结构化日志、请求 ID |
| 9 | OpenAPI v2 契约与外部 API | `internal/apicontract`、`docs/openapi-v2.yaml` | 契约稳定后 |

## 4. 实施记录

### 已完成（阶段 0 第一批）

- [x] 生成审查与实施文档
- [x] 认证白名单改为显式匹配，`/backup/restore` 不再绕过认证；恢复备份校验世界已停止
- [x] 随机会话密钥、SameSite=Lax、HttpOnly；Recover 统一返回 HTTP 500 JSON 且不再 panic
- [x] 登录密码 PBKDF2-SHA256 加盐哈希（兼容旧明文并自动升级）、原子写 0600、错误返回、首次初始化加锁与事务
- [x] 新增 `internal/pkg/validate`：世界名、UUID、workshop ID、KU ID、备份 zip 名、SafeJoin、Zip 条目校验
- [x] `zip.Unzip/Unzip2/Unzip3` 修复 Zip Slip、符号链接、条目数/解压体积限制
- [x] 备份服务改为错误返回；删除/重命名/创建/恢复校验文件名；恢复使用临时目录 + 旧目录回滚；上传限制 2 GiB；快照设置改为 service 方法
- [x] 模板替换：停止世界或备份失败即中止，不再继续删除存档
- [x] Lua 解析沙箱化：不加载 os/io/package/debug，移除 load/loadfile/dofile/require，2 秒超时与 2 MiB 限制
- [x] 模组：路径/ID 校验、HTTPS + 超时 + 状态码检查、API Key 从配置读取、移除死代码与 InsecureSkipVerify、修复批量更新索引错误与错误吞掉、强制更新暂存回滚
- [x] 进程控制：移除 Linux `sh -c` 拼接，改用 argv 与 ps/proc 解析；状态/统计/kill 使用精确匹配；更新命令改为直接 exec.Command
- [x] 配置加载容错；Cluster 配置值换行/路径校验；`SaveAdminList/BlackList/Whitelist` 改为可删除的覆盖保存；地图尺寸上限；地图响应头顺序修复；日志流 Follow goroutine 取消修复；玩家日志分页/列名/删除修复
- [x] `static/template/test.go` 增加 ignore 构建约束，`go build ./...` 与 `go vet ./...` 通过
- [x] 新增 `validate`、`zip`、`luaUtils`、`middleware`、`login` 回归测试

### 已完成（阶段 1：架构基础）

- [x] 移除全局 `config.Cfg` / `database.Db` / `collect.Collector` / `reader` / `SeasonMap` / `CollectorMap`；新增 `api.App` 容器，`main` 使用 `signal.NotifyContext` + `http.Server.Shutdown` 优雅退出
- [x] 多集群模型选择 **单集群简化**：`ClusterMiddleware` 读取当前配置集群（可选 Header 仅用于校验匹配，拒绝伪造集群）；模型与查询不再伪多集群，文档记录该决定
- [x] 统一响应/错误契约：`Response` 增加 `requestId`，新增 `FailWithCode`；新增 `RequestID` 与 `RequestTiming` 中间件、`slog` JSON 请求日志；补充 POST/PUT/DELETE 路由（logout、player log delete all、preinstall、mod subscribe、map gen/restore 等）；修复旧 `GET /api/game/8level/start/all` 误调用单关卡 Start 的问题；前端迁移完成后已移除全部旧 GET 写路由与 `Deprecation` 中间件，并清理 `/adminilist` 拼写兼容路由
- [x] operation lease / job / progress / idempotency：`internal/service/operation`（LeaseManager、JobService、RunSync、过期清理），`model.OperationJob`、`model.IdempotencyRecord`，`Idempotency` 中间件（`Idempotency-Key`，24h TTL，重放/冲突处理），`/api/operations/jobs` 查询接口；已接入游戏启停/批量启停、备份创建/恢复/删除/重命名、游戏更新、模组订阅/更新/批量更新、LuaJIT 安装、地图异步渲染
- [x] collector 改为 context 驱动、可重入 Start/Stop/ReCollect，注入 DB，无全局状态；修复 tailer nil 崩溃、停服阻塞与过期数据竞争
- [x] scheduler 改为显式 Start/Stop，支持任务重叠租约、公告 Lua 转义、完整指令列表、跨重启重建；autoCheck 新增后台检查执行器（LEVEL_DOWN / UPDATE_GAME / LEVEL_MOD）与生命周期；snapshot 备份改为 context 驱动循环并接入 App 生命周期
- [x] SQLite 启用 WAL、busy_timeout、同步级别与连接池配置；补充 player_logs/connects/spawns/mod_infos/kvs/auto_checks/job_tasks/operation_jobs 索引；AutoMigrate 新模型
- [x] 拆分 `mod_service.go`（1780 行）为 `mod_service.go` 核心/类型、`mod_steam.go` Steam 客户端与搜索解析、`mod_store.go` 订阅/更新/删除/入库、`mod_files.go` 文件/ACF/Lua 解析与解压、`diagnostics.go` 模组诊断、`lua_parse.go`
- [x] 测试覆盖：operation、idempotency/request ID、collect、schedule、autoCheck、backup 路径校验/快照/原子恢复、savehealth、playerinventory、luajit（含 URL+SHA256）、mod diagnostics、world 审计、agent 认证/状态、fleet 远程操作/审计/令牌保护、dstConfig、gameConfig、dstMap、AI tools、MCP、OpenAPI、validate/zip/luaUtils/login/auth；`go test -race` 覆盖并发相关包通过
- [x] Handler 瘦身（遗留直接 DB 访问）：新增 `internal/service/playerlog`、`internal/service/kv`、`internal/service/statistics`，handler 仅负责参数解析/响应；修复统计 DAY/MONTH 分桶月份误匹配、SQL 错误忽略、N 无上限与日期格式校验，KV 移除 panic 并校验 key/value 与大小上限，玩家日志查询分页/删除回归测试
- [x] 首次初始化逻辑迁入 `login.LoginService`：`InitFirst`/`IsInitialized` 封装 DB 事务、进程内互斥、标记文件兼容与 `ErrAlreadyInitialized`/`ErrInvalidInput` 语义，LoginHandler 不再持有 DB 或 `sync.Mutex`

### 已完成（阶段 2：功能路线）

- [x] 1. 操作租约、任务进度、幂等（见阶段 1）
- [x] 2. 备份/恢复/快照/存档健康检查：恢复原子回滚、2 GiB 上传限制、快照调度生命周期、`/api/game/save/health` 健康报告（cluster.ini/token/level.json/世界目录/存档目录/modsetup）
- [x] 3. 玩家背包只读查询：`internal/service/playerinventory` 支持 v3/KLEI 压缩与 Lua 沙箱表解析，读取装备/物品/手持/嵌套容器，路径与大小/深度/物品数量限制；`GET /api/player/inventory`
- [x] 4. 模组诊断：`GET /api/mod/diagnostics` 检测非法/重复配置、数据库缺失、可更新、本地文件缺失；保留批量更新；新增 `GET /api/mod/updates` 对比 Steam 远端元数据，返回可更新列表并回写 `ModInfo.Update` 标记（不下载内容）
- [x] 5. LuaJIT2 安装与运行模式：`internal/service/luajit` 校验 ZIP（Linux x64 运行文件、大小/条目/路径/符号链接）、原文件备份与回滚、状态查询、卸载恢复；`PUT /api/luajit/mode` 在 Game Lua/LuaJIT 间切换并保留性能补丁标记
- [x] 6. 世界查询/控制台审计/生成记录：`internal/service/world` + `/api/world/overview`、`/api/world/console/records`、`/api/world/spawns`、`/api/world/connects`；控制台命令写入 `console_records` 审计表
- [x] 7. 地图渲染服务化：生成器加锁、输出缓存（存档未更新时复用）、尺寸/像素上限、同步接口去除 panic、`POST /api/dst/map/render` 异步任务返回 job，可通过操作任务接口查询进度
- [x] 8. 日志与可观测性：RequestID/RequestTiming + slog JSON 日志、`/api/system/diagnostics`、已有 SSE 日志流与分类日志接口；敏感配置不再写日志
- [x] 9. OpenAPI / MCP / AI 控制层：`GET /api/openapi.json`（由 Gin 路由自动生成 OpenAPI 2.0）、`POST /mcp`（initialize/tools/list/tools/call JSON-RPC）、`GET /api/ai/tools`、`POST /api/ai/call`（只读工具：状态、备份列表、存档健康、玩家背包）
- [x] 10. 多机 Agent / Fleet：新增独立 `cmd/agent`（`internal/agent`），使用 `X-Agent-Token` 常量时间校验，暴露集群/世界状态、启停、控制台命令、备份列表/创建/恢复与存档健康接口；面板新增 `internal/service/fleet` 与 `/api/fleet/agents/**`，支持 Agent CRUD（token 不回落前端）、连通性检查/状态、远程游戏操作、远程控制台审计、远程备份；远程写操作接入 lease/job
- [x] 11. Docker 容器运行时适配器：`internal/service/container` 通过注入的 Runner 调用 docker CLI，按 `dst-admin.cluster` / `dst-admin.level` 标签解析容器，提供状态、日志（tail 上限与 1 MiB 输出上限）和 start/stop/restart 接口（`/api/container/**`），名称校验防止参数注入，覆盖 fake runner 测试；`game.Process` 继续承担单机/Agent 进程控制
- [x] 12. LuaJIT 版本目录与本地缓存：支持 `luajitCatalogUrl` 配置上游清单（HTTPS、1 MiB 上限、SHA-256/ID/URL 校验、5 分钟缓存），安装包按 SHA-256 缓存并带 sidecar 元数据；离线可复用缓存，提供 `GET /api/luajit/releases` 与 `POST /api/luajit/releases/:id/install`
- [x] 13. 应用装配集成测试：`internal/api/app_test.go` 验证 `NewApp` 全量路由装配、公开/鉴权端点、Start/Stop 生命周期与 collector 日志文件处理
- [x] 14. 前端 API 层与新旧接口切换：迁移 logout、游戏启停、模板替换、清空世界、地图生成、模组订阅等调用到 POST/PUT/DELETE；删除旧 GET 回退与 `adminilist` 拼写兼容；新增 `operations`、`luajit`、`diagnostics`、`saveHealth`、`playerInventory`、`world`、`container` API 模块及共享 zod schema/测试（28 项前端测试通过）
- [x] 15. 前端新功能落地：系统设置新增 LuaJIT 管理页（状态/模式切换/URL 与上传安装/版本目录/卸载），面板新增操作任务页（轮询 `/api/operations/jobs`），模组页新增更新检查与配置诊断入口；中英文文案补齐
- [x] 16. 前端剩余页面落地：存档健康（备份页签）、玩家背包（世界玩家页签）、世界概览/控制台审计/生成/连接记录（`/world/overview`）、系统诊断与 Docker 容器运行时（系统设置页签）、Fleet Agent 管理（`/fleet`：注册/编辑/检查/状态与远程启停/控制台/备份）；新增 `fleet` schema/API 与测试，导航与路由已接入
- [x] 17. 模组内置目录扩展：内置 6 个常用兼容模组（`catalog_builtin.json`），支持可选 `modCatalogUrl` HTTPS 远端清单（1 MiB、最多 500 条、字段/ID 校验、5 分钟缓存、失败警告/强制刷新报错），合并展示已安装与可更新状态；新增 `GET /api/mod/catalog`、`POST /api/mod/catalog/{modId}/install`、前端“兼容模组目录”页签与 schema 测试
- [x] 18. 真实 DST 进程集成测试：新增 `internal/service/game/dst_integration_test.go`。`TestLinuxProcessScreenLifecycle` 通过真实 screen 会话 + 编译的伪 DST 进程验证启动/状态/命令/停止流程；`TestRealDSTLifecycle` 使用真实 Linux DST 服务器（`DST_INTEGRATION=1`、`DST_INTEGRATION_INSTALL_DIR`、`DST_INTEGRATION_TOKEN`）验证启动/进程指标/控制台命令/停止，说明见 `docs/dst-integration-test.md`
- [x] 19. 旧页面内联样式收敛（首批）：FlPatch、Mod/Workshop、ModList/ModItem、Level2、Home/NameList、DstMapData、DstServerList、ClusterIni 等迁移到 CSS Modules，仅保留运行时动态样式

### 后续可选项

- [x] 若产品确定支持容器化编排：完成 Docker 容器运行时适配器（`internal/service/container` + `/api/container/**`）
- [ ] 如需 Kubernetes 编排：在现有容器运行时抽象之上增加 K8s 适配器
- [x] 将兼容保留的旧 GET 写路由在确认前端迁移后移除（已移除全部旧 GET 写路由与 `Deprecation` 中间件）
- [x] LuaJIT 支持 HTTPS URL 下载安装并要求 SHA-256 校验（`POST /api/luajit/install-url`，仅允许 HTTPS 与 HTTPS 重定向，仍复用 ZIP 校验与备份回滚）
- [x] 为 LuaJIT 增加兼容包目录与上游版本发现（配置 `luajitCatalogUrl`、本地缓存与发布列表/目录安装接口）；为模组增加内置目录与可选远端目录（`modCatalogUrl`）
- [x] 真实 DST 进程集成测试（`TestRealDSTLifecycle` 需 Linux 与真实 DST 环境变量；跨平台 screen 流程测试已通过）
- [x] 前端旧页面日志清理：移除 Mod/DstMapData/DstServerList/ModList 等页面中的调试 `console.log`
- [x] 前端内联样式收敛：全部 `style={{...}}` 与第三方组件 `style` prop 透传已移除；动态样式通过 CSS Modules、CSS 自定义属性与 CSS 类绑定；Markdown/代码高亮改为 CSS 主题，长列表改为 CSS 滚动布局，源码中不再有 JSX `style=` 属性
