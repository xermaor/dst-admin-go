# DST Admin Go 前后端完全重构方案（后端全量重构 + 前端重设计）

> **v2.2 · 实施方案，非已上线功能清单。** 文件名沿用前端重构计划，范围仍为 Go 后端全量重构与 `dst-manage-web` 前端重设计。第 2 章记录现状，第 3–10 章定义目标，第 11 章决定何时可切换。文档版本、HTTP API v2、Swagger 2.0 和面板发布版本分别管理。
>
> **交付底线**：旧书签可达，旧客户端在兼容期内可用，SQLite、配置、存档与既有安装可迁移。以领域为单位替换实现，任何时刻每个资源只有一个写入方。不可逆操作必须说明损失、确认并留痕，不承诺撤销已发生的游戏行为。

| 实施前先回答 | 决策与验收位置 |
|---|---|
| 发布包到底来自哪份前端源码？ | 第 2.1、10.4 节：锁定前后端提交、锁文件与产物，验证实际发布包 |
| 旧客户端能否继续使用？ | 第 3.4、9.3 节：分别测试 v1 同步结果与 v2 异步接单；附录 A 覆盖 Hash 深链 |
| 如何避免旧数据丢失、任务重复执行或推送覆盖新状态？ | 第 3.6、7.3、8.2 节：一致性备份、幂等受理、快照与游标恢复 |
| 何时可切换、退回和删除旧实现？ | 第 11 章：按领域验收，先撤前端，再评估是否回退数据；附录 C 核对清理范围 |

---

## 0. 结论摘要

1. **全栈完全重构**：后端重建平台层（配置、数据库/迁移、错误/响应、校验、认证、任务、锁、SSE、文件/进程、日志）与全部领域模块，统一 HTTP API v2、任务化长操作、错误码与 OpenAPI；前端从页面、路由、布局、组件到 API/缓存/实时数据层全部重写，不复用旧页面组件与自研查询缓存。旧实现通过适配层过渡，最终删除。
2. **前端保留 React 19 + TypeScript + Vite 8 + Ant Design 6 + ECharts + Zod + Zustand + i18next 技术栈但完全重写应用**；服务端状态改用 TanStack Query，新增统一 SSE 客户端与事件总线，重建设计 Token、布局、动效与组件库。
3. **信息架构按领域组织**：总览、房间、世界、玩家、监控、模组、存档、系统、工具；`/panel` 拆分为房间/世界/玩家/监控上下文，旧路由原址保留或重定向。
4. **人物操作全部改为服务端类型化动作 API**：前端提交结构化动作、目标、参数及确认信息，服务端用白名单和模板生成 Lua，禁止前端拼接原始控制台命令；保留高级控制台但隔离并强审计。
5. **房间/世界管理闭环化**：房间总览、配置编辑与校验、世界列表/创建/删除、启动/停止/重启（异步任务 + 进度）、配置差异、地图/预装模板、备份/存档健康、日志与控制台统一到同一工作台。
6. **LuaJIT2 按 `lcy0828/dst-admin-go` 实现重写**：内置 Debian 12 兼容构建（默认优先）+ 显式上游 GitHub 检查（含 `gh-proxy.com`/`ghfast.top` 回退）+ 本地包缓存；安装包按 Mod/Injector 结构校验（必需文件、ELF64 x86_64、运行库依赖）；事务备份/回滚与异常恢复；安装根文件锁与进程扫描阻止运行中安装；安装/下载任务化并带阶段与字节进度；每世界独立运行模式 `game|luajit|arena-gc`（`-lua_vm_type`）；上传与 URL 保留为“导入缓存后安装”。
7. **世界与人物监控改为 SSE + 服务端聚合**：服务端单例采样器与事件 Hub，按需推送世界进程指标、玩家快照、事件流、任务进度、LuaJIT 状态；前端只做展示与订阅，SSE 断开降级为低频轮询。
8. **后端全部既有模块纳入重构范围**：认证/初始化、房间/世界/进程、配置、模组、备份/存档健康、日志/控制台、统计、自动化（定时任务/自动检查/更新/FL 补丁）、Fleet/Agent、容器、地图/预装、工具/集成（KV/WebLink/AI/MCP/OpenAPI）全部统一到新领域架构；不保留平行旧服务实现。
9. **实施分 8 个阶段**，每阶段前后端可独立验收；优先搭建平台层/契约与设计系统，再按领域切换，最后移除旧代码与兼容层。

---

## 1. 目标与非目标

### 1.1 目标

- **G0 后端完全重构**：重建平台层与全部领域模块，统一 API v2、错误模型、任务/锁/SSE 基础设施、数据迁移、Agent 协议与测试；保持功能等价且可渐进切换。
- **G1 体验重构**：统一视觉与布局、响应式（桌面/平板/手机）、完整加载/空/错/危险确认状态、克制的动效体系、可访问性与键盘操作。
- **G2 房间与世界管理**：覆盖 `cluster.ini`、访问控制、世界 CRUD、世界配置与 Lua 编辑、进程启停/重启、世界生成与预装、地图、备份/存档健康、日志/控制台。
- **G3 LuaJIT2 在线安装/更新**：支持内置兼容包与上游/本地缓存多来源版本目录、显式上游检查、下载缓存与事务安装、上传 ZIP、HTTPS URL、每世界模式切换（`game|luajit|arena-gc`）、修复/重装、扩展卸载/回滚、任务进度与运行保护。
- **G4 人物操作**：在线玩家发现稳定化、实时详情、分组动作面板、批量操作、确认分级、服务端校验与审计、操作历史。
- **G5 世界与人物监控**：世界进程指标、世界内游戏状态、玩家生命/饥饿/理智/温度/潮湿/装备摘要、事件时间线、告警、SSE 实时推送与降级轮询。

### 1.2 非目标（本期不做）

- 不更换技术栈：后端继续 Go + Gin + GORM + SQLite，前端继续 React + Vite + TypeScript + Ant Design；保留 Handler → Service → Model 分层规范、依赖注入、无全局变量、`snake_case` 文件与 PascalCase 类型命名。完全重构指在规范内重写平台层、领域模块、接口契约与全部页面实现，不保留旧业务服务/旧页面代码。
- 不把 LuaJIT2 在线安装扩展到 Windows/macOS/Linux ARM/独立分片容器；参照实现仅支持 Linux x64、64 位 DST、Native Runtime（含常规 All-in-One），本期将其状态、原因与操作限制在 UI 中明确呈现。
- 不引入独立数据库/消息中间件；监控采样与事件 Hub 使用进程内存储（环形缓冲）。
- 不建设完整 RBAC / 多租户权限体系；沿用现有登录会话与操作审计，预留权限点。
- 不在本期实现多房间并行调度（当前后端为单集群模型，`ClusterMiddleware` 注入单一 `cluster_name`）；前端建立“房间”抽象并兼容单房间，后续扩展多房间时不返工页面结构。

### 1.3 约束

- 旧接口（下文称 v1，实际无 `/v1` 前缀）保留各自的响应行为；v2 延续 `{code,msg,data}` 基础字段，按第 3.4 节扩展。认证与幂等复用已有机制，不能直接沿用旧成功码判断。
- Go 业务改造限制在 `internal/`，保留 `cmd/server`、`cmd/agent` 对外入口；目录图中的 `cmd/` 只表示调用方。前端是独立工作树，前端变更及根仓库发布流程调整分别交付，本文不授权迁仓、改入口或发布。
- 现有 i18n 语言：`zh / en / es / jp / kr`，新增文案必须五语同步。
- 现有测试方式：Go `go test ./...`；前端 `node --test`（`.test.mjs`）+ `pnpm run build` + `pnpm run lint`。

---

## 2. 现状审计

### 2.1 运行形态与技术栈

**后端**
- 入口 `cmd/server/main.go`；依赖装配在 `internal/api/app.go`。
- `internal/api/router.go` 提供 `NewRoute` 与静态文件注册。`internal/api/app.go` 的 `buildEngine` 安装 session、请求 ID 等通用中间件；`NewApp` 在业务路由组依次挂载 `Authentication`、`ClusterMiddleware`、`Idempotency`。`App.Start/Stop` 已管理采集、调度、自动检查和备份快照。
- 静态资源：`RegisterStaticFile` 从 `./dist` 读取；`/assets` 长缓存，其余 GET `no-store`。
- 集群模型：单集群，`ClusterMiddleware` 从 `dstConfig` 读取 `config.Cluster` 并注入 `cluster_name` 上下文；所有业务 Handler 通过 `context.GetClusterName(ctx)` 获取。
- 任务与互斥：`operation.JobService` 持久化任务进度；`operation.LeaseManager` 提供进程内资源租约；`Idempotency-Key` 中间件对带有效键的写请求提供 24h 去重，当前按键查询，目标作用域与请求摘要是 v2 增量。
- 已有 SSE：`/api/game/log/stream`（世界日志）、`/api/game/system/info/stream`（系统信息）。
- 采集器：`internal/collect/collect.go` 只监听 `Master/server_log.txt` 与 `Master/server_chat_log.txt`，写入 `Spawn/Connect/PlayerLog/Regenerate`。

**前端（`dst-manage-web/`）**
- React 19.3、TypeScript 5.9、Vite 8、Ant Design 6、React Router 7（HashRouter）、ECharts 6、Zod 4、Zustand 5、i18next、Monaco、`node --test`。
- API 层已按领域拆分并做 Zod 校验：`src/api/validated/*.ts`、`src/lib/schemas/*.ts`；请求封装 `src/lib/http.ts`。
- 自研数据层：`src/lib/query.ts`（内存缓存 + `useQuery/useMutation`）；状态：`src/store/*`。
- 样式：`src/styles/tokens.css`、`src/styles/motion.css`、CSS Modules；布局 `src/layout/index.tsx`；路由 `src/routes.tsx`。
- 现有路由：`/dashboard`、`/panel`（Tab：GameOperator/RemoteControl/TooManyItemsPlus/CustomCommands/OperationJobs）、`/world/*`、`/mods`、`/backups`、`/players/logs`、`/system`、`/fleet`、`/fl-patch`、`/lobby`、`/links`、`/help`、`/github`、`/toomanyitemsplus`；旧地址有重定向。
- 本地 `dst-manage-web/` 有独立 `.git` 和 `pnpm-lock.yaml`；`package.json` 的 `build` 仅执行 `vite build`，不是类型检查。`vite.config.ts` 把 `/api`、`/steam`、`/hello` 代理到固定公网地址，默认产物在 `dst-manage-web/dist/`，不是 Go 工作目录下的 `dist/`。
- [发布工作流](../.github/workflows/release.yml) **另行检出** `FRONTEND_REPO`（默认 `<owner>/dst-manage-web2`）的 `FRONTEND_REF`（默认 `main`）到 `web/`，用 Node 20、`web/package-lock.json`、`npm ci` 和 `npm run build` 生成 `web-dist`，分别下载到 `dist/`、`scripts/docker/dist/`。`web/` 是 CI 路径，不是源码归属证据；不能假设远端与本地同版或使用相同锁文件。
- [现有 OpenAPI 导出](../internal/api/handler/openapi_handler.go)遍历路由生成路径和通用 `200 OK`，不能据此推导请求参数、201/202 或错误体。以注册代码和实际消费者为 v1 基线，不能只看 Swagger 注释（例如 `game/clean/level` 实际为 POST）。

### 2.2 已有能力盘点

| 领域 | 后端接口（现有） | 前端页面（现有） | 主要缺口 |
|---|---|---|---|
| 初始化/登录 | `/api/init`、`/api/login`、`/api/user` | `Login`、`Begin` | 初始化引导与房间概览脱节 |
| 房间基础 | `/api/game/8level/clusterIni`（GET/POST）、`/api/game/config`、`/api/dst/config`、`/api/game/8level/{adminlist,whitelist,blacklist}` | `Home/ClusterIni`、`WorldPlayers` 内列表、`System/DstConfigSetting` | 缺少房间总览、配置校验、字段说明、token 安全展示、危险变更确认 |
| 世界配置 | `/api/cluster/level`（GET/POST/PUT/DELETE）、`/api/game/preinstall` | `Level2`、`Tool/Preinstall`、`Tool/Assembly`、`NewEditor*` | 编辑器分散；缺少配置校验/差异/回滚；创建/删除流程不完整 |
| 进程控制 | `/api/game/8level/start\|stop\|start/all\|stop/all`、`/api/game/8level/status`、`/api/game/clean/level` | `GameOperator`、`GameLevels`、`OpBtnGroup` | 缺少重启、操作阶段可视化、并发保护提示、任务结果页 |
| 控制台/日志 | `/api/game/8level/command`、`/api/game/log/stream`、`/api/game/level/server/log`、面板日志接口 | `RemoteControl`、`ServerLog` | 裸命令无类型化；日志/监控分离；控制台审计仅记录原始命令 |
| 地图/备份/存档健康 | `/api/dst/map/*`、`/api/game/backup*`、`/api/game/save/health` | `DstMapData`、`Backup` | 与世界详情割裂；清理/删除前缺少备份联动提示 |
| 人物列表 | `/api/game/8level/players`、`/api/game/8level/players/all` | `Panel/OnlinePlayers` | 控制台命令 + 固定 `sleep(1s)` + 反向读 1000 行日志解析，竞态且脆弱 |
| 人物详情/背包 | `/api/player/inventory`（只读存档快照）；详情无后端接口，前端直接发 `print(ToJSONStr(GetPlayerData(...)))` 再读日志 | `PlayerDetailDrawer`、`PlayerInventory`、`TooManyItemsPlus` | 无服务端快照接口；hook 在条件 return 之后调用；1s `setTimeout` + `slice(12)` 解析；错误不反馈 |
| 人物操作 | 仅 `/api/game/8level/command` | `PlayerBtn`（踢/杀/复活/清除/加血/饱食/理智/潮湿/温度/无敌/重置技能/掉落/传送/去 POI）、`TooManyItemsPlus` 给予物品 | 全部由前端拼接 Lua 字符串并直发；无参数校验、无确认分级、无条件化状态设置、无批量、无类型化审计 |
| LuaJIT2 | `GET /api/luajit/status`、`GET /api/luajit/releases`、`POST /api/luajit/install`（上传）、`POST /api/luajit/install-url`、`POST /api/luajit/releases/:id/install`、`PUT /api/luajit/mode`、`DELETE /api/luajit` | `System/LuaJitSetting` | 当前按 `bin64` 文件清单安装，要求含专用可执行文件；无内置兼容包/显式上游检查；同步 HTTP 最长 300s 无进度任务；有文件备份与失败清理，缺持久化事务恢复与安装根锁，未阻止运行中安装；无 ELF/`ldd` 运行库校验；模式仅集群级 `Bin` 值。参考设计与适配边界见第 6 章 |
| 世界监控 | `GET /api/world/overview`、`/api/world/console/records`、`/api/world/spawns`、`/api/world/connects` | `WorldOverview`（5s 轮询） | 无实时推送；处理器指标仅进程信息；采集器只覆盖 Master；无告警 |
| 操作任务 | `GET /api/operations/jobs`、`/api/operations/jobs/:id` | `OperationJobs` | 无 SSE 推送；大部分长操作仍同步等待 HTTP |
| 模组/统计/系统/Agent | `/api/mod/*`、`/api/statistics/*`、`/api/system/diagnostics`、`/api/fleet/*`、`/api/container/*` 等 | 对应页面 | 纳入全量重构；统计在 Phase 4，其余模块在 Phase 6 完成迁移 |

### 2.3 关键风险与缺陷（实施前必须处理）

| 级别 | 问题 | 证据 | 影响 |
|---|---|---|---|
| P0 | 人物操作/详情由前端拼接 Lua 并走通用控制台命令 | `dst-manage-web/src/pages/Panel/OnlinePlayers/PlayerBtn.tsx`、`PlayerDetailDrawer.tsx`；后端 `/api/game/8level/command` 直接执行 `command` | 命令注入（kuId/名称/参数未在服务端校验）、不可审计为类型化动作、前端逻辑可被绕过 |
| P0 | LuaJIT 安装与游戏运行缺少互斥 | `luajit.Service` 使用租约键 `luajit:<cluster>`；`game` 使用 `game:<cluster>:<target>`；安装前未检查世界运行状态；参考实现 `installer.go` 使用安装根文件锁 + `CheckStopped` 进程扫描 | 运行中覆盖文件可能导致进程/更新异常；需按参考实现引入安装根锁并返回 409 |
| P0 | LuaJIT 安装/更新同步执行，前端超时 300s 且无进度 | `luajit_handler.go` 同步调用 `InstallFromCatalog/InstallFromURL/Install`；前端 `timeout: 300000`；参考实现为 202 Job + 进度阶段/字节数 | 下载慢时请求超时但后台继续；用户无法判断状态；重复点击风险 |
| P0 | LuaJIT 安装缺少归档/依赖/事务保护 | 当前 `readArchive` 要求包含专用可执行文件，`InstallArchiveToDir` 按文件暂存、备份和替换；无 `ldd` 依赖检查、无事务日志/恢复；参考实现 `archive.go`/`dependencies.go`/`transaction.go` 已覆盖 | 错误包或系统运行库不兼容时直接破坏现有安装，失败后无法可靠恢复 |
| P0 | 玩家详情组件违反 Hooks 规则且依赖固定延时和日志切片 | `PlayerDetailDrawer.tsx`：`if (!player) return null;` 之后调用 `useTranslation/useState/useEffect`；`setTimeout(..., 1000)`、`line.slice(12)` | 切换玩家/关闭抽屉可能异常；取数失败静默；日志格式变化即坏 |
| P0 | 监控采集只覆盖 Master，且无实时状态总线 | `internal/collect/collect.go` 的 `logTargets` 硬编码 `Master/server_log.txt` 与 `Master/server_chat_log.txt` | Caves/自定义世界事件丢失；世界与人物监控不完整 |
| P1 | 在线玩家列表通过控制台打印 + 固定 1s 睡眠 + 反向读日志解析 | `internal/service/player/player_service.go` | 高并发/慢日志时结果为空或过期；请求延迟固定 1s；解析依赖日志文本 |
| P1 | “开启/关闭无敌”发送相同 `c_godmode` 切换命令 | `PlayerBtn.tsx` 中 `godModeOn` 与 `godModeOff` 调用同一个 `execPlayerCommand(..., "c_godmode", null)` | 非幂等，状态可能与 UI 相反 |
| P1 | 世界/任务状态主要靠轮询，SSE 仅日志与系统信息 | `WorldOverview` `refetchInterval: 5000`；`useLogStream`/`useSystemInfoStream` 各自创建连接 | 多页面轮询压力；多 SSE 连接无法共享与重连治理 |
| P1 | 前端自研缓存层功能有限 | `src/lib/query.ts`：基础缓存/失效，缺少取消、重试策略、乐观更新框架、窗口聚焦刷新 | 监控与长操作场景状态不一致 |
| P1 | 构建与仓库边界不清 | 本地 pnpm 工作树与 CI 独立检出的 npm 项目没有版本绑定；dev proxy 指向公网地址 | 本地开发/发布链路脆弱，易出现构建产物不是当前源码 |
| P2 | 页面与旧组件堆积 | `NewEditor`/`NewEditor2`、`Ad`、旧 `Home` 子目录、重复世界编辑器 | 维护成本与路由混乱 |
| P2 | 设计系统薄弱 | `tokens.css` 仅基础颜色/圆角；`motion.css` 仅少量进入动画 | 视觉/动效不统一，危险操作反馈不足 |

### 2.4 后端现状模块清单与全量重构范围

以 `internal/api/app.go` 的服务装配、各 Handler 的 `RegisterRoute`、`internal/database/sqlite.go` 的 `AutoMigrate` 及前端调用为盘点依据，不以文件数或行数判断覆盖率。

- **装配与路由集中**：`internal/api/app.go` 同时完成全部服务实例化、Handler 构造、路由注册与后台服务生命周期；新增功能必须修改大段装配代码。
- **接口契约不统一**：部分 Handler 使用 `response.OkWithData/FailWithMessage`（HTTP 200 + code 500），部分直接 `ctx.JSON(400/200 ...)`；错误码、分页、时间/字段命名不统一；前端需要逐接口适配 Zod schema。
- **平台能力分散**：文件/路径、进程命令、锁、任务、SSE、校验、响应辅助散落在 `pkg`、`service`、`handler`、`middleware`，缺少统一平台层；LuaJIT 安装与游戏进程互斥缺失。
- **领域边界重叠**：房间/世界配置分散在 `gameConfig`、`level`、`levelConfig`、`dstConfig`、`dstPath`、`archive`、`preinstall`；玩家相关分散在 `player`、`playerinventory`、`playerlog`、`statistics`、`world`；日志/采集/监控分散在 `collect`、`level_log_handler`、`world`。
- **长操作同步执行**：启动/停止/备份恢复/模组安装/游戏更新/LuaJIT 安装等大量走同步 HTTP；`OperationJob` 能力只被部分模块使用，缺少进度 detail/字节/取消/SSE。
- **单集群假设**：`ClusterMiddleware` 固定读取单集群配置；采集器与任务多数以单集群硬编码，前端“房间”上下文无法完整抽象。
- **Agent 与主服务重复**：`cmd/agent` 复用部分 service，但路由、任务、能力协商和 LuaJIT/运行模式等新能力未统一，远程节点与本地节点行为不一致。
- **前端推动的后端缺口**：人物状态靠控制台打印 + 固定 sleep + 日志解析；LuaJIT 按文件替换，缺少持久事务恢复、运行库检查和共享安装锁；采集只覆盖 Master；日志/世界/玩家无统一 SSE。

全量重构后的模块归属：

| 现有实现（文件/目录） | 新领域/层 | 重构要点 |
|---|---|---|
| `handler/login_handler.go`、`service/login`、`middleware/auth.go`、`model/cluster.go` | `auth` + `account` | 会话认证、初始化、密码/用户信息、白名单 IP；统一登录/未登录错误与公开路径；接口 v2 |
| `handler/game_config_handler.go`、`dst_config_handler.go`、`service/gameConfig`、`dstConfig`、`dstPath`、`archive`、`service/login` 配置部分 | `room` + `world` + `platform/paths` | 房间配置/访问控制/房间总览；路径解析统一平台服务；配置校验、差异与备份；单/多集群抽象 |
| `handler/level_handler.go`、`service/level`、`levelConfig`、`handler/preinstall_handler.go`、`service/dstMap`、`handler/dst_map_handler.go`、`service/gameArchive` | `world` + `map` + `preinstall` | 世界 CRUD/模板/地图/存档摘要；校验、预检、运行态保护、任务化 |
| `handler/game_handler.go`、`service/game`、`service/container`、`service/flpatch`、`middleware/start_before.go`、`handler/update.go`、`service/update` | `runtime` + `container` + `update` | 进程抽象（Linux/Windows/容器）、启动模式、命令队列、日志流、系统信息、安装/更新、托管启动入口与锁 |
| `handler/luajit_handler.go`、`service/luajit` | `luajit` | 按第 6 章完全重写：内置兼容包/上游检查/缓存/归档/依赖/事务/锁/任务/模式 |
| `handler/player_handler.go`、`service/player`、`playerinventory`、`playerlog`、`statistics`、`handler/player_*_handler.go`、`statistics_handler.go` | `player` + `monitor` | 结构化快照、类型化动作、背包、日志、统计；移除旧固定延时日志反查与前端拼 Lua，保留服务端标记解析 |
| `collect/collect.go`、`collect/collect_map.go`、`world`、`service/world`、`handler/world_handler.go`、`handler/level_log_handler.go`、`game_handler.go` 系统 SSE | `monitor` + `events` + `logs` | 多世界采集、事件 Hub、SSE、采样器、告警、日志服务统一 |
| `handler/mod_handler.go`、`mod_download_handler.go`、`service/mod/*`、`service/moddownload` | `mods` | 模组目录/搜索/安装/更新/诊断/文件/UGC/修复；拆分巨型 handler，任务化 |
| `handler/backup_handler.go`、`service/backup`、`handler/save_health_handler.go`、`service/savehealth` | `backup` | 备份/快照/恢复/上传下载/健康检查；恢复前校验、运行态保护、任务化 |
| `handler/schedule_handler.go`、`service/schedule/*`、`handler/auto_check_handler.go`、`service/autoCheck`、`service/update`、`flpatch`、`service/webLink`、`handler/web_link_handler.go`、`service/kv`、`handler/kv_handler.go` | `automation` + `tools` | 定时任务/自动检查/更新/FL 补丁/WebLink/KV；统一调度器生命周期与任务记录 |
| `handler/fleet_handler.go`、`service/fleet`、`cmd/agent`、`internal/agent` | `fleet` + `agent` | Agent 注册/认证/能力协商；共享领域服务接口；远程 Runtime/LuaJIT/玩家操作协议；避免双实现漂移 |
| `handler/container_handler.go`、`service/container`、`handler/system_handler.go`、`handler/ai_handler.go`、`aicontrol`、`handler/openapi_handler.go`、`handler/dst_api_handler.go` | `system` + `container` + `integrations` | 诊断/容器状态/大厅代理；AI/MCP 工具改为只读 + 显式授权写操作；OpenAPI 2 规范导出 |
| `internal/config`、`database/sqlite.go`、`middleware/{idempotency,request,error}.go`、`pkg/{context,response,validate,utils}`、`service/operation` | `platform` | 统一配置加载/校验、数据库与迁移、日志、错误/响应、校验、幂等、任务、锁、SSE、文件、进程、时间/分页辅助 |

### 2.5 前端全量重构范围

- 现有 `dst-manage-web/src/pages` 下约 50 个页面/子目录（含 `NewEditor`、`NewEditor2`、`Ad`、旧 `Home/*`、`Panel/*`、`Level2`、`Tool/*` 等）全部按新信息架构重写或删除，不保留旧页面组件；仅迁移可复用的纯工具函数（`utils/dst*`、日期/数字格式化）与翻译词条。
- 现有自研 `src/lib/query.ts`、`src/lib/http.ts` 请求/缓存层、`src/store/*` 状态结构与 `layout` 导航全部重写；API 层按 v2 资源重新生成/重写 Zod schema 与客户端。
- 现有样式系统（`tokens.css`、`motion.css`、CSS Modules）只保留设计变量文件并重建；旧模块级 CSS 随页面删除。
- 依赖审计：移除未使用/重复依赖（如不再使用的 UI/工具库、旧路由/旧编辑器引用），保留必要依赖；构建、测试、代理配置重写。
- 旧路由原址保留或重定向到新路由（附录 A），旧页面代码在切换完成后删除。

---

## 3. 目标架构

### 3.1 总体原则

- **服务端是事实来源**：玩家状态、世界状态、LuaJIT 状态、操作结果由后端产出；前端不做命令拼接与日志解析。
- **类型化契约**：Go 结构体 → HTTP JSON → Zod schema → TS 类型；新增/改动接口必须有 schema 测试。
- **长操作异步化**：安装/更新/回滚/重启/世界创建等返回任务，通过 `JobService` + SSE 推送进度；短操作（切换配置）同步返回并带 `restartRequired`。
- **推送优先、轮询降级**：实时数据走单条 SSE 连接；失败/不支持环境降级为低频轮询并显示连接状态。
- **危险操作必须可确认、可审计**：确认等级由服务端动作元数据定义；审计记录操作者、目标、参数、结果。

### 3.2 前端目标架构

```
dst-manage-web/
├── index.html
├── vite.config.ts                # base:/, dev proxy 指向本地后端（环境变量控制）
├── src/
│   ├── app/
│   │   ├── providers/            # QueryClient / Theme / I18n / Feedback / Realtime
│   │   ├── router.tsx            # 路由与旧地址重定向
│   │   └── queryClient.ts
│   ├── layouts/
│   │   ├── AppShell.tsx          # Sidebar + Topbar + Content
│   │   ├── Sidebar.tsx
│   │   ├── Topbar.tsx            # 房间/世界上下文、全局任务、连接状态、语言/主题/用户
│   │   └── CommandPalette.tsx    # Ctrl/Cmd+K
│   ├── features/
│   │   ├── rooms/                # 房间概览、cluster.ini、访问控制、启动控制
│   │   ├── worlds/               # 世界列表/详情/配置/生成/地图/日志/控制台
│   │   ├── players/              # 在线、详情、动作面板、批量、历史、背包
│   │   ├── monitor/              # 世界监控、人物监控、事件流、告警
│   │   ├── luajit/               # 状态、版本、安装/更新/回滚
│   │   ├── mods/ backups/ logs/ system/ fleet/ tools/
│   │   └── dashboard/
│   ├── entities/                 # 领域模型：world/player/job/luajit/event schemas
│   ├── shared/
│   │   ├── api/                  # http.ts, validated clients, sse.ts
│   │   ├── ui/                   # 设计系统组件
│   │   ├── hooks/
│   │   ├── lib/                  # formatting, dst, feedback
│   │   └── i18n/
│   ├── styles/tokens.css, motion.css, base.css
│   └── main.tsx
```

技术取舍：
- **服务端状态**：`@tanstack/react-query` v5；`staleTime` 按域设置；世界状态通过 SSE 事件 `setQueryData` 增量更新；变更通过 mutation + 失效。
- **客户端状态**：Zustand 仅保存主题、语言、侧边栏折叠、监控偏好；路由筛选条件放 URL 查询参数。
- **路由**：继续使用 `HashRouter`（路由位于 `#` 后，无需服务端 SPA fallback）；路由级 `lazy()` + Suspense。
- **样式**：Ant Design 6 token + CSS 变量 + CSS Modules；不引入第二套原子类体系。
- **图表/编辑器**：ECharts、Monaco 保持按路由动态加载（已有 manualChunks，继续细化）。

### 3.3 后端目标架构（全量重构）

**分层与目录**（保留 Handler → Service → Model 命名规范，新增平台层与 worker 层）：

```
cmd/
├── server/                     # 面板服务入口：加载配置 → 迁移 DB → 组装 App → 启动 HTTP/Worker
└── agent/                      # 远程节点 Agent 入口：复用领域服务与协议层
internal/
├── app/                        # 组合根与生命周期（替换当前单体 internal/api/app.go）
│   ├── app.go                  # NewApp / Start / Stop / Router 注册
│   ├── dependencies.go         # 按领域分组构造依赖并注入
│   └── lifecycle.go            # HTTP、后台 worker 的有序启动/优雅关闭/就绪探针
├── api/
│   ├── router/                 # v2 路由注册与 v1 兼容适配路由
│   ├── handler/                # 薄 Handler：参数绑定 → Service → 响应；不写业务逻辑
│   └── middleware/             # 认证、请求ID、日志、恢复、幂等、限流、安全头
├── platform/                   # 跨领域基础设施（无业务逻辑）
│   ├── config/                 # 配置结构、默认值、校验、环境覆盖
│   ├── database/               # SQLite 打开、PRAGMA、版本化迁移、事务辅助
│   ├── errors/                 # 领域错误、错误码、HTTP 映射、包装/展开
│   ├── response/               # 统一响应/分页/错误输出
│   ├── validate/               # 通用字段/安全名校验、分页参数
│   ├── auth/                   # 会话、密码、白名单 IP、权限点（预留）
│   ├── jobs/                   # Job 持久化、进度 detail/字节、取消、订阅
│   ├── locks/                  # 进程内租约 + 进程间文件锁（安装根/运行时）
│   ├── sse/                    # SSE Hub、订阅、重放、心跳、慢客户端淘汰
│   ├── events/                 # 内部领域事件总线（采集/任务/监控/UI 统一）
│   ├── paths/                  # DST 路径解析、数据目录、缓存目录（替换 archive/dstPath 分散逻辑）
│   ├── process/                # 子进程/命令队列/进程扫描（screen/tmux/Windows/container）
│   └── fsutil/                 # 原子写、copy、zip 安全解包、临时文件清理
├── model/                      # GORM 持久化模型（按领域拆分文件，保留历史表兼容）
├── service/                    # 业务领域（一领域一包，内部可拆 multiple files）
│   ├── auth/ room/ world/ runtime/ luajit/
│   ├── player/ playerops/ playerstate/ playerinventory/ playerlog/ statistics/
│   ├── monitor/ collect/ logs/
│   ├── mods/ backup/ savehealth/ automation/ fleet/ integrations/ system/
│   └── ...
├── worker/                     # 后台组件：collector、monitor sampler、schedule、autoCheck、backup snapshot
├── agent/                      # Agent HTTP 协议、能力声明、远程操作执行
└── pkg/                        # 仅保留真正的无状态小工具（时间/格式化等）
```

**依赖规则**：
- `api/handler` 只依赖 `service` 接口与 DTO；`service` 依赖 `platform` 与 `model`；`platform` 不依赖任何业务包。
- 领域之间通过显式接口/领域事件协作，禁止循环依赖；禁止在 Handler 中直接读文件/起进程/写 SQL。
- 组合根 `internal/app` 是唯一允许同时引用全部领域的位置；背景 Worker 由 app 统一 Start/Stop，禁止 service 自行启动 goroutine/定时器。
- 保留构造函数注入、无全局变量、`context.GetClusterName` 风格请求上下文（升级为显式 `RequestScope`：cluster/room、world、operator、requestID）。
- 平台能力统一：所有文件写走 `fsutil`（原子写、权限、清理），所有进程走 `platform/process`，所有长操作走 `platform/jobs`，所有锁走 `platform/locks`。

**后端领域模块与职责**：

| 领域 | 主要职责 | 关键接口/契约 |
|---|---|---|
| `auth` | 初始化、登录/登出、用户信息、改密、白名单 IP、会话；公开路径白名单 | `/auth/*`、`/init`、`/user` |
| `room` | 房间/集群配置（`cluster.ini`、token、端口、模式）、管理员/白名单/黑名单、房间总览、健康检查、加入信息 | `/room/*` |
| `world` | 世界列表/CRUD、`server.ini`/`leveldataoverride.lua`/`modoverrides.lua` 读写校验与差异、预检、模板/预装、地图、存档摘要 | `/worlds/*` |
| `runtime` | DST 安装目录、进程生命周期（start/stop/restart/start-all/stop-all）、每世界 `runtimeMode`、命令队列与限速、控制台审计、日志流、系统信息流、游戏更新/安装、触发式修复 | `/runtime/*`、`/worlds/:uuid/actions` |
| `luajit` | 参考实现重写：包目录/缓存/校验/依赖/事务安装/恢复/安装锁/任务/模式/修复 | 第 6 章接口 |
| `player` / `playerstate` | 结构化快照、在线列表/详情、实时状态；只读存档背包 | `/players/*`、`/players/:kuId/inventory` |
| `playerops` | 类型化动作目录、参数校验、Lua 模板生成、执行队列、批量、确认等级、结果、审计/历史 | 第 7 章接口 |
| `playerlog` / `statistics` | 玩家事件日志分页/删除/过滤；活跃/死亡/登录/角色/重开统计 | `/player-logs/*`、`/statistics/*` |
| `monitor` / `collect` / `logs` | 多世界日志采集、事件解析、Monitor Hub/SSE、世界/玩家采样器、告警、世界日志流 | 第 8 章接口 |
| `mods` | 目录/搜索/安装/更新/诊断、模组文件/modinfo/UGC/ACF、模组下载修复；拆分巨型 Handler；长操作任务化 | `/mods/*` |
| `backup` / `savehealth` | 备份 CRUD/上传/下载/恢复、快照计划、存档健康检查；恢复前运行态保护与备份 | `/backups/*`、`/save-health` |
| `automation` | 定时任务、自动检查、自动更新、FL 补丁、备份快照调度；统一由 app/worker 管理生命周期 | `/tasks/*`、`/auto-check/*`、`/fl-patch/*` |
| `fleet` / `agent` | Agent 注册/更新/检查、能力协商、远程操作转发、传包凭据；与本地共享领域接口 | `/fleet/agents/*`、Agent 协议 v2 |
| `container` | Docker/All-in-One 容器状态/日志/动作；只读优先、危险动作确认 | `/container/*` |
| `integrations` | AI/MCP 工具（只读或显式授权写操作）、OpenAPI 导出、大厅/服务器列表代理、WebLink、KV | `/ai/*`、`/mcp`、`/openapi.json`、`/web-links/*`、`/kv/*` |
| `system` | 版本/诊断/依赖状态/就绪探针/任务/租约/数据库/worker 状态 | `/system/*` |

**运行时抽象与多目标**：
- 定义 `RuntimeTarget`（本地 `local` / 远程 Agent）与 `Installation`（DST 安装目录/模式）抽象，所有 `runtime` 与 `luajit` 操作接收 `targetId/installationId`（单节点默认 `local/default`）。
- `runtime` 的进程启动、停止、命令执行、进程扫描、文件锁通过接口抽象；Linux（screen/tmux）、Windows、容器驱动分别实现；Agent 侧复用同一接口与领域服务。
- 集群/房间上下文采用 `RoomResolver`：本期默认单房间，接口与前端按多房间设计；采集器/Worker 按房间注册而非硬编码。

**组合根生命周期**：
- `NewApp(cfg, db)`：仅构造依赖与路由，不启动后台任务；`App.Start(ctx)` 按顺序启动 worker（collector → monitor sampler → schedule → autoCheck → backup snapshot），`App.Stop()` 逆序取消并等待；HTTP 服务注入健康/就绪状态（`/healthz`、`/readyz`）。
- 启动时先完成迁移和中断任务对账，再放行写请求与定时任务。`internal/api` 保留入口所需的生命周期接口，`internal/app` 承担装配；路由子包不反向依赖组合根。

```mermaid
flowchart TB
  subgraph FE[Frontend]
    UI[Pages / Features]
    Q[TanStack Query]
    RT[Realtime Client]
  end
  subgraph API[API Layer]
    V2[/api/v2 handlers/]
    V1[/api legacy adapter/]
    MW[Auth / Idempotency / RequestID / RateLimit]
  end
  subgraph DOMAIN[Domain Services]
    ROOM[room/world]
    RUNTIME[runtime/game]
    LJ[luajit]
    PL[player/playerops/playerstate]
    MON[monitor/collect/logs]
    MOD[mods/backups/automation/fleet...]
  end
  subgraph PLAT[Platform]
    JOBS[jobs]
    LOCKS[locks]
    SSE[sse/events]
    FS[paths/fs/process]
    DB[(SQLite/GORM migrations)]
  end
  DST[(DST servers + logs + files)]
  UI --> Q --> V2
  RT -->|SSE| SSE
  V2 & V1 --> MW --> ROOM & RUNTIME & LJ & PL & MON & MOD
  ROOM & RUNTIME & LJ & PL & MOD --> JOBS & LOCKS & FS & DB
  MON --> SSE
  COLLECT[collector] --> MON
  COLLECT --> DST
  RUNTIME --> DST
  LJ --> DST
  PL --> DST
  FS --> DST
```

### 3.4 API v2 契约与 v1 兼容层

**版本与范围**
- 新前端业务 HTTP 请求只访问 `/api/v2/*`。第 5–9 章写完整路径，`:uuid` 表示 Gin 参数，导出规范时写为 `{uuid}`。旧 `/api/*`、`/backup/restore`、`/mcp` 等按第 9 章迁移；`/healthz`、`/readyz` 是探针，不拼 API 前缀。
- 先评审每个方法的路径、权限、请求 DTO、成功/错误示例、幂等要求，再由 Handler 和前端 Zod 测试消费同一组样例。`/api/v2/openapi.json` 使用 Swagger 2.0，包含参数、定义、逐状态响应与示例；用说明/扩展记录 Cookie 会话和 SSE 帧，不能用路由列表代替契约。CI 比对实际路由、规范和样例，有遗漏或不兼容变化则不切换。

**JSON 响应**（分别为创建、受理和拒绝示例）

```json
{"code":201,"msg":"success","data":{"id":12},"requestId":"req-01"}
```

```json
{"code":202,"msg":"accepted","data":{"jobId":42},"requestId":"req-02"}
```

```json
{"code":409,"msg":"世界正在运行，无法安装 LuaJIT","data":null,"errorCode":"ERR_GAME_RUNNING","details":{"worlds":["Master"]},"requestId":"req-03"}
```

- `code` 等于 HTTP 状态；200 为同步完成，201 为已创建，202 **只表示已受理**。`data` 为对象或 `null`；列表放 `data.items`，分页增加 `total/page/pageSize/totalPages`，从第 1 页开始。DTO 用 camelCase、RFC3339 时间。下载、SSE、规范原文、探针及 MCP 按各自协议返回，不套业务 JSON。
- 错误按稳定 `errorCode` 翻译，`details` 携带字段错误或冲突目标。400 请求格式、401 未登录、403 无权限、404 不存在、409 状态冲突、412 版本过期、422 业务校验、429 限流、5xx 服务失败。`requestId` 用于定位，不用 `msg` 做分支。
- 登录、首次初始化与探针按方法和路径显式公开；初始化完成后拒绝重复初始化。其余面板业务请求及 SSE 使用同源会话，写请求校验来源与 CSRF；Agent 传包凭据与浏览器会话分离。登录、控制台、玩家操作、上传分别限流。

**写入与任务**

1. 危险操作和长任务要求 `Idempotency-Key`。客户端每次操作意图生成一次，网络结果不明时保留原键；参数或目标变更必须重新确认并换键。鉴权后按操作者、房间和键查重，比对方法、规范路径、查询及请求内容摘要。相同请求重放原受理结果（含同一 `jobId`）；同键异参或尚在受理返回 409，不重复执行。完成后保留 24h，处理中不得因过期重新入队。
2. 在同一数据库事务内创建 `pending` 任务并保存幂等受理结果，提交后才返回 202。工作进程从持久记录领取，`running` 后进入 `succeeded`、`failed` 或 `cancelled`；终态不可覆盖。`GET /api/v2/jobs/:id` 是结果依据，包含阶段、进度、是否可取消、结果或错误；`job` 事件只是通知。
3. `POST /api/v2/jobs/:id/cancel` 只请求取消排队或支持中断的阶段，进入文件提交阶段返回 409。客户端关页、请求中止或 SSE 断开不等于取消。重启后根据事务日志、实际进程或节点回执对账；无法确认的标记 `interrupted`，保留证据并阻止自动重放，核实后才允许人工重试。
4. 房间配置、世界配置与名单读取返回 `ETag`，写入要求 `If-Match`。持锁后重新比对文件版本再提交；缺少条件返回 428，版本过期返回 412。前端保留草稿并展示最新差异，不静默覆盖。预检不替代执行前校验。

**实时连接**：每个已登录标签页共用 `GET /api/v2/monitor/stream`（包含系统指标）；仅日志页另开 `GET /api/v2/worlds/:uuid/logs/stream`，提供最近 N 行和增量。监控主题、游标、丢失恢复和轮询规则只在第 8.2 节定义。

### 3.5 后端全量模块重构详规

#### 3.5.1 平台层
- **配置**：强类型配置结构 + 启动校验（端口、数据目录、Agent token、目录可写、LuaJIT 目录/代理开关）；支持环境变量覆盖（`DST_ADMIN_*`）；配置变更仅通过重启生效并输出诊断。
- **数据库与迁移**：继续 SQLite/GORM；迁移从“仅 AutoMigrate + CREATE INDEX”升级为版本化迁移（`schema_migrations` 表 + 顺序 SQL/Go 迁移函数，启动时事务执行）；保留旧表名/列兼容；按第 3.6 节生成一致性备份；启动失败禁止静默丢数据。测试使用旧库 fixture 校验升级路径。
- **错误与响应**：`platform/errors` 定义 `AppError{HTTPStatus, Code, ErrorCode, Message, Details, Cause}`；Service 返回领域错误，Handler 统一映射为 v2 响应；禁止 Handler 手写 `ctx.JSON(200,{code:500})`。
- **认证/账户**：统一会话与用户；密码使用现有哈希策略升级；登录/初始化限流；session 存储若需多实例后续可替换；保留白名单 IP 直登但加审计。
- **任务系统**：`platform/jobs` 持久化 Job（扩展阶段/字节/detail/操作者/target），提供创建、进度、完成、失败、取消、列表、查询、订阅；后台 Job 使用 context + 超时；启动时对账并隔离结果不明的 Job；所有长操作统一接入。
- **锁**：`platform/locks` 同时提供进程内 lease（现有 `LeaseManager` 增强）与跨进程文件锁（Linux flock/Windows LockFileEx）；统一锁键：`cluster:<id>:runtime`、`world:<uuid>`、`installation:<id>`、`luajit:<target>:<installation>`；按安装根 → 房间 → 世界（按 UUID 排序）→ 领域锁获取，逆序释放；设置等待上限和占用诊断。游戏启停、更新、安装与恢复必须共享同一安装根锁，不能各自只持领域锁。
- **SSE/事件**：`platform/sse` Hub（topic、订阅、环形缓冲、重放、慢客户端处理、心跳、指标）；`platform/events` 进程内事件总线连接 collector/jobs/luajit/monitor。
- **文件/进程**：所有 DST 文件访问走 `platform/paths` + `platform/fsutil`（`safeParent`/原子写/临时清理/ZIP 安全解包）；所有 screen/tmux/Windows/container 命令走 `platform/process`（超时、输出限制、命令队列、审计）。
- **可观测性**：结构化日志（requestId、operator、cluster、jobId）、HTTP 指标、worker 状态、`/healthz`/`/readyz`、`/api/v2/system/diagnostics`。

#### 3.5.2 房间、世界与 Runtime
- 房间配置：`cluster.ini` 解析为强类型 DTO + 字段校验 + 差异预览 + 保存前备份；token 默认掩码；管理员/白名单/黑名单使用同一通用名单服务（校验/去重/导入导出/审计）。
- 世界管理：`level.json` 迁移为受控结构（保留现有字段并增加 `runtimeMode`、`lastRuntimeMode`）；世界创建/删除/清理全部走预检 + Job；删除、清理、覆盖恢复前强制完成可验证备份；端口/目录/UUID/主世界约束统一校验。
- Runtime：启动参数统一构建器（Linux screen/tmux、Windows CLI、容器），支持每世界运行模式与 `-lua_vm_type`；启动前钩子（配置/脚本文本同步、版本标记）内聚到 service；重启编排为 stop→wait→start Job；命令队列按世界串行并限速；控制台记录操作者与结果。
- 日志/系统信息：日志查询/下载/流统一到 `logs` 领域；SSE 连接管理统一；移除 Handler 内直接读文件/控制 ticker 的实现。

#### 3.5.3 人物、模组、备份、自动化与 Fleet
- 人物：见第 7 章（快照/动作/审计）；`playerinventory` 继续只读存档解析，但返回统一 DTO；玩家日志/统计查询走 v2 分页契约；新增玩家操作/事件历史查询。
- 模组：将 `mod_handler.go` 按资源拆分（搜索/目录/安装更新/诊断/文件/UGC/Acf/修复）；安装/更新/修复走 Job；写文件/下载前置校验与锁；错误统一。
- 备份：备份恢复需校验世界停止（或先停止）、解压安全、冲突处理、失败回滚；上传/下载流式处理与大小限制；快照计划并入 worker；存档健康检查返回结构化 issues（可定位/可修复）。
- 自动化：定时任务调度唯一入口 worker；任务执行写 OperationJob/日志；autoCheck 与 update/flpatch 共享 runtime/安装能力；禁用/启用与配置变更审计；触发器和手动动作统一队列。
- Fleet/Agent：Agent 协议 v2 定义能力声明（runtime/game/console/luajit/player-ops/backups）、操作 ID、幂等键、租约/fencing、超时与结果确认；主服务与 Agent 复用同一 service 实现；传包使用短时单包 token；远程节点离线不自动回退到其他节点；旧 Agent 能力不足时明确拒绝。

#### 3.5.4 系统与集成
- 容器：状态/日志/动作只封装运行时能力，不重复业务逻辑；危险动作需确认并审计。
- AI/MCP：工具目录明确只读/写权限；写操作需显式授权与审计；直接复用 playerops/runtime/luajit 服务，不允许工具拼 Lua；MCP 与 REST 共享错误模型。
- OpenAPI/大厅代理/WebLink/KV：OpenAPI v2 导出；大厅代理限制目标域名/超时/响应大小；WebLink/KV 增加长度与并发写入校验；全部接入 v2。

### 3.6 数据模型、文件边界与迁移

**数据归属原则**
- DST 配置文件（`cluster.ini`、`level.json`、`server.ini`、`leveldataoverride.lua`、`modoverrides.lua`、模组目录、存档、日志）仍是游戏事实来源，由领域 service 通过 `platform/paths` 管理；SQLite 存面板状态（用户、任务、审计、事件日志、统计、模组元数据、备份快照、KV、Fleet）。
- 领域 DTO 与 GORM 模型分离；历史表保留列名映射，v2 API 不直接暴露 model JSON 字段。

**模型变更（均为增量迁移，不 DROP 旧表）**
| 模型/存储 | 变更 | 说明 |
|---|---|---|
| `OperationJob` | 增加 `Stage`、`CurrentBytes`、`TotalBytes`、`Detail`、`Operator`、`ErrorCode`、`TargetID/InstallationID` | 进度阶段/字节、任务审计；旧字段保留 |
| `IdempotencyRecord` | 现有 `key` 唯一约束不变；v2 以作用域与客户端键生成带版本前缀的内部键，新增请求摘要、任务关联 | 区分 v1 存量键；不保存明文敏感请求，重放时仍校验当前权限 |
| `PlayerOperation`（新增） | operator、cluster、world、kuId、steamId、name、action、params JSON、reason、confirm、requestId、jobId、status、errorCode、message、before/after JSON、durationMs、createdAt；索引 `(cluster_name, ku_id, created_at)`、`(action, created_at)`、`(operator, created_at)` | 类型化玩家操作/名单管理历史、幂等与审计；敏感字段按需脱敏 |
| `AuditLog`（新增可选） | 通用危险操作审计（配置变更/备份恢复/世界删除/LuaJIT/模组） | 或复用各领域记录；建议统一，便于全局审计查询 |
| `level.json`（文件） | `Item` 增加 `runtimeMode`、`lastRuntimeMode` | 每世界模式持久化；兼容旧 `Bin` 读取映射 |
| `dstConfig` | 保留 `Bin`（兼容旧配置/回退），新增/转向世界级 `runtimeMode` | 启动时不再以 `Bin` 决定 LuaJIT 文件替换 |
| 现有事件表（`PlayerLog/Spawn/Connect/Regenerate/ConsoleRecord`） | 多世界采集记录增补可空 `worldUuid` 与来源标识，复用已有世界字段时由 DTO 映射；旧记录来源未知，不强填 Master | 采集器多世界化后继续写；新增清理策略/索引按需 |
| `LuaJIT` 安装/缓存 | 文件系统：`dataDir/luajit-releases/<sha>.zip` / `<sha>.json`、事务目录、元数据/history | 不引入新 DB 表；元数据文件 0600 |
| 任务/事件/指标 | SQLite 持久化任务与审计；监控指标/事件重放用内存环形缓冲 | 避免高频写库；设置保留策略 |

**迁移与回退顺序**

1. 按 `cfg.GetDbPath()`、`DataDir/dst_config` 和实际集群目录定位数据。进入维护状态，暂停调度、采集和新写入，排空任务，记录版本、待处理 Job、文件清单与校验值。备份配置、名单、`level.json`、各世界 INI/Lua、涉及改写的存档和安装元数据；敏感文件随备份限制访问。
2. [SQLite 初始化](../internal/database/sqlite.go)启用了 WAL。使用 SQLite 一致性备份机制，或确认所有写入方已停止、检查点成功并关闭全部连接后再复制；不能在线只拷主库。独立打开备份执行 `PRAGMA integrity_check`，核对关键表行数与最新记录；空间不足或备份不可读则中止。
3. 在旧 `AutoMigrate` 改写库之前进入版本化迁移。空库建立基线；无版本表的旧库先识别表列和索引；高于当前支持版本的库拒绝写入。逐版事务更新结构和版本号，检查外键、行数、索引；重复启动不得重复导入或改写配置。
4. SQLite 与文件系统没有共同事务。文件变更先暂存、记录原文件及阶段、原子替换并回读；中断后按记录恢复或完成，再开放写入。保留 `levelList[].file`（世界 UUID/目录名）、`name`、`runVersion`、大写 `Version` 与未知字段；模式映射见第 6.3 节。验证自定义世界、旧名单、空库、带 WAL 最近写入的旧库和中断重启。
5. **优先回退页面**：撤回新 `dist`，保留兼容后端与新数据。必须降级后端时，先停写并另存切换后的数据，确认旧版能解释当前库、配置和安装布局；不能解释则在隔离目录恢复同一备份批次，核对切换后的新增写入并完成补录或取得明确损失确认后再切换。禁止直接覆盖线上库或混用不同批次的 WAL、配置和存档。

---

## 4. 设计系统与交互规范

### 4.1 信息架构与新导航

| 一级导航 | 路径 | 二级/内容 |
|---|---|---|
| 总览 | `/dashboard` | 房间状态、世界状态、在线人数、告警、运行中任务、快捷操作 |
| 房间 | `/room`（旧 `/world/cluster`、`/home/clusterIni` 重定向） | 基础配置、访问控制（管理员/白名单/黑名单）、启动控制、房间健康、初始化引导 |
| 世界 | `/worlds`、`/worlds/:uuid/:tab` | 世界列表；概览/配置/世界生成/模组/地图/日志/控制台/备份 |
| 玩家 | `/players`、`/players/logs`、`/players/inventory` | 在线玩家、人物详情与动作、操作历史、玩家日志、背包快照 |
| 监控 | `/monitor` | 世界监控、人物监控、事件时间线、告警规则 |
| 模组 | `/mods`、`/mods/add/:modId` | 模组搜索/安装/更新/诊断 |
| 存档 | `/backups` | 备份列表、快照、恢复、存档健康 |
| 系统 | `/system/*` | LuaJIT2、容器运行时、系统诊断、定时任务、自动检查、Fleet、外观/语言、Web 链接 |
| 工具 | `/tools/*` | TooManyItemsPlus、自定义命令编辑、预装模板、地图生成 |

设计决策：
- 顶栏提供**房间/世界上下文选择器**（当前单集群显示当前房间；多房间模型时自然扩展），以及全局任务中心入口、SSE 连接状态、通知铃铛。
- `/panel` 默认重定向到 `/room` 的启动控制区，其他 Tab 见附录 A；`GameOperator` 的启动/停止归入房间与世界，`RemoteControl` 作为世界详情页的控制台 Tab，`OperationJobs` 提升为顶栏全局任务抽屉。
- 旧路由全部保留重定向表（附录 A）。

### 4.2 视觉 Token

- 方向：**克制的深色优先控制台 + 清晰浅色模式**；中性表面分层（背景/卡片/浮层），状态色语义明确，DST 主题色仅作为强调色（不整页染色）。
- 必须在 `tokens.css` 中统一定义并映射到 Antd token：
  - 表面：`--surface-0/1/2/3`、`--border-subtle/strong`、`--text-primary/secondary/muted`
  - 语义：`--accent`、`--success`、`--warning`、`--danger`、`--info`，以及图表序列 `--c1..--c6`
  - 尺寸：`--space-1..8`（4/8/12/16/20/24/32/48px）、`--radius-sm/md/lg`（6/10/14）
  - 层级：`--shadow-sm/md/lg`；`--z-dropdown/drawer/modal/toast`
  - 动效：`--motion-fast: 120ms`、`--motion-base: 180ms`、`--motion-slow: 280ms`、`--ease-standard: cubic-bezier(.2,0,0,1)`
- 字体：系统 UI 栈 + 等宽字体用于 KuId/路径/日志/Lua；数字使用 `tabular-nums`。
- 对比度：正文 ≥ 4.5:1，状态文字不单靠颜色（同时有图标/文案）。

### 4.3 布局

- **桌面 ≥1200px**：左侧栏 232px（折叠 64px）+ 顶栏 56px；内容最大宽度 1480px，监控/日志/代码编辑使用 fluid。
- **平板 768–1199px**：侧栏默认折叠为图标栏；卡片两列；表格允许横向滚动。
- **手机 <768px**：顶栏精简 + 底部/抽屉导航；表格切换为卡片列表；Drawer 全屏；危险确认按钮固定底部。
- 页面骨架统一：`PageHeader`（标题、说明、面包屑、主操作、次要操作）→ 内容区；加载用骨架屏（保持布局稳定），错误用 `ErrorState`（可重试），空态带下一步指引。

### 4.4 组件清单（新增/重构）

| 组件 | 用途 |
|---|---|
| `AppShell` / `Sidebar` / `Topbar` | 统一布局、折叠、移动端抽屉、全局状态 |
| `RoomWorldSwitcher` | 房间/世界上下文选择，显示运行状态与在线数 |
| `StatCard` / `MetricSparkline` / `ResourceGauge` | 指标卡片与趋势微型图 |
| `StatusPill` | 运行/停止/告警/任务状态，带脉冲点 |
| `DataTable` | 统一分页、排序、列设置、空态、移动端卡片降级 |
| `ConfirmAction` | 按 `risk: low\|medium\|high` 渲染确认文案、输入确认（删除类）、影响范围 |
| `JobProgressDrawer` | 全局任务列表与单个任务步骤进度/日志/结果 |
| `CodeEditor` | Monaco 封装：Lua 语法、格式化、校验错误、差异对比、只读/可编辑 |
| `PlayerVitals` | 生命/饥饿/理智/温度/潮湿进度与阈值着色 |
| `InventoryGrid` | 装备 + 背包 + 容器物品栅格 |
| `Timeline` | 事件时间线（加入/离开/死亡/复活/控制台/任务） |
| `ConnectionIndicator` | SSE 已连接/重连中/降级轮询 |
| `CommandPalette` | Ctrl/Cmd+K 快速跳转世界/玩家/动作/页面 |

### 4.5 交互与反馈原则

- **加载**：首屏骨架；刷新保留旧数据并显示细进度条（不闪烁、不清空）；按钮 pending 禁用并防重复提交。
- **错误**：字段级错误就近展示；接口错误映射为可读中文/当前语言 + 请求 ID；可重试操作给重试按钮；危险失败必须保留弹窗上下文。
- **危险操作分级**：`low` 直接执行；`medium` 弹确认（列出影响世界/玩家）；`high` 需输入目标名称/世界名确认，并在可回滚时提示先备份。
- **乐观更新**：仅用于开关（如模式切换、静音）且失败回滚；进程启停、世界增删、人物状态修改不做乐观更新，等待任务/接口确认。
- **键盘**：`Ctrl/Cmd+K` 命令面板；`Esc` 关闭 Drawer/Modal；表格/列表焦点可见；Drawer 焦点捕获。
- **编辑冲突**：后台刷新只更新无修改的表单；有草稿时提示版本变化，保留本地内容并允许比较差异。切换房间、世界、路由或关闭编辑器时检查未保存修改；保存失败不清空表单，保存成功回读新版本再清除草稿。
- **状态优先级**：首次失败显示整页错误；已有数据刷新失败保留内容并标注最后成功时间。未知、零值和空集合分开显示；无法确认运行状态时禁用依赖该状态的写操作，保留诊断和停止入口。

### 4.6 动效系统

- 原则：只动画 `transform/opacity/filter`；不阻塞输入；刷新数据不触发整页动画；尊重 `prefers-reduced-motion`（已存在全局规则，保留并扩展）。
- 具体：
  - 路由切换：淡入 + 4px 上移 180ms；同页 Tab 切换 120ms 淡入。
  - 列表/卡片进入：`motion-stagger`，每项 24ms，最多前 6 项延迟。
  - Drawer：右侧滑入 240ms + 遮罩淡入；Modal：缩放 0.98→1 + 淡入 180ms。
  - 状态点：仅 `running/pending` 允许 1.2s 柔和脉冲；`reduced-motion` 下静止。
  - 数字：指标值变化 240ms 过渡（纯数字内容，不重排布局）。
  - 进度：任务进度条 200ms 线性；图表首次绘制 400ms，后续实时更新关闭动画避免抖动。
  - 骨架屏：统一 shimmer 1.2s；避免多个不同速度造成视觉噪声。

### 4.7 可访问性

- 所有图标按钮必须有 `aria-label`；表单字段有 label 与错误关联；状态不只依赖颜色；Focus ring 使用 `--accent` 2px；Drawer/Modal 焦点陷阱与关闭恢复；表格支持键盘浏览。

---

## 5. 页面重构详规

### 5.1 总览 Dashboard

- **目标**：一屏判断“房间/世界是否健康、谁在线、有没有需要处理的任务/告警”。
- **布局**：
  1. 顶行 KPI：房间状态、运行世界数、在线玩家数、今日事件/告警数、LuaJIT 模式与版本。
  2. 世界状态卡片（每个世界：运行态、CPU/RSS、在线数、天数/季节、启动/停止/重启、进入详情）。
  3. 告警与任务区（失败任务、低血量玩家、LuaJIT 可更新、存档健康异常）。
  4. 在线玩家/最近事件时间线（SSE 实时更新）。
  5. 快捷入口（启动全部、备份、更新 LuaJIT、打开控制台）。
- **数据**：`GET /api/v2/room/overview` + SSE `world/players/job/alerts`；首屏一次 REST 快照，SSE 增量。
- **验收**：SSE 断开显示“轮询模式”；点击卡片可直达对应世界/玩家；所有主操作有二次确认或明确反馈。

### 5.2 房间管理（`/room`）

- **房间配置**：`cluster.ini` 结构化表单（房间名、描述、密码、最大玩家数、游戏模式、PVP、端口、token 等），按字段分组；`cluster_token` 默认掩码，提供显示/复制；保存前展示变更差异与“影响：下次启动生效/需要重启”，并提示备份。后端增加字段级校验（端口范围、名称长度、必填）。
- **访问控制**：管理员/白名单/黑名单标签输入 + 批量粘贴 + 导入/导出；显示重复项、格式校验；操作记录。
- **启动控制**：启动全部/停止全部/重启全部；每个动作走 Job，展示阶段（准备配置 → 校验端口/目录 → 启动/停止进程）；并发时显示租约占用（`ERR_LEASE_BUSY`）。
- **房间健康**：存档健康（`GET /api/v2/save-health`）、目录/权限检查、端口冲突检测、LuaJIT 状态、游戏版本与更新状态；异常项可点击定位/修复。
- **加入信息**：房间名/端口/公网 IP（如配置）汇总卡片；分享默认不含密码，始终不含 token。
- **初始化引导**：首次使用 `/init` 后进入向导式 Checklist（检查游戏目录 → 配置房间 → 创建/确认世界 → 可选 LuaJIT → 启动）。
- **验收**：配置保存后二次读取一致；重启动作有进度和最终状态；无运行中世界时禁止“重启”给出清晰提示。

### 5.3 世界管理（`/worlds`、`/worlds/:uuid/:tab`）

- **世界列表**：卡片/表格切换；列：名称、UUID、类型（Master/Caves/自定义）、运行状态、端口、在线人数、CPU/RSS、模组数、最近保存；批量启动/停止；新建世界按钮。
- **新建世界向导**：
  - 选择模板（Master/Caves/自定义模板来自预装模板 `GET /api/v2/preinstall` 列表）；
  - 填写名称、UUID、端口（校验与已有世界及系统占用冲突）、是否主世界；
  - 生成 `leveldataoverride.lua`/`server.ini`/`modoverrides.lua` 预览；确认后创建（`POST /api/v2/worlds`），完成后跳转世界详情。
- **世界详情 Tab**：
  - **概览**：运行状态、资源指标、在线玩家、天数/季节、端口、启动/停止/重启、备份、清理存档（危险确认）、删除世界（高危险，要求输入世界名，备份验证成功后才删除）。
  - **配置**：`server.ini` 结构化表单 + `leveldataoverride.lua` 与 `modoverrides.lua` 的 Monaco 编辑器；保存前格式校验/差异；每个世界独立保存（`PUT /api/v2/worlds/:uuid` 或批量）。编辑器支持格式化（已有 lua-format/luaparse 依赖）。
  - **世界生成**：预装模板列表、应用模板（`POST /api/v2/preinstall`）并提示需要重新生成/新世界；展示模板说明。
  - **模组**：该世界 `modoverrides` 的模组列表/启停/配置，联动模组页面。
  - **地图**：生成/渲染地图（异步任务 + 进度）、查看已有地图；空态说明。
  - **日志/控制台**：实时日志（复用/统一 SSE 日志流）+ 高级控制台（危险区，带警告与审计）；按级别/关键词过滤、暂停滚动、复制、下载。
  - **备份**：该世界相关备份/恢复入口，删除、清理、覆盖恢复前展示备份范围和恢复点；备份失败不得继续。
- **验收**：创建/删除/清理均二次校验；运行中世界禁止删除/清理（服务端校验）；保存配置返回明确错误定位；所有长操作有 Job 进度。

### 5.4 玩家中心与人物操作（`/players`）

- **页面结构**：`/players` 顶部统计（在线/已知玩家/封禁数）+ 世界/状态/角色筛选 + 搜索（名称/KuId/SteamId）；Tab：**在线玩家**、**全部玩家（历史/离线）**、**操作历史**、**权限名单**（管理员/白名单/黑名单）。
- **在线玩家列表**：
  - 数据来自 `GET /api/v2/players/online`（可传 `world`，不传则合并所有运行世界并标注世界）；SSE `players` 事件实时更新。
  - 卡片/表格展示：角色头像与职业、名称、KuId（可复制/脱敏）、SteamId（权限内）、所在世界、存活天数、名单/状态标签（在线/离线/幽灵/无敌/管理员/白名单/黑名单）、生命/饥饿/理智摘要、快捷动作。
  - 搜索按名称/KuId/SteamId/角色；按世界/状态筛选；在线人数徽标；支持批量选择。
- **全部玩家（离线/历史）**：`GET /api/v2/players` 分页列表，按名称/KuId/SteamId/角色/名单状态/最后在线时间过滤；显示最后在线、最后角色/世界、IP（权限内）、封禁/白名单状态、历史入口。
- **人物详情 Drawer**：
  - 头部：头像、角色、名称、KuId/SteamId、世界/最后在线、天数、名单/状态标签。
  - **概览**：生命/饥饿/理智/温度/潮湿（数值、最大值、阈值颜色 <25% 红、<50% 黄）、是否幽灵/无敌、位置、sessionStartedAt、身份/名单状态。
  - **装备与背包**：手部/头部/身体装备；实时背包物品栅格；存档快照背包（`GET /api/v2/players/:kuId/inventory`）独立区块并标注“存档快照时间/session”，与实时状态区分。
  - **操作**：由 `GET /api/v2/players/actions` 元数据驱动，按组展示（状态/生命周期/位置/物品/角色/管理）；含参数表单、风险色、禁用原因、确认与 reason 输入。
  - **历史**：`GET /api/v2/players/:kuId/history` 合并事件（加入/离开/死亡/复活/操作/公告）与操作审计，支持类型/时间过滤、分页。
  - **权限**：当前管理员/白名单/黑名单状态，直接执行 moderation 动作或跳转权限名单管理。
- **操作结果**：单玩家动作展示“提交中 → 已确认/待核实/失败”及 `before/after`、错误码；批量/长动作进入任务抽屉；明确未执行的失败保留上下文可重试；批量显示逐玩家明细并支持只重试确定未执行的失败项。
- **批量操作**：勾选多玩家后出现底部操作栏，仅启用 `batchable` 动作（恢复状态、加满、踢出、杀死、复活、无敌、给予物品等）；确认框列出名单/世界/参数/风险与确认词要求。
- **管理动作**：`ban/unban/admin/whitelist` 完成联动踢出或名单写入并刷新状态；提示生效条件（下次连接/重载）；名单和踢出结果分别审计。
- **交互细节**：切换玩家不重新挂载破坏 hooks；Drawer 打开时订阅当前玩家，SSE 正常时不并行轮询，降级时每 5s 刷新；切换或关闭时取消旧订阅与请求，迟到结果不得覆盖新玩家；重开取最新；加载骨架保留布局；高风险确认不默认关闭。
- **验收**：收到已确认结果后 3s 内详情与列表一致；离线玩家的在线专属动作被拒绝，名单动作仍可用；批量部分失败时保留结果明细；`ban/unban/admin/whitelist` 与权限名单跨页一致；操作记录可在历史中查到操作者、参数、reason 与结果。

### 5.5 世界监控（`/monitor`）

- 世界卡片：运行状态、CPU%、RSS、VSZ、在线人数、天数/季节/阶段、运行时长、错误信息；Sparkline 展示最近 15 分钟 CPU/RSS/在线趋势；点击进入世界详情。
- 图表：在线玩家趋势、CPU/内存多世界对比（ECharts，按需加载）；时间范围 5m/15m/1h（内存环形缓冲）。
- 事件时间线：可筛选加入/离开/死亡/复活/生成/连接/控制台/任务失败；SSE 实时追加，最多展示 500 条，支持暂停自动滚动。
- 告警中心：未读告警、严重级别、触发时间、跳转世界/玩家；告警产生 toast + 铃铛计数。
- 降级：SSE 断开显示“轮询模式”，回退 `GET /api/v2/monitor/snapshot` 5s 轮询；重连追平后自动切回。

### 5.6 人物监控（`/monitor/players`）

- 网格卡片/表格：玩家、世界、职业、状态、生命/饥饿/理智缺口、体温/潮湿、在线时长/天数、最后更新时间。
- 排序/筛选：按最低生命、理智、饥饿、死亡/幽灵、世界、职业；仅显示有告警玩家。
- 阈值告警：生命 <25%、饥饿 <15%、理智 <15%、体温异常（按世界季节/环境设定阈值，默认 <0 或 >60）、死亡/幽灵、离线（从在线列表消失）。
- 实时详情与动作：卡片点击打开与玩家中心一致的详情 Drawer（复用组件与数据钩子）。
- 性能：SSE 批量更新按帧合并；每张卡片 memo；图表数据降采样；页面隐藏时停止图表动画并降低 UI 更新频率。

### 5.7 LuaJIT2 管理中心

详见第 6 章。入口位于 `/system/luajit`，总览与系统健康中显示状态徽标（未安装/已安装/可更新/不支持/更新中）。

### 5.8 其他页面

- **模组**：保留搜索/安装/更新；统一表格与空态；安装/更新走任务进度；诊断报告展示。
- **存档/备份**：列表分页/筛选、上传/下载/恢复（恢复高危险确认）、快照设置、存档健康报告。
- **玩家日志**：筛选器（名称/KuId/SteamId/角色/动作/IP）折叠在顶部，移动端卡片化，保留删除能力（危险确认）。
- **系统**：诊断、容器运行时、Fleet、定时任务、自动检查、Web 链接、外观与语言设置分组；移除与当前架构无关的旧页面。
- **清理**：删除/重定向未使用页面（`NewEditor`/`NewEditor2` 重复实现、`Ad`、旧 `Home` 组件）；所有旧路由保持重定向避免书签失效。

### 5.9 前端全量重构工程清单

**页面与组件处置（旧代码不迁移，只重写）**

| 旧页面/组件 | 处置 | 新归属 |
|---|---|---|
| `Login`、`Begin` | 重写 | `/login`、`/init`（新 AppShell 外独立布局） |
| `Dashboard` + 图表组件 | 重写（保留 ECharts 能力，重做数据/布局） | `/dashboard` |
| `Panel`（及 `GameOperator`/`RemoteControl`/`GameArchive`/`GameLevels`/`OS`/`OnlinePlayers`/`OpBtnGroup`/`OperationJobs`/`ServerLog`） | 拆分重写 | 分别归入房间、世界、玩家、监控、日志、全局任务抽屉；`/panel` 按 Tab 分流（附录 A） |
| `WorldOverview`、`WorldPlayers` | 重写 | `/monitor`、`/players`、`/room/access` |
| `Home/*`（ClusterIni、NameList、Adminlist/Whitelist/Blacklist、HiddenText、DstEomj） | 重写/合并 | `/room`（配置/访问控制）；DstEmoji 作为共享字体资源保留 |
| `Level2`、`Tool/*`（Assembly/Preinstall）、`NewEditor`、`NewEditor2` | 重写并合并 | `/worlds/:uuid/*` 与 `/tools/*`，删除重复编辑器 |
| `Mod/*` | 重写（保留业务表单字段） | `/mods/*`，拆分为列表/详情/安装/诊断/文件等 feature |
| `Backup/*`、`PlayerLog`、`System/*`、`Fleet`、`FlPatch`、`WebLink`、`DstServerList`、`Help`、`Github` | 重写并归入新导航 | 见 4.1 新导航；删除 `Ad` |
| `TooManyItemsPlus`、`CustomCommands`、`DstData`（地图） | 重写 | `/tools/toomanyitems`、`/tools/custom-commands`、`/worlds/:uuid/map` |
| `layout/*`、`routes.tsx`、`store/*`、`hooks/*` | 全部重写 | 新 `app/`、`layouts/`、`shared/`；仅逻辑工具按需迁移 |

**依赖与工程配置**
- 新增依赖：`@tanstack/react-query`（服务端状态/缓存/取消/乐观更新）；不再新增 UI 组件库或动画库，动效使用 CSS。
- 继续使用：`react`/`react-dom`/`react-router-dom`、`antd`/`@ant-design/icons`、`echarts`、`zod`、`zustand`、`i18next`/`react-i18next`、`dayjs`、`monaco-editor`、`lua-format`、`luaparse`、`react-js-cron`、`react-window`、`react-markdown`/`remark-gfm` 等确有页面使用的依赖。
- 删除/替换：自研 `src/lib/query.ts`；旧 `src/lib/http.ts` 被新 `shared/api/http.ts` 替换；未使用的 `@emotion/css`、冗余工具/旧页面依赖经扫描后移除；锁定 `pnpm-lock.yaml`。
- `vite.config.ts`：`server.proxy` 目标读取环境变量（默认 `http://localhost:8082`），移除硬编码公网 IP；`build.outDir = dist`；按 `react/antd/echarts/monaco/markdown/vendor` 分包；本地联调显式同步到 Go 工作目录 `dist/`，发布使用第 10.4 节的同一归档产物。
- 环境：`.env.example` 写明 `VITE_API_BASE`（默认空，使用同源）、`VITE_API_PROXY`；开发时前端 `pnpm dev` 通过同源代理访问本地 v2 后端，生产由 Go 静态服务。
- 路由：`HashRouter` 保持零配置部署；新路由全部 lazy 加载；未登录访问跳 `/login`；旧路径重定向见附录 A；404 页面重写。
- 请求层：`shared/api/http.ts` 返回 v2 统一响应，错误转换为 `ApiError{status,errorCode,message,details,requestId}`；自动附带 `Idempotency-Key`（写操作）与中止信号；Zod schema 集中在 `entities/*` 与 `shared/api/schemas`。
- 实时层：`shared/api/sse.ts` + `app/providers/RealtimeProvider` 管理单条监控 SSE，topic 分发、断线退避、`Last-Event-ID`、visibility 降频；日志页单独连接世界日志流；SSE 断开自动切换到降级轮询 hook。
- 表单与反馈：Antd Form 统一校验（客户端仅体验，服务端为最终校验）；全局 `App.useApp()` 消息/确认；危险操作统一 `ConfirmAction`；统一错误边界与 `requestId` 展示（可复制反馈）。
- 测试：保留 `node --test`，tests 命名 `*.test.mjs`，覆盖 Zod schema、SSE payload、错误映射、路由重定向工具、LuaJIT 状态机、告警阈值纯函数；不引入新测试框架。类型检查、lint、测试和构建分别执行，见第 10.4 节。
- 完成定义：旧页面目录删除或重定向完成；业务页面不直接调用 `fetch` 或拼接 API；JSON 与事件均经 Zod 校验，二进制下载单独处理；所有交互具备 loading/empty/error/disabled/确认状态；Lighthouse/键盘/移动端检查通过；i18n 五语 key 完整。

---

## 6. LuaJIT2 在线安装 / 更新专项设计

> 设计参考：[lcy0828/dst-admin-go](https://github.com/lcy0828/dst-admin-go)。下表描述待核对的参考行为，不是本仓库已有能力或实机验收结果。Phase 3 前记录参考提交、许可证、可再分发范围、构建来源及产物完整摘要；示例版本、大小和哈希不得作为信任依据。未通过来源和目标平台验证的包不得内置或列为推荐。

### 6.0 参考实现要点与本项目映射

| 能力 | `lcy0828/dst-admin-go` 实现 | 本项目适配方式 |
|---|---|---|
| 安装对象 | Runtime Target + DST Installation（`targetId + installationId`），支持本机 Runtime 与远程 Agent，Agent 需能力 `runtime.luajit.v2`，容器分片不支持 | 本期先支持当前节点与当前 DST 安装（默认 `targetId=local`、`installationId=default`）；Service 接口保留 `target/installation` 维度，后续接入 Fleet Agent 时不改前端结构 |
| 包模型 | `LuaJITRelease{id, version, revision, os, arch, sha256, size, channel, sourceUrl}`；`id = sha256`；channel 为 `upstream` / `compatibility` | 采用同构结构替换当前 `Release{id, version, channel, url, sha256, size}`；保留自定义 HTTPS 目录作为可选第 4 来源 |
| 内置兼容包 | `//go:embed packages/*` 内置 `dst-admin-luajit2-3.4.3-linux-amd64.zip`（SHA-256 `18db56f4...`，53,495,632 字节，revision `4aed5dc-debian12`，channel `compatibility`），默认优先；`upstream.json` 记录上游 v3.4.3（`linux_Mod.zip`，SHA-256 `ffcd5610...`，55,514,667 字节） | 移植内嵌包与 `manifest.json`/`upstream.json`；目录读取只读元数据，不展开、不下载；显式安装时才展开到缓存 |
| 上游检查 | 仅用户触发 `refreshUpstream=true` 时请求 `https://api.github.com/repos/fesily/DontStarveLuaJIT2/releases/latest`，校验非 draft/prerelease、资产 `linux_Mod.zip`、固定下载 URL 前缀、SHA-256 与大小；不后台轮询 | 引入同款显式刷新；保留当前 `luajitCatalogUrl` 作为可选手工目录，不再作为唯一来源 |
| 国内网络回退 | 元数据 `https://gh-proxy.com/<github api>`，安装包 `https://ghfast.top/<github release zip>`；`DST_ADMIN_GITHUB_ACCESS=auto\|direct\|proxy`；仅公开上游地址走代理，用户 URL 与控制器凭据不经过代理 | 按第 6.3 节限制来源与超时；代理只提供传输，不作为独立可信校验来源 |
| 包存储 | `Store` 流式写临时文件 → SHA-256 → 临时目录解包校验 → 原子重命名 `<sha>.zip` + `<sha>.json`（0600）；`DST_ADMIN_LUAJIT_RELEASE_DIR` 可覆盖缓存目录；控制器传包独立目录 + 15 分钟单包 token（最多 128 个） | 缓存默认放 `cfg.DataDir/luajit-releases`（仍支持环境变量覆盖）；移植 Store 结构、临时文件清理、Grant/Open/Revoke（为后续 Agent 传包预留） |
| 归档校验 | 包 ≤256 MiB、解压 ≤1 GiB、条目 ≤20000；去掉 `Mod/` 前缀；拒绝绝对路径/`..`/反斜杠/NUL/重复/符号链接/特殊文件；检查 8 个必需文件；4 个 `.so` 必须为 ELF64 x86_64 `ET_DYN`；从 `modinfo.lua` 读取版本号 | 替换当前以专用可执行文件为必需项的 `readArchive`；将必需文件/ELF/版本解析移植到 Go 包并提供单测夹具 |
| 运行库依赖 | 替换文件前对包内 `.so` 执行 `ldd`（清洗 `LD_*` 环境并设置包 `deps` 与游戏 `lib64`），缺失 `GLIBC/GLIBCXX` 时提示选择兼容构建 | 优先静态检查依赖；不对未受信的上传或下载文件执行 `ldd`。无法确认兼容性则中止，保留现有安装 |
| 安装布局 | 将包安装到 `mods/DontStarveLuaJIT2`，复制 `libInjector.so` 到工作目录 `lib64/`，写 `data/unsafedata/ds_luajit_injector.path`，保留原程序 `<binary>_1`，写入托管启动 wrapper 与 `dst_admin_release.json`，启动参数使用 `-lua_vm_type` | 迁移当前 `bin64` 清单式安装；检查现有启动入口是否为原版 ELF 或本面板托管 wrapper，第三方 wrapper 时拒绝安装并要求先恢复原版 |
| 事务与恢复 | 安装前把 mod 目录、marker、stub、启动入口、原程序全部备份到 `.dst-admin-luajit-transaction/<index>` 并写 `journal.json`；失败回滚并保留备份；下次安装 `recoverTransaction` 先恢复未完成事务；`safeParent` 拒绝路径穿越与符号链接；`writeFile` 原子写 + fsync | 移植事务/恢复/路径安全检查；保留“卸载恢复原版”作为本项目扩展（参考实现只做失败事务回滚） |
| 锁与运行保护 | 对解析后的 DST 安装根目录加文件锁，协调游戏进程与安装；`CheckStopped` 扫描进程（兼容 binfmt/qemu/rosetta argv），发现同安装世界运行返回 `ErrRunning`；Service 层维护按安装的 busy map 与操作租约（fencing token、10 分钟） | 引入安装根文件锁，游戏启动/停止与 LuaJIT 安装共享该锁；运行中返回 HTTP 409 `ERR_GAME_RUNNING`；保留本项目 `LeaseManager` 并增加安装级锁与 busy 标记 |
| 任务与进度 | 安装/下载均为 Job（202），9 分钟超时；进度阶段 `prepare/verify/install/inspect/done` + 下载字节数（5%–20%）；结果必须由节点回执确认 `CanEnable` 与 `PackageVersion` 一致；错误码 `LUAJIT_INSTALL_FAILED` / `LUAJIT_DOWNLOAD_FAILED` | 复用 `operation.JobService`，为其增加进度 detail/字节字段与 SSE `job` 推送；接口返回 202；后台完成后再校验一次状态 |
| 下载/安装/传包分离 | 节点负责下载缓存与安装：`actions/download`（只导入缓存）→ `actions/install`（从缓存或内置包安装）；控制器传包必须显式 `source=controller` 并提供短时单包凭据 | 前端默认“由运行节点下载并缓存”，仅在下载成功且摘要一致后才可提交安装 Job；“上传 ZIP”写入本地缓存后再安装；未来远程 Agent 时沿用显式传包凭据，不在失败时静默回退 |
| 运行模式 | 每世界独立运行模式 `game\|luajit\|arena-gc`，启动参数 `-lua_vm_type=game\|jit\|jit_gen`；普通启动沿用上次成功模式，重启保留实际模式；切换用“选择方式并启动/更改方式并重启”；安装状态 ≠ 实际运行模式 | 以每世界 `runtimeMode` 替代当前仅靠 `dstConfig.Bin`（100/64/32）的表达；保留旧配置兼容读取；世界状态返回实际运行模式；模式切换不绑定包版本 |
| 平台限制 | Linux x64、64 位 DST、Native Runtime（含常规 All-in-One）；Windows/macOS/Linux ARM/独立分片容器不支持 | UI 与 Service 明确原因；`Supported()` 同时检查 OS/架构/服务器模式 |
| 更新/修复 | 无后台自动替换；SteamCMD 更新可能覆盖启动入口，页面重新安装/修复即可 | 增加状态 `needsRepair`（检测托管 wrapper/启动入口丢失）+ “重新安装当前版本”动作；在总览/世界卡显示提示 |

### 6.1 现状与目标差距

| 能力 | 现状（本项目） | 目标（参照参考实现） |
|---|---|---|
| 状态 | `Status`：supported/reason/installed/version/directory/files/installedAt/bin/mode | 扩展为安装状态 + 运行模式 + 版本目录状态：`supported/reason/installed/version/revision/channel/installedReleaseId/canEnable/packageVersion/issues/needsRepair/latestVersion/updateAvailable/gameRunning/restartRequired/lastCheckedAt` |
| 版本目录 | 仅 HTTPS `luajitCatalogUrl` JSON 清单 + `dataDir/luajit-releases` 缓存 | 内置兼容包（默认优先）+ 显式上游 GitHub 检查 + 本地缓存 + 可选自定义目录；`id = sha256`，排序规则：`upstream` 优先、semver 降序、ID；目录读取不展开安装包 |
| 安装来源 | 上传 ZIP / URL+SHA256 / 目录项；URL 直接下载并安装 | 拆分为“导入缓存（download）”与“从缓存/内置安装（install）”两个动作；上传 ZIP 仅写入缓存并校验；安装来源默认 `runtime`，`controller` 传包为显式选项 |
| 归档校验 | 检查 `bin64/dontstarve_..._luajit`，拒绝符号链接/路径穿越，大小限制 | 按参考实现的 Mod 包结构校验：必需文件、ELF64 x86_64 动态库、版本号来自 `modinfo.lua`、`Mod/` 前缀处理、条目与解压上限 |
| 运行库兼容 | 无 | 安装前静态检查 `.so` 依赖，受信构建可补充隔离 `ldd` 检查，失败给出选择兼容构建的建议，不替换现有文件 |
| 安装方式 | 按清单暂存和替换 `bin64` 下的文件，保留 `.dst_luajit_backup` 与 `.dst_luajit_install.json` | 安装 Mod + `libInjector.so` stub + marker + 托管启动 wrapper，保留原程序 `_1`；事务复制全部目标路径，失败回滚，异常中断下次安装先恢复 |
| 运行保护 | 未检查世界运行状态；租约键 `luajit:<cluster>` 与游戏不互斥 | 安装根目录文件锁 + 游戏进程全扫描（含 binfmt/qemu/rosetta 场景）+ 按安装 busy + 操作租约；运行中返回 409 |
| 任务化 | 同步执行，前端超时 300s，无进度 | 安装/下载/卸载/回滚均 Job（202），带阶段与字节进度，9 分钟超时；SSE 推送 |
| 模式 | 集群级 `PlayMode` 通过 `Bin` 值切换（100/64/32 + patch 标记） | 每世界独立 `runtimeMode: game\|luajit\|arena-gc`，显示实际运行模式；普通启动用已保存模式；切换需选择启动/重启方式 |
| 平台限制 | Linux amd64，按 `Force_install_dir` 定位 `bin64` | Linux x64 + 64 位 DST + Native Runtime，明确不支持 Windows/macOS/ARM/独立分片容器 |
| 历史/回滚/卸载 | 仅卸载恢复 `.dst_luajit_backup` | 失败自动回滚（事务）；扩展：保留安装历史与“重新安装旧版本”（从缓存）、“卸载并恢复原版启动入口”（本项目扩展）；Steam 更新覆盖后支持修复/重装 |

### 6.2 状态机

```mermaid
stateDiagram-v2
  [*] --> Unsupported: 非 Linux x64 / 非 64 位 DST / 容器分片
  [*] --> NotInstalled: 支持但未安装
  NotInstalled --> Downloading: actions/download（URL 导入缓存）
  Downloading --> Cached: 下载校验成功
  Downloading --> Error: 下载/校验失败
  Cached --> Installing: actions/install（缓存/内置包）
  NotInstalled --> Installing: 安装内置兼容包
  Installing --> Installed: 成功（inspect 确认 CanEnable）
  Installing --> Error: 失败（事务回滚）
  Installed --> Installed: 同版本重装/修复
  Installed --> UpdateAvailable: 显式检查上游发现新版本
  UpdateAvailable --> Installing: 选择新版本安装
  Installed --> Missing: 检测启动入口被覆盖/缺失
  Missing --> Installing: 修复/重装
  Error --> NotInstalled: 回滚到无安装
  Error --> Installed: 回滚到原安装
```

> 参考实现没有“版本原地切换”或“多版本共存”：同一 DST 安装同一时间只有一个生效的 LuaJIT 包；旧版本通过本地缓存重新安装，失败安装由事务回滚。本项目如需“回滚到上一版本”，实现为“从缓存重新安装上一版本”的 Job，不另存并行的运行目录。

### 6.3 后端改造

1. **包模型与版本目录**（参考 `shared/luajit.go`、`internal/luajit/store.go`、`bundled.go`、`upstream.go`、`github.go`）
   - 采用同构 `LuaJITRelease`：
     ```json
     {
       "id": "18db56f41410ee7be86cd03e2e175aa6e95c5c795c0052346961ee42500167a5",
       "version": "3.4.3",
       "revision": "4aed5dc-debian12",
       "os": "linux",
       "arch": "amd64",
       "sha256": "18db56f41410ee7be86cd03e2e175aa6e95c5c795c0052346961ee42500167a5",
       "size": 53495632,
       "channel": "compatibility",
       "sourceUrl": ""
     }
     ```
   - `id = sha256`（64 位小写十六进制）；`channel` 取值 `upstream` / `compatibility`；排序：`upstream` 在前，其次 semver 降序，最后按 ID。列表顺序不决定推荐项；通过兼容性校验的内置版本单独标为推荐并默认选中，不能直接选第一行。
   - 内置包：通过 `//go:embed packages/*` 打入二进制，目录为固定结构 `file` + `release`；读取目录只读取元数据，不展开、不下载；`EnsureAvailable(id)` 仅在显式安装时展开/校验后才写入缓存。兼容包与上游元数据更新流程见 `deploy/luajit`（构建 Debian 12 兼容包并更新 `manifest.json`）。
   - 显式上游检查：`GET /api/v2/luajit/status?refreshUpstream=true`（或 `GET /api/v2/luajit/releases?refresh=true`）触发一次 `https://api.github.com/repos/fesily/DontStarveLuaJIT2/releases/latest` 请求；校验 `tag_name`、非 draft/prerelease、资产名 `linux_Mod.zip`、资产 URL 必须为 `https://github.com/fesily/DontStarveLuaJIT2/releases/download/<tag>/linux_Mod.zip`、`digest` 为 `sha256:<64hex>`、大小在合法范围；结果缓存到缓存目录 `catalog/upstream.json`。禁止后台轮询，只在用户点击“检查上游更新”时执行。该请求关闭 Query 自动重试、定时刷新及窗口聚焦刷新，避免一次点击触发多轮外部检查。
   - 代理回退（参考 `github.go`）：`DST_ADMIN_GITHUB_ACCESS=auto|direct|proxy`，默认 `auto`；元数据直连失败走 `https://gh-proxy.com/<rawURL>`，下载直连失败走 `https://ghfast.top/<rawURL>`；仅对匹配 `fesily/DontStarveLuaJIT2` 的公开上游 URL 生效，用户自定义 URL 与后续控制器传包 token 不走代理；限制 HTTPS 重定向、超时、响应大小。
   - 可选自定义目录：保留本项目 `luajitCatalogUrl` 作为额外来源（同构 schema，`id` 必须等于 `sha256`，URL 仅 HTTPS），但按摘要去重，元数据冲突时拒绝该条目，默认推荐规则同上；未配置 `luajitCatalogUrl` 不再影响在线更新。

2. **缓存 Store**（参考 `store.go`、`bundled.go`、`download.go`）
   - 缓存根目录：`DST_ADMIN_LUAJIT_RELEASE_DIR` 优先，否则默认 `cfg.DataDir/luajit-releases`（与参考实现的 `UserConfigDir`/Agent 状态目录策略一致，本项目统一放数据目录便于备份）；目录权限 0700，启动时清理残留 `.download-*`/`.validate-*` 临时目录。
   - `Save(ctx, reader, expectedSHA)`：流式写入临时文件（上限 256 MiB）→ 计算 SHA-256（`expectedSHA` 非空必须一致）→ 解包到临时目录完成归档校验并读取版本/revision/channel（`dst_admin_build.json` 若存在且 `distribution=compatibility` 则 channel 标记为 `compatibility`）→ 原子重命名 `<sha>.zip` 与 `<sha>.json`（0600）。失败清理临时文件。
   - `List/Get/Path/EnsureAvailable/Available`：`Available` 合并本地缓存 + 内置包元数据 + 上游元数据 + 可选自定义目录并排序；不触发网络或解包；`EnsureAvailable` 对内置包使用 `embed` 读取（校验元数据与文件一致），未缓存的外部版本必须先显式提交 `actions/download`，安装任务不隐式联网。
   - `ImportURL`：校验 URL（HTTPS、无 userinfo/fragment、长度上限、sha256 合法）后通过 `Save` 落盘；下载受 Job 总时限约束，校验内容长度与实际大小，支持取消；下载进度回报字节数。
   - 控制器传包（为后续 Fleet Agent 预留）：独立传输目录 + 临时单包凭据（32 字节随机 token，15 分钟有效，最多 128 个），`GET /api/v2/luajit/relay/:releaseId` 校验 `Authorization: Bearer <token>` 后返回文件；凭据不发给第三方来源，不跟随重定向。

3. **安装包与依赖校验**（参考 `archive.go`、`dependencies.go`）
   - 移植 `unpack`：
     - 条目数 1–20000，包 ≤256 MiB，解压总量 ≤1 GiB；去掉 `Mod/` 前缀；拒绝绝对路径、`..`、反斜杠、NUL、重复条目、符号链接、非常规文件、解压大小与声明不符。
     - 必需文件：`modinfo.lua`、`modmain.lua`、`inject_server_only_mod.lua`、`plugins/init.lua`、`libInjector.so`、`bin64/linux/lib64/libInjector.so`、`plugins/plugin_core_vm/plugin_core_vm.so`、`deps/liblua51DS.so`。
     - ELF 检查：`libInjector.so`、`bin64/linux/lib64/libInjector.so`、`plugins/plugin_core_vm/plugin_core_vm.so`、`deps/liblua51DS.so` 必须是 ELF64 x86-64 `ET_DYN`；版本从 `modinfo.lua` 的 `version = "x.y.z"` 读取并与所选 release 版本一致。
   - `CheckDependencies`：静态读取 ELF 所需库及符号版本，与目标节点运行库比对；禁止在面板进程环境中加载包内代码。只有来源已验证的构建才可在隔离环境补充 `ldd` 检查（30s 超时）。依赖缺失、无法确认或版本不匹配时显示缺失项，提示选择兼容构建。
   - 校验失败与依赖失败都发生在替换任何在线文件之前，现有安装保持不变。

4. **安装布局、事务与恢复**（参考 `installer.go`、`transaction.go`）
   - 移植安装流程：
     - 解析 DST 安装布局（`dontstarve_dedicated_server_nullrenderer_x64`、`content`、`working dir`、`lib64`）；校验 `Supported()`（Linux + amd64/x86_64 + 64 位 DST 模式）。
     - 取得安装根目录文件锁；`CheckStopped` 确认无世界运行；执行 `recoverTransaction` 处理上次中断事务。
     - 校验安装包 SHA-256 与大小 → 解包 staging → 版本一致 → 来源与依赖检查 → 再次 `CheckStopped`。
     - 检查当前启动入口：允许原版 ELF 或本面板托管 wrapper（参考实现含 `#!/bin/sh\n# DST Admin LuaJIT launcher v1\n` 前缀）；发现第三方 wrapper 时拒绝并提示先恢复原版。
     - 事务备份以下路径到 `<installRoot>/.dst-admin-luajit-transaction/<index>` 并写 `journal.json`：`mods/DontStarveLuaJIT2`、`data/unsafedata/ds_luajit_injector.path`、`lib64/libInjector.so`（工作目录）、启动入口、原程序 `<binary>_1`。路径必须通过 `safeParent`（在安装根内、不经过符号链接）。
     - 写入：若首次安装，保留原程序为 `<binary>_1`；复制包到 `mods/DontStarveLuaJIT2`；复制 `libInjector.so` 到工作目录 `lib64/libInjector.so`；写 marker 文件；写入托管启动 wrapper（支持 `-lua_vm_type`）；写入 `mods/DontStarveLuaJIT2/dst_admin_release.json`（release id/version）。
     - 安装后 `Inspect` 校验 `CanEnable` 且 `PackageVersion == release.Version`，失败则回滚事务并报错；成功写 `committed` 标记并清理事务目录。
   - 事务回滚：逆序删除目标路径并从备份恢复存在的原文件；回滚失败保留备份与错误信息，不静默丢失旧文件；下次安装先尝试 `recoverTransaction`（无 journal 且目录存在视为备份准备中断，直接清理；有 committed 直接清理；journal 与当前路径不一致时报错保留）。
   - 原子写文件：临时文件 + fsync + rename，保留原模式权限；所有替换路径均不得是符号链接（安装根内检查）。
   - **卸载/历史（本项目扩展）**：参考实现未提供独立卸载接口；本项目保留“恢复原版启动入口”：校验托管 wrapper/original `_1`，删除 mod 目录/marker/stub，写回原程序或 `<binary>_1`，作为 Job；记录 `lastInstalledReleaseId` 与来源到状态文件，支持“重新安装上一版本（从缓存）”。

5. **锁、运行中拦截与并发控制**（参考 `installer.go`、`service.go`）
   - **安装根目录文件锁**：在解析后的 DST 安装根（`EvalSymlinks` 后）获取进程间文件锁；游戏启动（`game.Process.Start/StartAll`）、停止/重启、LuaJIT 安装/更新/卸载/事务恢复都必须获取同一锁；Master 与 Caves 可并行运行但安装期间禁止创建新进程。
   - **运行检查**：`CheckStopped` 不仅查 screen 会话/`Status`，还应扫描进程列表；匹配可执行文件名以 `dontstarve_` 开头且 exe 目录等于 DST 工作目录的进程；对 binfmt/容器/转译（`/proc/PID/exe` 为 qemu/rosetta 或进程名仍为 `dontstarve_*`）通过 cmdline 中 `dontstarve_*` 参数解析真实路径；无法确认时返回错误而不是放行。发现运行中返回 `ErrRunning`（HTTP 409，`ERR_GAME_RUNNING`）。
   - **Service 层**：`busy` map 按 `targetId/installationId` 防重复提交，返回 `ERR_LEASE_BUSY`；复用 `operation.LeaseManager` 增加安装级租约（含过期时间/fencing 概念，本项目 LeaseManager 目前仅进程内互斥，租约覆盖 9 分钟任务上限并在恢复期间续租，提交前验证仍持有租约，完成后释放）；操作前重新解析安装对象并复核 `CanInstall`。
   - **Win/Linux 兼容**：文件锁与进程扫描在 Linux 按参考实现；Windows 本来就处于 `Unsupported`，不执行安装。

6. **任务化与进度**（参考 `service.go`、`operationprogress`）
   - 安装/下载/卸载/回滚接口返回 HTTP 202 + Job；Job 类型：`luajit.download`（仅导入缓存）、`luajit.install`（从缓存/内置包安装）、`luajit.uninstall`、`luajit.rollback`（扩展，重新安装旧缓存版本）。
   - 每个 Job 总时限 9 分钟，子操作不得超过剩余时间。下载为 `prepare → download（带 bytes）→ verify → done`，不要求停服；安装为 `prepare → verify → install → inspect → done`，任务内重新解析目标并复核 `CanInstall`。已进入提交阶段的超时先走事务恢复，不能直接释放锁；失败错误码 `LUAJIT_INSTALL_FAILED` / `LUAJIT_DOWNLOAD_FAILED` / `ERR_GAME_RUNNING` / `ERR_LEASE_BUSY`。
   - 安装/下载成功后，任务结果必须包含节点返回的 release 校验：`releaseId`/`sha256` 与请求一致；安装还要求 `CanEnable=true` 且 `PackageVersion == release.Version`；不一致视为失败，不更新缓存/状态。
   - 前端可通过全局任务 SSE 或 `GET /api/v2/jobs/:id` 查看进度；进度 detail 包含阶段、targetId、installationId、当前/总字节。

7. **上游检查网络规则**（详见本节 6.0 与 6.3 第 1 条）
   - 仅在显式 `refreshUpstream=true` 或 `releases?refresh=true` 时访问上游 API；默认状态读取使用缓存元数据（无网络）。
   - `githubSources` 仅对 `https://api.github.com/repos/fesily/DontStarveLuaJIT2/releases/latest` 使用 `gh-proxy.com`，对 `https://github.com/fesily/DontStarveLuaJIT2/releases/download/...` 使用 `ghfast.top`；其他地址原样直连；`auto` 先直连再回退代理，`direct` 只直连，`proxy` 只代理。
   - 来源信任与传输分离：内置清单或管理员独立核准的摘要才可授权安装。URL 自带摘要、代理同时返回的元数据与包、包内自报的兼容渠道都不能自行建立信任。导入缓存不等于批准安装；展示来源、完整摘要与批准状态。自定义 URL 每次连接和跳转都按配置的允许范围校验目的地址，禁止转发会话及节点凭据。
   - HTTP 客户端：不保留空闲连接、连接/TLS/响应头超时 5–6s、重定向最多 5 次且必须 HTTPS、无 userinfo、响应体上限 1 MiB（元数据）/256 MiB（安装包）。

8. **运行模式（每世界）**（参考 `docs/luajit-installation.md` 模式章节）
   - `runtimeMode: game|luajit|arena-gc` 是期望值，`lastRuntimeMode` 是上次成功值，当前进程的实际值由运行时探测，未知时为 `null`。旧世界缺少期望值时按 [bin.go](../internal/service/dstConfig/bin.go) 的 `BaseBin` 与 `PerformancePatchEnabled` 分别迁移模式和补丁：`32` → game（保留 32 位，不能装 LuaJIT），`64/164` → game，`100/200` → luajit，`164/200` 保留补丁开启。未知值保留原始配置并阻止自动改写；读取不即刻落盘。
   - 旧 `bin64` 安装不能按新 Mod 布局直接认定可用。识别旧元数据、备份、专用二进制及其配套文件；停服并备份原布局，校验可还原后才切换。缺文件或标记冲突显示需人工修复，不自动覆盖。新模式启动失败保留上次成功值，失败回退必须恢复对应文件和启动方式。
   - 启动参数使用上游 `-lua_vm_type=game|jit|jit_gen`，不额外暴露 JIT 覆盖开关；“LuaJIT 已安装”只表示具备启动能力，不表示当前世界正在使用 LuaJIT。
   - 普通启动按已保存的期望值，其次上次成功值，新世界均缺失时用 game；普通重启保留实际运行模式；切换模式通过“选择方式并启动”或“更改方式并重启”操作完成并记住选择；不同世界可保留不同模式。
   - 模式切换不绑定包版本；保存模式不改变安装包；无法确认实际模式或节点不支持时明确提示，普通停止始终允许。
   - SteamCMD 更新可能覆盖托管启动入口：状态检测 `needsRepair`（wrapper/marker/original 校验失败），提示重新安装/修复；不静默切回 Game Lua。

9. **v2 接口设计（旧路径见第 9.3 节）**

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v2/luajit/catalog` | 返回当前节点/安装的 `installations` 与 `releases`（也可按 `targetId` 过滤；离线/不支持给出 `canInstall/reason`） |
| GET | `/api/v2/luajit/status?refreshUpstream=true` | 状态：安装/能力/版本/revision/channel/needsRepair/运行模式/最新版本/可更新；`refreshUpstream=true` 触发一次上游检查 |
| GET | `/api/v2/luajit/releases?refresh=true` | 合并后的发布列表（是否刷新上游）；不展开、不下载 |
| POST | `/api/v2/luajit/packages` | 上传 ZIP（multipart，≤256 MiB）：校验归档/ELF/版本后写入缓存，返回 201 + `LuaJITRelease`（不安装） |
| POST | `/api/v2/luajit/actions/download` | `{targetId?,installationId?,url,sha256}`：节点下载并缓存安装包，返回 202 + Job（类型 `luajit.download`） |
| POST | `/api/v2/luajit/actions/install` | `{targetId?,installationId?,releaseId,source?: "runtime"\|"controller"}`：从缓存/内置包/（显式）传包安装，返回 202 + Job |
| POST | `/api/v2/luajit/actions/uninstall` | 卸载并恢复原版启动入口（本项目扩展），返回 202 + Job |
| POST | `/api/v2/luajit/actions/rollback` | 重新安装上一可用缓存版本（本项目扩展，默认目标 `lastInstalledReleaseId`），返回 202 + Job |
| PUT | `/api/v2/luajit/mode` | 切换模式；请求 `{worldUuid, mode: "game"\|"luajit"\|"arena-gc"}`（v2 必须指定世界，旧集群级写入见第 9.3 节）；返回更新后的世界模式与 `restartRequired` |
| GET | `/api/v2/luajit/relay/:releaseId` | 仅内部/未来 Agent 传包：`Authorization: Bearer <单包 token>`，15 分钟有效，返回 ZIP（Cache-Control: no-store） |

- 错误响应：受理前发现运行中/忙碌使用 HTTP 409（`ERR_GAME_RUNNING`/`ERR_LEASE_BUSY`）；平台不支持/参数/校验失败 422（`ERR_LUAJIT_UNSUPPORTED`/`ERR_INVALID_PACKAGE`）；未知目标/安装 404；202 受理后复检失败写入 Job 的错误码与阶段，不能改写已发出的 HTTP 状态。前端统一映射 i18n。

### 6.4 前端 LuaJIT 页面

- **顶部安装卡**：
  - 目标/安装选择器（本期显示“本机 / 默认安装”，未来多 Agent 时可切换；显示在线、OS/Arch、是否支持及 `reason`）。
  - 状态：未安装 / 已安装（版本、revision、channel）+ “当前运行模式”与各世界实际模式；“可更新”徽标；`needsRepair` 提示“启动入口已被游戏更新覆盖，请修复”；`gameRunning` 提示。
- **主操作**：
  - 未安装：`安装推荐版本`（默认内置兼容构建；可选版本下拉）；已安装 & 有上游更新：`安装新版本`；已安装：`修复/重装当前版本`、`卸载`（恢复原版）；有缓存历史：`回滚到上一版本`（扩展）。
  - 版本列表按钮：`检查上游更新`（显式；loading 时禁用并说明不会自动下载）、`刷新本地目录`；高级折叠：上传 ZIP 到缓存、由节点下载 URL+SHA256、查看缓存目录/文件、复制 SHA-256。
- **版本列表**：
  - 列：版本、渠道（内置兼容构建/上游原版/导入）、revision、大小、SHA-256（缩写 + 复制）、缓存状态（已缓存/内置可展开/需下载）、当前安装标记；排序与后端一致（推荐项独立标记，不改变列表排序）。
  - 渠道说明：内置兼容构建适用于 Debian 12 默认运行库；上游原版需要新版 GLIBC/GLIBCXX，选择后安装时可能因运行库不兼容被拒绝并提示选择兼容构建。
  - 行操作：`安装`（已缓存/内置直接安装；未缓存先提示将下载并缓存，前端可自动串联 `download → install`，两步分别显示在任务中）。
- **安装/更新/修复流程**：
  1. 预检弹窗：目标机器 + 安装（在线/支持）、当前版本 → 目标版本、渠道/revision、大小、SHA-256、来源（内置/缓存/节点下载/上传）、更新说明（如有）。
  2. 运行保护：后端若返回 `ERR_GAME_RUNNING`，弹窗列出正在运行的世界并提供“停止全部世界”按钮（用户确认后执行停止 Job，再继续提交安装）；不自动停服。
  3. 提交任务（带 `Idempotency-Key`），任务 Drawer 展示阶段进度：`准备 → 下载（字节） → 校验 SHA/归档/ELF → 运行库检查 → 备份事务 → 安装 → 状态确认`；展示失败阶段与原因；可重试。
  4. 成功后刷新状态；提示“已安装，可在世界启动时选择 LuaJIT 模式”或“需要重启正在运行的世界才能切换实际模式”，提供跳转世界操作（不默认自动重启）。
- **模式选择**：
  - 每世界模式 Segmented/Radio：`原版 Game Lua` / `LuaJIT` / `实验性分代 GC (arena-gc)`（标注实验性）；说明实际模式与已保存模式的差异；提供“更改方式并重启此世界”“停止后以该方式启动”；保存模式本身不固定包版本。
  - 世界卡片/列表显示实际运行模式徽标；`LuaJIT 已安装` ≠ 正在使用 LuaJIT。
- **上传/URL 安装**：
  - 上传：选择 ZIP → 上传到缓存（201）→ 校验失败直接显示具体原因（缺少文件/非 ELF/版本不匹配/大小超限）→ 缓存成功后显示“安装”按钮或自动进入安装确认。
  - URL：输入 HTTPS 地址 + SHA-256 → 任务“下载并缓存”，完成后可安装；用户 URL 不走 GitHub 代理，不接受 HTTP/重定向异常。
- **错误与边界态**：
  - `ERR_LUAJIT_UNSUPPORTED` → 显示支持条件（Linux x64、64 位 DST、Native Runtime；独立分片容器/Windows/macOS/ARM 不支持）。
  - `ERR_GAME_RUNNING` → 列出运行世界并可停止后重试；`ERR_LEASE_BUSY` → 已有安装/下载任务进行中，跳转任务中心。
  - 运行库依赖失败 → 明确列出缺失库并推荐内置兼容构建；SHA 不匹配/下载失败 → 保留原安装并提供重试；ZIP 非法 → 显示校验阶段错误。
  - 上游检查失败（网络/代理）→ 保留缓存目录与内置包可用，不阻塞安装；提示可切换 `DST_ADMIN_GITHUB_ACCESS`。
- **自动刷新策略**：页面打开读取一次状态（不访问网络）；点击“检查上游更新”才刷新上游；安装/下载完成后刷新状态；任务进行中通过 SSE `job` 事件更新进度，不以高频轮询替代。

### 6.5 测试与验收

- 后端单测（移植参考实现测试并适配）：
  - `store`：Save 流式大小限制、SHA 校验失败不落地、归档校验失败不落地、`EnsureAvailable` 仅显式展开内置包、列表排序（upstream 优先 + semver 降序）、缓存损坏被忽略/校验、temp 清理。
  - `archive`：路径穿越/绝对路径/反斜杠/重复/符号链接/条目数/解压超限/缺少必需文件/非 ELF64 x86_64/版本解析；构造最小合法 ZIP 夹具。
  - `dependencies`：静态依赖检查、未受信包不执行动态检查、隔离 `ldd` 输出解析（not found / error while loading / 成功）；运行库不兼容时返回建议兼容构建。
  - `transaction`：失败回滚、回滚失败保留备份、恢复上次中断事务、committed 清理、journal 路径不匹配拒绝、符号链接路径拒绝。
  - `upstream/github`：上游响应校验（draft/prerelease、错误资产、URL 前缀、digest/大小）、代理回退顺序与 `DST_ADMIN_GITHUB_ACCESS` 三模式、仅公开 URL 走代理。
  - `service`：busy 互斥（409）、运行中 `ErrRunning`（409）、平台不支持（422）、任务结果一致性校验、内置/release 下载源不静默回退、Job 进度包含字节/阶段、超时。
  - `installer`：`CheckStopped` 进程扫描（含 binfmt/qemu 场景模拟）、现有 launcher 第三方管理时拒绝、托管 wrapper 更新、`needsRepair` 检测。
- 前端测试：`node --test` 覆盖 LuaJIT catalog/status schema、渠道排序与默认推荐选择、任务阶段映射、错误码映射。
- 人工验收（Linux x64 测试服）：
  - 未安装 → 安装内置兼容构建 → `CanEnable` 且世界可选择 `luajit` 启动；Master + Caves 均可运行；`-lua_vm_type` 实际生效。
  - 检查上游更新仅触发一次请求并更新列表；直连失败自动走 `gh-proxy.com`/`ghfast.top`（可用断网/代理模拟）。
  - 运行中世界安装被阻止并返回 409；停止后安装成功；缺失库/错误 SHA 在写前拒绝；替换中途失败自动回滚原文件；模拟中断后再安装先恢复事务。
  - 上传 ZIP / URL 下载到缓存 → 安装；Steam 更新覆盖启动入口后状态显示 `needsRepair` 并可一键修复/重装。
  - 覆盖旧 `Bin` 的 32/64/100/164/200、未知值、旧安装迁移中断与回退；模式切换（game / luajit / arena-gc）按世界生效并在重启后保留；卸载恢复原版启动入口；回滚（缓存旧版本）扩展可用。

---

## 7. 玩家领域与人物操作专项设计

### 7.1 现有问题

- 所有动作由前端拼接 Lua 字符串（`PlayerBtn.tsx`、`PlayerDetailDrawer.tsx`、`TooManyItemsPlus`），通过通用 `/api/game/8level/command`（v1）执行；kuId、POI、物品 prefab、数值未在服务端校验，存在注入与误操作风险。
- 动作结果仅靠命令发送成功/失败，无法确认目标玩家是否真的被修改；无批量、无历史、无参数校验、无确认分级。
- `godModeOn`/`godModeOff` 实际发送同一个 toggle 命令；状态不可信。
- 玩家详情依赖固定 1s 延迟读取日志并 `slice(12)`，容易失败或读到旧数据；组件 hooks 顺序违规。
- 玩家能力分散且不完整：在线列表、详情、背包、日志、统计、权限名单（管理员/白名单/黑名单）各自为政；缺少统一玩家身份视图、历史时间线、类型化审计与离线玩家查询。
- 管理动作（踢出/封禁/权限授予）与游戏内 Lua 动作混在一起，没有区分“修改游戏状态”和“修改房间访问名单”的语义与风险。

### 7.2 玩家领域服务划分

完全重构后玩家相关能力统一归入 `player` 领域，按职责拆分服务，均通过构造函数注入依赖：

| 服务 | 职责 | 依赖 |
|---|---|---|
| `playerstate` | 在线/离线玩家快照、详情、玩家身份聚合（KuId/UserId/SteamId/名称/角色）、历史事件聚合、单飞/缓存 | `runtime`（控制台）、`logs`（标记读取）、`model`、`events` |
| `playerops` | 动作目录、参数校验、Lua 模板生成与转义、按世界命令队列、确认/验证、批量、结果、审计 | `playerstate`、`runtime`、`platform/jobs`、`platform/locks`、`room` 名单服务、`audit`/DB |
| `playerinventory` | 只读解析存档快照（装备/背包/容器、捕获时间、session） | `platform/paths`、`archive`/存档解析 |
| `playerlog` / `statistics` | 玩家日志分页/过滤/删除；活跃、死亡、登录、角色、重开统计与历史聚合 | `model`、`platform/response/pagination` |
| `room/access-lists` | 管理员/白名单/黑名单 CRUD、原子写入与校验；供玩家管理动作调用 | `platform/fsutil`、`room` 配置路径 |
| `platform/audit` 或 `PlayerOperation` | 记录每次玩家操作/管理动作操作者、目标、参数、结果、错误码、确认信息 | `platform/database` |

通用控制台（`POST /api/v2/worlds/:uuid/console`）仅保留给高级调试；玩家页面的所有按钮、批量操作、管理动作和 AI/MCP 工具都不再直接拼 Lua，而是调用 `playerops` 动作目录。

### 7.3 玩家操作模型与 API

**动作目录**：`GET /api/v2/players/actions` 由服务端注册表生成，前端不硬编码动作列表。以下为 `data.items` 中的一项：

```json
{
  "id": "set_health",
  "group": "vitals",
  "labelKey": "player.action.setHealth",
  "descriptionKey": "player.action.setHealth.desc",
  "params": [
    { "name": "value", "type": "number", "min": 0, "max": 1, "required": true }
  ],
  "risk": "medium",
  "requiresConfirm": true,
  "requiresReason": false,
  "onlineOnly": true,
  "batchable": true,
  "idempotent": true,
  "verify": "snapshot",
  "enabled": true
}
```
- 元数据字段：`group`（`vitals|lifecycle|movement|inventory|character|moderation|queries`）、`params`（类型/范围/枚举/正则/默认值）、`risk: low|medium|high`、`requiresConfirm`、`requiresReason`、`onlineOnly`、`batchable`、`idempotent`、`verify: none|snapshot|marker`、`enabled/verificationNote`（未验证动作不返回或 `enabled:false`）。
- **执行接口**：`POST /api/v2/players/operations`

```json
{
  "worldUuid": "Master",
  "playerIds": ["KU_xxx"],
  "action": "set_godmode",
  "params": { "enabled": true },
  "reason": "活动保护",
  "confirm": true
}
```
- 上例请求携带 `Idempotency-Key`；下例为单目标在同步时限内确认的结果：
```json
{
  "code": 200,
  "msg": "success",
  "requestId": "req-...",
  "data": {
    "results": [
      {
        "kuId": "KU_xxx",
        "status": "confirmed",
        "ok": true,
        "message": "已开启无敌",
        "errorCode": null,
        "before": { "isInvincible": false },
        "after": { "isInvincible": true }
      }
    ],
    "jobId": null
  }
}
```
- `confirmed` 表示标记或快照已证实结果；`submitted` 表示已发出但结果待核实（包括发出后超时），不得按失败自动重发；`failed` 表示确定未执行或已明确失败。批量按目标保留明细，不承诺跨玩家原子性。只有明确未执行的失败项才提供重新确认后重试；发物品等非幂等动作尤其不能因超时重发。
- 单目标且非长操作可同步返回 200；多目标或已知长操作一律返回 202，`data.jobId` 关联逐项结果。Job 成功只表示批次处理结束，前端必须显示确认、失败和待核实数量；不能把部分失败显示为全部成功。
- 先鉴权并按第 3.4 节查重，再校验动作、参数、确认、目标数量与 KuId。一次 1–100 个不同目标，超过上限拒绝；多目标要求 `batchable=true`。`requiresConfirm` 必须提交 `confirm:true`；高风险还需提交与目录规则匹配的 `confirmText`，`requiresReason` 要求非空 `reason`。通用校验失败整批拒绝，不创建任务。
- 在线动作要求 `worldUuid`，执行前逐个复核世界运行、玩家在线且仍在该世界；玩家换世界时不追投。名单动作绑定当前房间，可省略世界，支持离线和停服。不同世界由前端分组提交并分开跟踪。

- 在线动作执行管线（名单动作见下）：
  1. 持久化待执行记录，再从 `playerstate` 获取目标快照（前置状态，用于幂等/验证/返回 `before`）；
  2. `playerops` 模板注册表生成 Lua：所有目标查找、参数、字符串转义（拒绝控制字符/换行，引号/反斜杠正确转义）、数值范围、prefab/POI 白名单在 Go 侧完成；命令携带唯一 `requestId` 标记用于回执/验证；
  3. 通过 `runtime` 按世界串行队列发送（最小间隔 30–50ms、并发上限、每操作者/玩家限流、超时），避免 screen 输入竞争；
  4. 需要验证的动作通过快照或日志标记等待结果（2–3s 超时，不固定 sleep），绕过动作前缓存比较 `before/after`，超时按是否已发出区分失败与待核实；
  5. 更新 `PlayerOperation` 审计（操作者、cluster、world、kuId、action、params、reason、status、errorCode、message、jobId、requestId、耗时）；
  6. 发布领域事件（玩家操作/监控告警/SSE `players`/`player`）并触发相关快照缓存刷新。
- **管理/名单动作**（`moderation` 分组）：名单变更不生成 Lua；由 `playerops` 调用 `room/access-lists` 服务原子更新 `adminlist.txt`/`whitelist.txt`/`blacklist.txt` 并视情况联动踢出/封禁，写入同一审计表。规则：
  - `ban` = 写入黑名单 + 若在线执行 `kick`；高危险、需输入确认词与原因；`unban` 从黑名单移除并确认写入；
  - `admin_add`/`admin_remove`、`whitelist_add`/`whitelist_remove` 即时写名单并标注“下次连接/重载生效”（按 DST 行为在实现时验证）；
  - 名单写入使用同一房间锁、版本比对、备份与原子替换。写入失败不踢人；写入成功但踢出失败或未确认时保留已生效的封禁，单列 `listStatus` 与 `kickStatus` 并提示核实，不回滚名单或重复踢出。名单变更和联动结果分别审计。

**动作目录（首批 + 验证后开放）**

| action ID | 分组 | 说明 | 参数 | 风险/确认 | 执行与确认 | 状态 |
|---|---|---|---|---|---|---|
| `set_health` | vitals | 设置生命比例 | `value: 0..1` | medium | `c_sethealth`；快照验证 | 首批 |
| `set_hunger` | vitals | 设置饥饿比例 | `value: 0..1` | medium | `c_sethunger`；快照验证 | 首批 |
| `set_sanity` | vitals | 设置理智比例 | `value: 0..1` | medium | `c_setsanity`；快照验证 | 首批 |
| `set_moisture` | vitals | 设置潮湿值 | `value: 0..1` | low/medium | 参数语义按目标 DST 版本验证后固化 | 首批（需版本验证） |
| `set_temperature` | vitals | 设置体温 | `value: number`（范围校验） | medium | `c_settemperature`；快照验证 | 首批 |
| `restore_vitals` | vitals | 恢复生命/饥饿/理智/温度/潮湿到安全值 | 无 | medium | 服务端组合多条模板并验证 | 首批 |
| `set_godmode` | vitals | 设置无敌（幂等，非 toggle） | `enabled: boolean` | medium | 生成检查当前状态模板，仅不一致时切换；快照验证 | 首批 |
| `kill` | lifecycle | 杀死玩家 | 无 | high；确认 | `PushEvent('death')`；状态/日志确认 | 首批 |
| `respawn` | lifecycle | 复活/离开幽灵状态 | 无 | medium | `PushEvent('respawnfromghost')`；快照验证 | 首批 |
| `despawn` | lifecycle | 移除玩家实体 | 无 | high；确认 | `c_despawn`；快照验证 | 首批 |
| `kick` | lifecycle | 踢出玩家 | 无 | medium；可选原因 | `TheNet:Kick`；online 检查 + 审计 | 首批 |
| `teleport_to_player` | movement | 传送到另一在线玩家 | `targetKuId`（必须同世界在线且非自身） | medium | 现有 `c_goto` 语义按目标版本验证 | 首批（需版本验证） |
| `teleport_to_coordinates` | movement | 传送到坐标 | `x: number`、`z: number`（范围/合法性校验） | medium | 需验证 DST 移动 API 与边界处理 | 验证后开放 |
| `goto_poi` | movement | 传送到预设地点 | `poi` 枚举白名单（`pigking`/`dragonfly`/`beequeenhivegrown`/`crabking`/`klaus_sack`/`moonbase`/`critterlab`/`stagehand`/`multiplayer_portal`/`oasislake`/`lava_pond`/`moon_fissure`/`hermitcrab` 等） | medium | `c_gonext` 白名单；快照验证位置 | 首批 |
| `give_item` | inventory | 给予物品 | `prefab: 白名单/^[a-z0-9_]+$`、`amount: 1..100` | medium | `c_give`；背包快照验证数量 | 首批 |
| `give_items` | inventory | 一次给予多种物品 | `items:[{prefab,amount}]`（最多 10 项） | medium | 服务端展开为多条命令并验证 | 首批 |
| `drop_all` | inventory | 丢弃全部物品 | 无 | high；确认 | `inventory:DropEverything`；快照验证 | 首批 |
| `reset_skill_tree` | character | 重置技能树 | 无 | high；确认 | `require("debugcommands") d_resetskilltree()` | 首批 |
| `remove_item` | inventory | 移除指定槽位/容器物品 | `slot`/`container` | high；确认 | 需验证 DST 物品栏接口后开放 | 验证后开放 |
| `teleport_entity`/`spawn_entity` | movement | 生成/移动生物到玩家附近 | `prefab`、数量/偏移 | high；确认 | 需验证并限制白名单；不属于首批 | 验证后开放 |
| `admin_add` | moderation | 设为管理员 | 无（目标玩家） | medium；确认 | 更新 adminlist；写审计；是否需要重载按 DST 验证 | 首批 |
| `admin_remove` | moderation | 取消管理员 | 无 | medium；确认 | 更新 adminlist | 首批 |
| `whitelist_add` | moderation | 加入白名单 | 无 | medium；确认 | 更新 whitelist | 首批 |
| `whitelist_remove` | moderation | 移出白名单 | 无 | medium；确认 | 更新 whitelist | 首批 |
| `ban` | moderation | 封禁（写黑名单并踢出） | 必填 `reason` | high；输入确认词 + 原因 | 先写 blacklist，在线才踢出；分别报告结果 | 首批 |
| `unban` | moderation | 解除封禁 | 无 | medium；确认 | 从 blacklist 移除 | 首批 |
| `message_player` | moderation | 向玩家发送提示/系统消息 | `message`（长度/字符集限制） | low/medium | 需验证 DST 定向消息实现；不采用任意外发 | 验证后开放 |
| `reset_player_save` | character | 清理玩家存档快照 | 无 | high；输入确认词；需停服 + 强制备份 | 文件级操作，不在动作脚本中实现；需产品确认后开放 | 验证后开放 |

> 规则：所有标记“需版本验证/验证后开放”的动作，必须先补 Go 模板测试并在目标 DST 版本测试服人工验证，才能出现在 `/api/v2/players/actions` 的启用列表；不得用原始控制台文本充当兜底实现。`prefab`、`poi`、文字模板均使用服务端白名单，禁止任意输入拼 Lua。
>
> 查询类能力（非操作）提供只读接口，不与动作混淆：`GET /api/v2/players`（已知/历史玩家列表，过滤/分页）、`GET /api/v2/players/online?world=`、`GET /api/v2/players/:kuId?world=`、`GET /api/v2/players/:kuId/history?from=&to=&types=`、`GET /api/v2/players/:kuId/inventory?world=&session=`、`GET /api/v2/players/operations`（操作历史）。`GET /api/v2/room/access-lists/:list` 供权限页管理名单（与 moderation 动作共享服务）。

### 7.4 玩家快照、身份与历史

- **Lua 脚本服务端化**：将 `static/customcommands.lua` 演进为带版本号的脚本（`//go:embed` 到 Go，启动前由 `runtime` 启动前钩子写入每个世界目录；不再要求手工同步静态文件，也不被 `StartBeforeMiddleware` 旧实现覆盖）。
- **请求/响应式快照**：
  1. 先注册目标世界日志监听并记录文件标识和偏移，再为本次采样生成唯一 `requestId`，向目标世界发送 Lua 命令：`print("@@DSTADMIN@@<requestId>@@<json>@@END@@")`（JSON 由脚本内健壮序列化器生成，避免 `ToJSONStr` 对空表/数组/特殊字符的歧义）；脚本采用 `playerstate` 版本号，输出 schemaVersion。
  2. 后端日志读取器从已记录偏移开始读取，处理分片与轮转，匹配 requestId 与起止标记，**等待超时（如 2s）**，不固定 sleep；解析失败/超时返回 `ERR_SNAPSHOT_TIMEOUT`。
  3. 单飞（同一世界同一时刻只允许一个快照请求）与短缓存（如 2s）避免重复命令；世界停止时返回明确状态而非空数组。
- **在线列表**：`GET /api/v2/players/online?world=Master`，`world` 可取任一实际世界 UUID 或 `all`（默认）。以下为单世界 `data` 示例；聚合响应按 `data.worlds` 返回各世界快照和 `data.errors` 失败明细，不能把超时或未采集解释为零在线。体征 `percent` 用 0–100 展示，比例动作 `value` 用 0–1，表单提交只换算一次。
  ```json
  {
    "worldUuid": "Master",
    "requestedAt": "2026-12-16T09:00:00Z",
    "players": [
      {
        "kuId": "KU_...",
        "steamId": "7656...",
        "name": "Wilson",
        "prefab": "wilson",
        "worldUuid": "Master",
        "day": 12,
        "health": {"current": 150, "max": 150, "percent": 100},
        "hunger": {"current": 120, "max": 150, "percent": 80},
        "sanity": {"current": 180, "max": 200, "percent": 90},
        "temperature": 25,
        "moisture": 0,
        "isGhost": false,
        "isInvincible": false,
        "position": {"x": 0, "z": 0},
        "equipment": {"hand": "...", "head": "...", "body": "..."},
        "inventorySummary": {"items": 8, "backpackItems": 4},
        "roles": ["admin", "whitelisted"],
        "sessionStartedAt": "2026-12-16T08:00:00Z"
      }
    ]
  }
  ```
- **玩家身份与历史**：按 `(cluster, kuId)` 聚合，缺少 KuId 的旧记录保留为未关联，禁止按昵称合并身份；聚合 `Connect`（SteamId、IP、SessionFile、最后连接时间）、`Spawn`（角色）、`PlayerLog`（加入/离开/死亡/复活/发言/公告）与 `PlayerOperation`；`GET /api/v2/players` 支持按名称/KuId/SteamId/角色/状态（online/offline/banned/whitelisted/admin）/世界过滤的分页列表；`GET /api/v2/players/:kuId/history` 合并事件与操作时间线（分页、时间范围、类型过滤）。离线玩家显示最后在线时间、最后连接 IP（按管理员可见）、累计游玩/死亡/登录统计（复用 `statistics`）。
- **详情**：`GET /api/v2/players/:kuId?world=` 返回在线快照（若在线）+ 身份/名单状态 + 最近事件 + 当前 session 信息；装备/背包实时物品来自快照；`GET /api/v2/players/:kuId/inventory` 返回存档只读快照（含捕获时间/session），UI 明确标注两个来源与时间，不混用。
- **跨世界说明**：DST 每个 shard 的 `AllPlayers` 仅包含本世界玩家；跨世界“全部玩家”由服务端逐个运行世界快照合并；跨世界动作需按目标世界分别提交，不在 v2 首版做跨世界传送。

### 7.5 前端玩家中心体验

- **页面结构（`/players`）**：
  - 顶部：在线数/总已知玩家/封禁数统计；世界筛选（全部/Master/Caves）；搜索（名称/KuId/SteamId）；状态/角色筛选；刷新与实时连接指示。
  - Tab：**在线玩家**（SSE 实时卡片/表格）、**全部玩家**（离线/历史分页列表）、**操作历史**（类型化审计查询）、**权限名单**（管理员/白名单/黑名单，复用 `/api/v2/room/access-lists/:list`）。
  - 在线行/卡片：角色头像/职业、名称、KuId（复制）、世界、天数、状态徽标（在线/幽灵/无敌/管理员/白名单/黑名单）、生命/饥饿/理智摘要、快捷动作；离线行：最后在线时间、最后角色/世界、IP（权限内）、封禁/白名单状态、操作历史入口。
- **玩家详情 Drawer**：
  - 头部：头像、角色、名称、KuId/SteamId（复制/脱敏）、世界/最后在线、天数、名单/状态标签。
  - Tab/分区：**概览**（实时体征、环境、位置、session/身份/名单状态）、**装备与背包**（实时快照 vs 存档快照分区并标时间）、**操作**（按后端动作目录分组：状态/生命周期/位置/物品/角色/管理；搜索、禁用原因、风险色、参数表单）、**历史**（事件 + 操作审计时间线）、**权限**（当前名单状态与管理动作）。
  - 快捷操作区保留常用高频动作（加满状态、加血/饥饿/理智、无敌、踢出、复活、传送到玩家/POI、给予物品），但全部由动作目录元数据驱动并由服务端执行。
- **执行体验**：
  - 单玩家：提交按钮 loading/禁用，按“提交中 → 已确认/待核实/失败”展示结果；需要验证的动作刷新详情与列表；明确未执行的失败保留上下文可重试。
  - 批量：勾选多玩家出现底部操作栏，按动作 `batchable` 启用；确认弹窗列出目标名单、世界、参数、风险；结果显示逐玩家明细（成功/失败/原因/错误码），部分失败可只重试确定未执行的失败项。
  - 高风险确认：`kill/despawn/drop_all/reset_skill_tree/ban/...` 使用 `ConfirmAction`，显示影响范围；`ban` 要求选择/填写原因并输入确认词；破坏性动作说明能否恢复及备份/停服条件。
  - 管理动作（ban/unban/admin/whitelist）完成后刷新名单状态；若 DST 需重载才生效，明确提示生效条件。
  - 反馈与刷新：动作成功后同时更新 `players`/`players/:kuId` 查询缓存并触发监控事件；实时更新通过 SSE，断线退化为轮询并显示状态。
- **高级控制台**：仍在世界详情独立 Tab，默认折叠并显示警告“原始 Lua 命令可破坏存档”；支持历史命令、结果审计；不与玩家动作面板混用，玩家页面不提供任意外发 Lua 输入框。

### 7.6 安全、权限与审计

- **禁止前端拼 Lua**：玩家动作、批量、AI/MCP 工具、自动化任务全部走 `playerops` 模板/白名单；模板注册表在 Go 代码内，前端只传 action + 参数；禁止透传任意 Lua 字段。
- **输入校验**：kuId 使用 `validate.KuID`（同世界存在/在线再校验）；prefab/POI 使用白名单/正则 + 长度限制；文本（reason/message）限制字符集与长度并做 Lua 转义；坐标/数值超界直接拒绝，不截断；单批上限 100，超限拒绝。
- **权限与确认**：沿用 session 用户身份作为 `operator`（禁止请求体传入）；高风险管理动作需 `confirm=true` + reason（部分需确认词）；`ban`/`unban` 等允许要求管理员权限（预留权限点 `player.manage`，默认登录管理员符合现有模型）；所有写操作支持 `Idempotency-Key`。
- **执行隔离**：按世界串行队列 + 最小间隔 + 每操作者/玩家限流；命令长度上限；日志标记解析有超时和大小限制；动作失败不得回退为裸控制台命令。
- **审计**：`PlayerOperation` 记录 operator、cluster、world、kuId/SteamId/name（快照时点）、action、params JSON（脱敏）、reason、confirm、requestId、jobId、status/errorCode/message、before/after、耗时；名单动作同时记录名单变化前后值；提供按操作者/动作/玩家/时间过滤。
- **文件与名单**：`adminlist.txt`/`whitelist.txt`/`blacklist.txt` 写入使用锁 + 原子写 + 备份；`ban` 的部分成功按第 7.3 节分步记录。
- **隐私**：IP/SteamId 仅管理员可见，可配置脱敏；日志与审计不记录 token/密码；前端只展示必要字段。

### 7.7 错误码、测试与验收

- **错误码**：`ERR_PLAYER_NOT_FOUND`、`ERR_PLAYER_OFFLINE`、`ERR_WORLD_NOT_RUNNING`、`ERR_INVALID_ACTION`、`ERR_INVALID_PARAMS`、`ERR_CONFIRM_REQUIRED`、`ERR_RATE_LIMITED`、`ERR_SNAPSHOT_TIMEOUT`、`ERR_ACTION_TIMEOUT`、`ERR_ACCESS_LIST_WRITE`、`ERR_OPERATION_UNCONFIRMED`。
- **后端测试**：
  - 动作目录元数据 schema；每个动作参数边界/非法类型/未知动作/禁用动作拒绝；Lua 模板转义注入用例（引号、反斜杠、换行、控制字符、伪造 kuId/prefab/poi）；白名单校验；
  - `set_godmode` 幂等（相同状态不重复发送）、`give_items` 展开与数量限制、`ban` 离线仅写名单、写失败不踢、踢失败仍保留封禁、在线专属动作的离线/未运行/找不到玩家错误；
  - 队列串行与限速、批量部分失败、1/2/100/101 个目标的同步与 Job 边界、确认标记/快照验证超时、幂等键重放、审计记录完整；
  - 身份/历史聚合分页过滤、快照标记分片/超时/单飞/缓存/版本不匹配。
- **前端测试与验收**：
  - `node --test` 覆盖动作目录/结果/错误码 Zod schema、参数表单校验纯函数、风险/确认映射、批量结果聚合；
  - 人工验收（测试服）：每个首批动作逐一执行并核对游戏内结果与详情刷新；`ban/unban/admin/whitelist` 名单生效与审计；批量操作部分失败明细；离线/停服错误提示；高风险确认词与 reason；历史/权限 Tab 与旧 `PlayerLog`/统计数据一致；移动端详情/批量栏可用。

---

## 8. 世界与人物监控专项设计

### 8.1 数据源

| 数据 | 来源 | 频率 | 说明 |
|---|---|---|---|
| 世界进程状态 | `game.Process.Status` / `game.LinuxWorldProcesses` / Windows `PsAuxSpecified` | 2–3s | running、CPU、RSS、VSZ、pid、端口 |
| 世界游戏状态 | Lua 快照（服务端脚本）：天数、季节、阶段、温度等 | 5s 或按订阅 | 需验证字段与 DST 版本兼容 |
| 在线玩家 | 玩家快照（第 7.4 节） | 3–5s（有订阅时）/按需 | 结构化字段与缓存 |
| 事件 | 多世界日志采集：`server_log.txt` / `server_chat_log.txt` | 实时 tail | 加入/离开/死亡/复活/发言/公告/生成/连接/控制台记录 |
| 任务 | `operation.JobService` | 状态变化实时 + 2s 兜底 | 长操作进度 |
| LuaJIT | `luajit.Service.Status` | 状态变化 + 页面打开/操作后 | 版本/模式/可更新/运行保护 |
| 系统 | 监控流 `system` 主题（旧 `/api/game/system/info/stream` 由 v1 适配） | 2s | 监控页聚合展示主机资源 |

### 8.2 后端组件

1. **Collector 多世界化**
   - 从 `level.LevelService.GetLevelList`/`level.json` 获取世界列表（含 Caves/自定义），为每个世界 tail `server_log.txt` 与 `server_chat_log.txt`；世界增删时动态更新 watcher（复用 `ReCollect` 思路）。
   - 解析器输出结构化事件 `Event{Type, Time, WorldUUID, Player..., Data}`：
     - 发布到 monitor Hub；
     - 写入 `Spawn/Connect/PlayerLog/Regenerate` 时保留房间和世界来源；按来源文件、轮转代次和偏移去重，重启、截断和重复订阅不得重复计数；
     - 修复 `getConnectInfo/getSpawnRole` 的 `LIKE %name%` 通配符问题（转义 `%/_` 或按精确字段查询）。
2. **Monitor Hub 与恢复协议**（`internal/service/monitor`）
   - `GET /api/v2/monitor/stream?topics=world,players,player,event,job,luajit,alerts,system&world=Master`。主题名与 SSE `event` 同名，另有控制事件 `snapshot`、`reset`、`ready`（重放完成，含当前水位）。返回 `text/event-stream`、`Cache-Control: no-store`，每 15s 发注释心跳，建议重试间隔 3000ms。所有订阅均按当前会话与目标范围过滤。
   - 同一房间的所有主题共享递增序号 `seq`，游标 `id` 为 `epoch:seq`，进程重启更换 `epoch`。环形缓冲按房间保留最近 500 条事件。先在同一水位注册订阅并取得一致快照，再发送 `snapshot` 和该水位之后的事件；慢客户端队列满则断开，不静默丢弃变更。
   - 原生 EventSource 自动续连使用 `Last-Event-ID`；客户端主动关闭重建时用 `?cursor=` 传最后已应用游标（请求头优先）。同范围且游标有效时严格重放其后事件再接实时流；游标过期、超前或 epoch 不符则发送 `reset` 和全量 `snapshot`。切换主题、房间、世界或账号不得复用旧游标。过滤可能造成序号跳跃，不能据此单独判断丢包。
   - `GET /api/v2/monitor/snapshot` 使用相同范围，返回 `epoch/seq`、世界与玩家、最近事件、告警、系统指标、任务和 LuaJIT 摘要。仅应用当前订阅代次的数据；同 epoch 忽略重复或较旧的序号，防止慢 REST 覆盖新事件。初始 REST 和 SSE 只需一个完整基线，不为每个组件各取一份。

3. **Sampler**
   - 单例服务（App 生命周期启动/停止），按订阅者需求或固定 2–3s 采样进程指标；玩家快照仅在有监控页面/玩家中心订阅或定时（5s）时执行，避免无谓控制台命令。
   - 环形缓冲：世界指标保留最近 1 小时（例如 3s 间隔 → 1200 点/世界）；玩家指标保留最近 15 分钟；内存上限固定；图表降采样在后端或前端完成。
   - 告警规则评估：见下表；带去抖/冷却时间（如 60s 内同一告警不重复推送）；告警事件带 `id/severity/rule/target/message/ts`，前端本地维护未读数（可选后端保留最近 100 条）。
4. **任务与 LuaJIT 联动**：`JobService` 状态变化发布 `job` 事件；LuaJIT 安装/更新/模式变更发布 `luajit` 事件，触发前端状态刷新。

```mermaid
sequenceDiagram
  participant C as Collector/Sampler
  participant Hub as Monitor Hub
  participant API as SSE Handler
  participant FE as Frontend
  FE->>API: GET /api/v2/monitor/stream?topics=...
  API->>Hub: Subscribe(topics, lastEventID)
  Hub-->>API: snapshot + cursor
  API-->>FE: event: snapshot
  C->>Hub: Publish(world/players/event/job/alerts)
  Hub-->>API: channel
  API-->>FE: SSE id/event/data
  FE->>API: 断线重连 Last-Event-ID
  API->>Hub: 重放环形缓冲 + 继续订阅
```

### 8.3 事件与快照 Schema

- `world`：
  ```json
  {"uuid":"Master","name":"Master","isMaster":true,"running":true,"pid":1234,
   "cpuPercent":1.2,"rssBytes":524288000,"vszBytes":1048576000,"uptimeSec":3600,
   "playersOnline":2,"day":12,"season":"spring","phase":"day","error":""}
  ```
- `players`（按世界，非空项见第 7.4 节）：
  ```json
  {"worldUuid":"Master","ts":"2026-12-16T09:00:00Z","players":[]}
  ```
- `event`：`{"type":"death","time":"...","worldUuid":"Master","name":"Wilson","kuId":"...","role":"wilson","detail":"..."}` 等。
- `job`：`{"id":42,"kind":"luajit.update","target":"Master","status":"running","progress":55,"message":"SHA-256 校验"}`。
- `alerts`：`{"id":"...","rule":"low_health","severity":"warning","target":{"kuId":"...","worldUuid":"Master"},"message":"...","ts":"..."}`。
- SSE 事件外壳：`event: players` / `data: {"epoch":"e1","seq":123,"ts":"2026-12-16T09:00:00Z","payload":{"worldUuid":"Master","players":[]}}` / `id: e1:123`。

### 8.4 告警规则（首批）

| 规则 | 条件 | 级别 | 冷却 | UI |
|---|---|---|---|---|
| `world_offline` | 期望运行但确认进程已停止超过 30s（排除计划停服与维护） | error | 2m | 世界卡片红色、铃铛、总览 |
| `world_start_error` | 启动/停止任务失败 | error | 按任务 | toast + 任务抽屉 |
| `low_health` | 在线玩家生命 <25% | warning | 1m/玩家 | 人物监控卡片红边、铃铛 |
| `low_hunger` | 饥饿 <15% | warning | 1m/玩家 | 同上 |
| `low_sanity` | 理智 <15% | warning | 1m/玩家 | 同上 |
| `player_death` | 日志死亡事件 | info/warning | 事件级 | 时间线 + toast（可配置） |
| `player_offline` | 连续两次成功的完整快照均缺失且未在其他世界出现；超时、截断、换世界不算离线 | info | 每玩家 | 时间线/监控列表 |
| `luajit_update_available` | 已安装且 `updateAvailable` | info | 每次状态变化 | 状态徽标，不弹 toast |
| `save_unhealthy` | 存档健康检查失败 | error | 页面打开/手动 | 房间健康 |

> 阈值后续可做成用户偏好（本地设置），但首版使用固定默认并在 UI 中显示阈值说明。

### 8.5 前端监控实现

- `RealtimeProvider` 在已登录 `AppShell` 建立单条监控 EventSource。网络错误或连续两个心跳周期无数据时关闭旧实例，由 Provider 独占重连（退避加抖动，上限 15s），不得与原生重连同时启动。收到首个有效快照或重放追平信号才标记在线；退出登录立即关闭流并清空缓存。
- SSE 事件更新 TanStack Query 缓存（`queryClient.setQueryData`）或在独立 `monitorStore` 维护环形历史；图表组件按节流后的数据渲染（避免每条事件重绘）。
- 轮询降级：SSE 未连接时，可见标签页由同一个 `useMonitorSnapshot` 用 `refetchInterval: 5000` 请求 `/api/v2/monitor/snapshot`，不重叠请求；`staleTime` 只表示新鲜度。重连追平后取消轮询和未完成请求；会话探测返回 401 时停止重试并跳转登录。
- 事件时间线最多保留 500 条；玩家/世界列表 `memo` 行组件；图表使用增量 `setOption`；切换页面不丢历史（store 保留最近一次快照）。
- 移动端监控：卡片列表 + 详情 Drawer；图表懒加载。

---

## 9. API 变更清单（汇总）

> 第 9.1 节列出关键新增能力，不是全量路由表；第 9.2–9.4 节对照旧行为。路径均按实际请求书写。每个切片交付时，以第 3.4 节的契约和测试补齐方法、路径和结果。

### 9.1 新增

| 方法 | 路径 | 所属 | 说明 |
|---|---|---|---|
| GET | `/api/v2/room/overview` | 房间 | 房间聚合总览（配置摘要、世界、进程、任务、LuaJIT、存档健康） |
| GET | `/api/v2/worlds/:uuid/preflight` | 世界 | 删除/清理/重启前预检（运行态、备份建议、端口/配置） |
| POST | `/api/v2/worlds/:uuid/actions` | 世界 | `action` 为 `start`、`stop`、`restart` 或 `clean`；返回 Job |
| POST | `/api/v2/room/actions` | 房间 | `action` 为 `start`、`stop` 或 `restart`，作用于全部世界；返回 Job |
| GET | `/api/v2/players/actions` | 玩家 | 动作目录/元数据（分组/参数 schema/风险/确认/验证方式/启用状态） |
| POST | `/api/v2/players/operations` | 玩家 | 执行类型化玩家动作（单/批量；长操作 202 Job；含 moderation 动作） |
| GET | `/api/v2/players/operations` | 玩家 | 操作历史（分页、按玩家/动作/操作者/时间过滤） |
| GET | `/api/v2/players/online` | 玩家 | 在线玩家结构化快照（按世界/全部合并） |
| GET | `/api/v2/players` | 玩家 | 已知/离线玩家分页列表（名称/KuId/SteamId/角色/名单状态/最后在线过滤） |
| GET | `/api/v2/players/:kuId` | 玩家 | 玩家结构化详情（在线快照 + 身份/名单状态 + 最近事件/session） |
| GET | `/api/v2/players/:kuId/history` | 玩家 | 玩家事件与操作审计聚合时间线（时间范围/类型过滤/分页） |
| GET | `/api/v2/room/access-lists/:list` | 房间 | 读取名单（`list: admins\|whitelist\|blacklist`），含条目元数据/最后修改 |
| PUT | `/api/v2/room/access-lists/:list` | 房间 | 按 `If-Match` 原子替换名单（校验/去重/备份/审计，与 moderation 共用服务） |
| GET | `/api/v2/luajit/catalog` | LuaJIT | 目标/安装列表与可用版本列表（内置兼容包 + 上游/缓存/可选目录，含缓存/当前安装/渠道/大小/SHA） |
| POST | `/api/v2/luajit/packages` | LuaJIT | 上传 ZIP 到缓存并校验归档/ELF/版本（201，不安装） |
| POST | `/api/v2/luajit/actions/download` | LuaJIT | 由节点从 HTTPS URL + SHA256 下载并缓存安装包（202 Job） |
| POST | `/api/v2/luajit/actions/install` | LuaJIT | 按 releaseId 从缓存/内置包安装（`source=runtime\|controller`，202 Job） |
| POST | `/api/v2/luajit/actions/uninstall` | LuaJIT | 卸载并恢复原版启动入口（扩展，202 Job） |
| POST | `/api/v2/luajit/actions/rollback` | LuaJIT | 重新安装上一可用的缓存版本（扩展，202 Job） |
| GET | `/api/v2/luajit/relay/:releaseId` | LuaJIT | Phase 6 Agent 传包：`Authorization: Bearer <单包 token>`，15 分钟有效 |
| GET | `/api/v2/monitor/stream` | 监控 | SSE 事件流（topics、Last-Event-ID） |
| GET | `/api/v2/monitor/snapshot` | 监控 | 当前快照与最近事件/告警（轮询降级） |
| GET | `/api/v2/monitor/alerts` | 监控 | 当前告警列表（可选，快照已含） |
| GET | `/api/v2/jobs`、`/api/v2/jobs/:id` | 任务 | 任务列表/详情（替代旧 `/api/operations/jobs`；SSE `job` 事件） |
| POST | `/api/v2/jobs/:id/cancel` | 任务 | 取消可取消的长期任务（下载/排队中的任务） |
| GET | `/api/v2/worlds/:uuid/logs/stream` | 日志 | 世界实时日志 SSE（独立连接） |
| GET | `/api/v2/preinstall` | 世界 | 返回预装模板列表；旧版仅有应用模板的 POST |
| GET | `/api/v2/runtime/targets` | Runtime | 本地/Agent 目标与 DST 安装列表（含能力/平台/在线状态） |
| GET | `/healthz`、`/readyz` | 系统 | 存活/就绪探针 |

### 9.2 改造

| 方法 | 路径 | 改造点 |
|---|---|---|
| GET | `/api/v2/luajit/status` | 增加 `refreshUpstream=true` 触发一次上游检查；返回 `canEnable/packageVersion/issues/needsRepair/latestVersion/updateAvailable/channel/revision/gameRunning/restartRequired` 等 |
| GET | `/api/v2/luajit/releases` | 合并内置兼容包、上游缓存、本地缓存、可选目录；`id=sha256`；`upstream` 优先、semver 降序；`refresh=true` 等价显式上游检查 |
| POST / DELETE | v1 `/api/luajit/install`、`/api/luajit/install-url`、`/api/luajit/releases/:id/install`、`DELETE /api/v2/luajit` | 保持旧同步语义，不把 202 或 Job DTO 返回给旧客户端；格式边界见 9.3 |
| PUT | `/api/v2/luajit/mode` | 必填 `worldUuid` 和 `mode`，返回保存模式、实际模式与 `restartRequired` |
| GET | `/api/world/overview`（v1） | v2 由 `/api/v2/monitor/snapshot` + SSE 替代；v1 适配保留并补充世界游戏状态字段 |
| GET | `/api/game/8level/players`、`/api/game/8level/players/all`（v1） | v2 使用 `/api/v2/players/online`；v1 内部复用结构化快照保持兼容 |
| GET | `/api/game/8level/status`（v1） | v2 使用 `/api/v2/runtime/status` / 监控快照；v1 增加进程/世界状态错误信息 |
| GET | `/api/operations/jobs`（v1） | v2 `/api/v2/jobs` 事件化（SSE `job`）并支持取消；v1 适配保留 |
| 采集器 | 内部 | 多世界 tail + Hub 发布；DB 表保持兼容 |
| 全部既有接口 | 路由/契约 | 迁移到 `/api/v2/*` 领域资源；统一错误包络/分页/SSE；v1 路径由适配器保留 |

### 9.3 兼容与废弃

旧客户端 `src/lib/http.ts` 的 `apiRequest` 和 `apiAction` 要求 `code === 200`，前者还要求非空 `data`。把长操作改成 202 或将“已受理”翻译为“成功”都会破坏原语义。

| 调用方与场景 | 迁移规则 | 必测结果 |
|---|---|---|
| 旧前端、脚本 → v1 | 适配器调用同一领域服务，保留旧方法、参数、大小写、状态码、包络或原始响应；同步接口等待执行结果，超出等待上限用旧错误形状提示结果待查并关联任务 | 原 Zod 客户端能读取成功和失败；任务未完成不报成功，超时不再次入队 |
| 新前端 → v2 | 仅使用 v2；新旧前端分别构建，不在页面里按错误码回退 v1。高级控制台迁至 `POST /api/v2/worlds/:uuid/console`，保留确认、限流和审计 | 新前端分别验证 200、201、202、4xx、5xx；无 v1 业务请求 |
| 旧 LuaJIT 客户端 | v1 `{mode}` 仍表示集群级选择，预检所有世界后整体提交或整体拒绝，不能随意选 Master。旧 `bin64` 包与 Mod 包不是别名；在旧布局上保留受锁保护的旧格式处理，切换前验证新旧安装、卸载及还原路径 | 旧格式不可无损映射时不切该安装，提示先迁移；混合模式不伪造单一状态，不让旧客户端静默覆盖 |
| 新前端 → 旧后端 | 不支持；先升级后端再切前端，回退时顺序相反 | 发布前核对后端版本、领域能力与资源清单；不满足则继续使用旧构建 |

从新前端成为默认版本开始，v1 维持至少两个发布周期。记录各旧路由调用量和客户端迁移情况，提前公告移除版本。满足第 11 章退役门槛后才删除适配器；前端书签重定向不随 API 退役删除。

### 9.4 v1 路径 → v2 领域迁移表

| v1 现有路径前缀 | v2 领域路径 | 说明 |
|---|---|---|
| `/api/version`、`/api/openapi.json` | `/api/v2/system/version`、`/api/v2/openapi.json` | 面板版本与接口规范，旧客户端版本检查保持原格式 |
| `/api/login`、`/api/logout`、`/api/user`、`/api/init`、`/api/change/password` | `/api/v2/auth/*`、`/api/v2/init`、`/api/v2/user` | 会话认证/初始化/用户 |
| `/api/game/8level/clusterIni`、`/api/game/config`、`/api/dst/config`、`/api/game/8level/{adminlist,whitelist,blacklist}` | `/api/v2/room/*`（含 `/config`、`/access-lists/*`）、`/api/v2/dst-config` | 房间配置与访问控制 |
| `/api/cluster/level` | `/api/v2/worlds`（GET/POST）、`/api/v2/worlds/:uuid`（GET/PUT/DELETE） | 世界 CRUD/配置 |
| `/api/game/preinstall`、`/api/dst/map/*`、`/api/game/archive` | `/api/v2/preinstall`、`/api/v2/worlds/:uuid/map/*`、`/api/v2/worlds/:uuid/save-summary` | 预装模板/地图/存档摘要 |
| `/api/game/8level/{start,stop,start/all,stop/all}`、`/api/game/clean/level`、`/api/game/update` | `/api/v2/worlds/:uuid/actions`、`/api/v2/room/actions`、`/api/v2/runtime/game-update` | 全部任务化；仅世界支持 `clean` |
| `/api/game/8level/status` | `/api/v2/runtime/status` 或监控快照 | 世界状态/进程指标 |
| `/api/game/8level/command` | `/api/v2/worlds/:uuid/console` | 高级控制台（高危、确认、审计） |
| `/api/game/log/stream`、`/api/game/level/server/log`、`/api/game/level/server/download`、`/api/game/dst-admin-go/log*` | `/api/v2/worlds/:uuid/logs/*`、`/api/v2/system/logs/panel` | 日志查询/流/下载 |
| `/api/game/system/info/stream` | `/api/v2/monitor/stream?topics=system` | 系统信息合入监控流 |
| `/api/game/8level/players`、`/api/game/8level/players/all`、`/api/player/inventory` | `/api/v2/players`、`/api/v2/players/online`、`/api/v2/players/:kuId`、`/api/v2/players/:kuId/inventory`、`/api/v2/players/:kuId/history` | 已知/在线玩家、详情、历史、背包快照 |
| `/api/game/8level/{adminlist,whitelist,blacklist}` 与玩家管理动作 | `/api/v2/room/access-lists/:list`、`/api/v2/players/operations`（`moderation` 分组） | 名单 CRUD 与玩家中心 ban/unban/admin/whitelist 动作共享服务与审计 |
| `/api/player/log*`、`/api/statistics/*` | `/api/v2/player-logs/*`、`/api/v2/statistics/*` | 玩家日志、统计 |
| `/api/luajit/*` | `/api/v2/luajit/*` | 第 6 章新接口，旧格式限制见 9.3 |
| `/api/world/overview`、`/api/world/console/records`、`/api/world/spawns`、`/api/world/connects` | `/api/v2/monitor/*`、`/api/v2/events/*`、`/api/v2/console-records/*` | 监控/事件/审计查询 |
| `/api/operations/jobs*` | `/api/v2/jobs*` | 任务中心 + SSE |
| `/api/mod/*`、`/api/game/mod-download/repair` | `/api/v2/mods/*`、`/api/v2/mods/repair-download` | 模组领域（拆分资源） |
| `/api/game/backup*`、`/backup/restore`、`/api/game/save/health` | `/api/v2/backups/*`、`/api/v2/save-health` | 备份/存档健康 |
| `/api/task*`、`/api/auto/check2`、`/api/fl-patch/*` | `/api/v2/tasks/*`、`/api/v2/auto-check`、`/api/v2/fl-patch/*` | 自动化 |
| `/api/fleet/agents/*` | `/api/v2/fleet/agents/*` | Fleet + Agent 协议 v2 |
| `/api/container/*`、`/api/system/diagnostics`、`/api/web/link`、`/api/kv`、`/api/ai/*`、`/mcp`、`/api/dst/home/*`、`/api/dst-static/*` | `/api/v2/container/*`、`/api/v2/system/diagnostics`、`/api/v2/web-links`、`/api/v2/kv`、`/api/v2/ai/*`、`/api/v2/mcp`、`/api/v2/lobby/*`、`/api/v2/dst-static/*` | 系统/工具/集成 |

---

## 10. 数据层、安全、性能与测试

### 10.1 前端数据层

- `@tanstack/react-query`：以会话代次、目标节点、安装和房间组成 `scope`，再按域和查询参数生成键，如 `[scope,'players','online',world]`、`[scope,'jobs',filters]`；切换上下文时取消旧查询、清理旧订阅，防止不同节点或同名世界串数据；SSE 事件驱动缓存更新；mutation 成功后精准失效；全局错误处理与重试（仅幂等 GET 重试，写操作不自动重试）。
- `shared/api/sse.ts`：EventSource 封装（重连、退避、去重、游标只保存在当前订阅内存中、订阅管理、页面隐藏降频）；与 `RealtimeProvider` 单例连接。
- 写请求按第 3.4 节管理 `Idempotency-Key`；`AbortController` 只能中止本次 HTTP 等待，任务取消必须调用专用接口；上传大文件使用 `XMLHttpRequest`/fetch progress（如需要）并配合 Job 进度。
- Zod schema：所有新接口落地前先补 `entities/*/schemas.ts` / `shared/api/schemas.ts` 与 `*.test.mjs`；v2 契约不兼容旧 GORM 字段名，统一 camelCase；v1 适配由后端完成，前端不保留旧 schema。

#### 10.1.1 后端数据与契约测试
- 每个领域 Service 单测覆盖成功/校验/错误码/幂等/锁冲突；文件/进程/锁通过接口 mock 或临时目录真实测试；旧库 fixture 跑迁移测试与回滚测试。
- Handler 契约测试：v2 状态码/包络/分页/错误码；v1 适配器兼容测试（旧路径响应形状）。
- 全量 API 文档：`/api/v2/openapi.json` 由实现生成或校验，前端 schema 测试至少覆盖新增/变更端点；禁止无 schema 的接口进入前端。

### 10.2 安全

- **禁止前端拼 Lua**：所有常规人物/世界动作走服务端模板与白名单；参数服务端二次校验；字符串参数转义/限制字符集；POI/prefab 白名单；在线专属动作要求目标仍在线且属于目标世界；名单操作不要求在线。
- **认证/授权**：除第 3.4 节列出的公开与专用协议外，面板业务接口全部在会话认证分组内；使用 `context.GetClusterName(ctx)`，不信任请求体中的 clusterName。
- **SSE 认证**：同源 Cookie；不把 token 放 URL；SSE 响应不缓存。
- **幂等与并发**：危险写操作要求 `Idempotency-Key`；长操作使用运行时锁/租约；重复提交返回同一任务或冲突。
- **LuaJIT 包与下载**：按参考实现强化——包 ≤256 MiB、解压 ≤1 GiB、条目 ≤20000；必需文件白名单 + ELF64 x86_64 校验 + `modinfo.lua` 版本校验；拒绝路径穿越/符号链接/特殊文件/重复条目；安装前按第 6.3 节检查运行库依赖；下载仅 HTTPS、指定 SHA-256、内容长度校验，用户 URL 不走代理；`<sha>.zip/.json` 原子写入（0600），缓存目录不可静态访问；内置包仅显式安装时展开；控制器传包使用 15 分钟单包凭据、不跟随重定向、不泄露给第三方。
- **LuaJIT 安装与恢复**：安装前执行安装根文件锁 + 全进程 `CheckStopped` + 未完成事务恢复；所有替换路径经 `safeParent` 校验；写前事务备份并保留 journal，失败自动回滚，回滚失败保留备份并报错；安装后校验 `CanEnable` 与包版本一致；Steam 更新覆盖后通过 `needsRepair` 提示修复/重装。
- **敏感信息**：列表、概览、差异、事件、报错和审计不返回密码或 `cluster_token` 原值；编辑表单区分未修改、明确清除与替换，掩码不得回写。授权查看或复制需独立显式操作，结果不进入持久缓存、日志或分享链接。
- **审计**：玩家操作、控制台命令、世界删除/清理、配置变更、LuaJIT 安装/更新/回滚/卸载、模式切换均记录操作者与结果。

### 10.3 性能预算与约束

- 首屏预算：生产构建、冷缓存、已登录直接打开 `#/dashboard`，统计首屏可交互前所有必需 JS（含静态依赖、预加载和首路由分包），各文件 gzip 后去重求和，目标 < 350 KiB。记录基线及最大分包；不得靠拆文件排除实际加载的依赖。未达标需优化或重新评审预算。Monaco 等非首屏依赖不得预载。
- SSE：每标签页 1 条监控连接 + 日志页按需 1 条日志连接；心跳 15s；单事件 payload 控制（玩家列表 < 100 人时全量，超过时截断/分页提示）。
- 采样：进程 2–3s；玩家快照 3–5s 且有订阅/页面可见时；无订阅时降低到 10–15s 或仅 REST 按需。
- 监控历史内存上限：世界按 3s 分桶，1200 点/世界/1h，玩家 15min；事件缓冲 500；超出丢弃最旧。
- 禁止无界轮询：所有 `refetchInterval` 必须可被 SSE 替代且有上限；页面隐藏时暂停或降频。
- 写操作串行化到世界维度，避免阻塞 screen；批量动作按批处理，避免每条命令一次 HTTP。

### 10.4 测试与验证

**构建与发布门禁（Phase 0 先落实，不是现状已通过的检查）**

1. 沿用独立前端仓库。核实 `FRONTEND_REPO` 指向实际维护的源码，将 `FRONTEND_REF` 固定到已验收的提交；记录后端 SHA、前端 SHA、Node/pnpm 版本、锁文件摘要、API 规范版本与 `web-dist` 摘要。远端仍使用 npm 时不得把本地 pnpm 验收结果冒充发布结果；先让目标提交、包管理器和工作流一致，再切换。目标以本地 `pnpm-lock.yaml` 为准，固定受 Vite 8 支持的 Node 22（≥22.12）和 pnpm 版本。
2. 在独立前端仓库根目录（CI 为 `web/`）依次执行以下命令。类型检查覆盖根 `tsconfig.json` 引用的应用和 Vite 配置；构建不能替代类型检查。

   ```sh
   pnpm install --frozen-lockfile
   pnpm exec tsc -b
   pnpm run lint
   pnpm run test
   pnpm run build
   ```

3. 同一次构建的 `web-dist` 供 Linux、Windows 发布包和容器镜像使用。检查 `dist/index.html` 及引用的资源均存在，实际启动发布包验证 `/`、`/assets`、`/misc`、字体、图标和 Hash 深链；入口不缓存，内容哈希资源长缓存。不依赖 Vite 开发服务器或仅在开发代理可用的路径。切换时先发布新资源后替换入口，保留上版资源供旧标签页加载，回退时按清单恢复。

**后端**
- 新增单元测试：
  - `playerops`：动作目录与参数边界/非法类型/禁用动作；Lua 生成转义（kuId/名称/引号/反斜杠/换行/控制字符/伪造 prefab/poi 注入用例）；`set_godmode` 幂等、`give_items` 展开限制；`ban/unban/admin/whitelist` 名单原子写入 + kick 独立结果；离线/世界未运行错误、批量部分失败与转 Job、队列限速、确认标记/超时、幂等重放、审计完整；身份/历史聚合分页过滤。
  - Lua 快照解析：标记匹配、分片行、超时、并发单飞、缓存、世界未运行。
  - `luajit`（参照 `lcy0828/dst-admin-go` 测试矩阵并按本项目适配）：Store 流式大小/SHA/归档失败不落地/内置包懒展开/排序；归档路径穿越、必需文件、ELF64、版本解析；`ldd` 输出解析；事务回滚/恢复/journal 校验/符号链接拒绝；上游响应校验与代理回退（`auto/direct/proxy`）；Service busy/运行中 409/不支持 422/任务结果一致性/进度字节/超时；`CheckStopped` 进程扫描与第三方 launcher 拒绝；每世界模式切换与 `needsRepair`。
  - `monitor`：Hub 订阅/重放/慢客户端淘汰、采样器启动停止、告警冷却、SSE 写入格式。
  - `collect`：多世界发现、Master/Caves 日志解析、通配符安全查询。
  - Handler：新接口 schema/状态码/幂等。
  - 全领域保真测试：`platform`（配置校验、迁移/回滚、Job 取消/进度、锁互斥、SSE 重放、限流/CSRF/幂等）；`room/world/runtime`（配置校验/差异、世界 CRUD 预检、重启编排、运行模式、命令队列、日志/系统流）；`mods`（搜索/安装/诊断/UGC/修复）；`backup/savehealth`（恢复保护/流式上传/健康检查）；`automation`（调度/自动检查/更新/FL 补丁）；`fleet/agent`（协议 v2/能力协商/传包 token/不回退）；`integrations`（工具权限/OpenAPI）。
  - v1 适配层：旧路径关键响应契约测试（登录、房间配置、世界列表、启动/停止、玩家列表、状态、任务、备份、模组、LuaJIT）。
  - 回归：`go test ./...`（CI 全量）；不跑无关慢集成测试（如需要 screen 的集成测试单独标注）。

**前端**
- `node --test`：Zod schema 测试（新增响应结构、SSE payload）、路由重定向纯函数、LuaJIT 状态机/更新可用性纯函数、告警阈值计算、权限/确认分级映射。
- 浏览器覆盖 375、768、1200px 三档及五语长文本；键盘完成导航、弹窗确认与焦点恢复。切换玩家 A→B 后 A 的迟到响应不得改写 B；两个标签同时保存配置时，旧版本收到 412 且草稿仍可比较。
- 浏览器人工验收清单（核心路径）：登录→总览 SSE；房间配置修改+校验；创建世界→编辑配置→启动→停止→重启任务；在线玩家列表与详情实时刷新；每个首批动作在测试服验证（尤其标注需验证项）；批量部分失败；LuaJIT 未安装→安装→可更新→更新（含运行中阻止、停止后更新、进度、重启提示、回滚、卸载）；模组安装/更新/诊断、备份恢复、定时任务、Fleet 远程操作；SSE 断开降级轮询与重连；旧路由重定向；移动端布局；暗/亮主题；`prefers-reduced-motion`。
- 数据迁移/回滚演练：按第 3.6 节使用脱敏旧库与配置副本；记录切换前、切换后、回退后的行数、校验值及新增数据处理结果。真实 DST 流程按[集成测试说明](dst-integration-test.md)在隔离测试服执行；环境不满足的跳过项必须单列，不计为实机通过。
- 若引入 Playwright/Cypress 作为后续增强，不在本轮强制要求。

---

## 11. 实施阶段与验收

> 按领域交付，不做全站一次切换。每个切片先冻结契约与旧行为样例，再实现服务和适配器，最后启用新路由。Phase 0–6 的新前端使用独立预览产物，旧站继续承担未迁移功能；预览导航不暴露空白页或不可用动作。Phase 7 才替换默认入口。

**每个切片的交付记录**：列出旧入口（方法 + 路径或 Hash + Tab）、新入口、数据读写方、依赖能力、契约样例、测试结果、回退版本和负责人。后端从 Gin 注册清单核对，前端从 `src/routes.tsx` 和各页 Tab 核对；每项必须有可执行的等价路径或已批准的变更说明。不能用新页面数代替旧功能覆盖率。

| 前置依赖 | 交付边界 | 不满足时 |
|---|---|---|
| Phase 1 → 2 | 先具备可查询的 Job、锁、会话和最小监控流，再迁移进程写入 | 仅开放只读预览 |
| Phase 2 → 3/4 | Phase 2 必须提供配置版本检查、名单写入、备份创建与可恢复性验证、世界日志、命令队列和运行状态；可复用现有服务，不等 Phase 6 重写 | 禁止清理、覆盖、删除和安装；未就绪能力不显示为可用 |
| Phase 3/4 → 5 | Phase 3 先验收本机，远端在 Phase 6 验收；Phase 4 接入已有事件通道与快照，Phase 5 再扩展采样、告警和多世界采集 | 单独标记未支持的 Agent 能力与缺失的历史来源 |
| Phase 6 → 7 | 冻结前后端与 Agent 版本组合，验证旧前端配新后端、全新组合、旧 Agent 能力不足、旧数据升级及页面回退 | 保留上一发布组合，不切默认入口 |

### Phase 0：架构基线、工程脚手架与切换机制
- 后端：确认 `internal/platform` 分层与 `internal/app` 组合根目录；搭建 v2 路由组（`/api/v2`）、v1 适配层框架、统一错误/响应/分页、请求 ID、幂等/CSRF/限流中间件骨架；冻结 API v2 响应/SSE/Job 契约；实现数据库版本化迁移框架与迁移前备份；确定前后端仓库/构建/发布方案（R1）。
- 前端：建立新 `dst-manage-web` 工程骨架（app/layouts/features/entities/shared、TanStack Query、v2 HTTP 客户端、SSE 客户端、Zod schema 目录、主题 Provider），替换 dev proxy 配置；建立第 10.4 节构建与产物门禁；保留旧构建用于回滚。
- 验收：`/healthz`、`/readyz` 与 `/api/v2/system/version` 状态及响应符合约定；v1 适配层能返回旧响应；数据库在新旧库 fixture 上升级/回滚测试通过；新前端空壳可构建并连本地后端。

### Phase 1：平台层 + 认证/初始化 + 设计系统与外壳
- 后端：落地配置校验、日志、错误/响应、校验、任务系统（含阶段/字节/取消/SSE）、锁（进程内租约 + 文件锁）、SSE Hub/事件总线、路径/fs/process 平台能力；重写 `auth`（登录/登出/用户/初始化/改密/白名单 IP）、`system` 诊断/健康/就绪探针；保留 `v1` 登录兼容；提供 `/api/v2/openapi.json`。
- 前端：完成设计 Token/动效体系/基础组件库（PageShell、PageHeader、DataTable、StatusPill、ConfirmAction、JobProgressDrawer、StateView 等）、AppShell/Sidebar/Topbar/RoomWorldSwitcher/CommandPalette、HashRouter 路由与旧路由重定向、登录/初始化页、全局错误边界/消息/主题/语言、全局任务中心与 SSE 连接状态。
- 验收：新登录/初始化流程与旧库兼容；任务/SSE/锁基础设施单测通过；登录后可进入已交付页面，未就绪入口不展示；移动端断点、暗/亮主题、`prefers-reduced-motion` 正常；`/api/v2/auth/*` 与旧 `/api/login` 均可工作。

### Phase 2：房间 + 世界 + Runtime 生命周期
- 后端：重建 `room`、`world`、`runtime`、`config` 领域：
  - 房间配置/访问控制/房间总览与健康检查/加入信息；配置校验、差异、保存前备份；
  - 备份创建与可恢复性验证、世界 CRUD/预检/配置编辑（`server.ini`、`leveldataoverride.lua`、`modoverrides.lua`）/模板预装/地图/存档摘要；删除/清理运行态保护；
  - Runtime 抽象（Linux/Windows/容器进程接口）、启动/停止/重启 Job、每世界 `runtimeMode` 读取与执行、命令队列/限速、控制台审计、世界日志流、系统信息 SSE、游戏更新/安装。
- 前端：房间页（配置/访问控制/启动控制/健康/初始化引导）、世界列表/详情/配置 Monaco 编辑器/世界生成/地图/日志/高级控制台/备份联动；真实 SSE 日志与进程状态；所有长操作接任务抽屉；旧 `/panel` 中相关页面重定向。
- 验收：完成“创建世界 → 修改配置/校验 → 启动 → 重启 → 停止 → 备份 → 清理/删除（先备份）”；并发/运行态冲突返回 v2 错误码并可恢复；v1 旧房间/世界接口仍通过适配层工作；后端平台/领域测试与前端 schema 测试通过。

### Phase 3：LuaJIT2 与运行模式
- 后端：按第 6 章与 `lcy0828/dst-admin-go` 参考实现完成 `luajit` 全量重写（Store/内置兼容包/显式上游检查与代理回退/归档、ELF 与依赖检查/事务安装与恢复/安装根锁+`CheckStopped`/202 Job 与进度/每世界 `game|luajit|arena-gc` 模式与 `needsRepair`）；Runtime 启动 switch 接入托管 launcher 与 `-lua_vm_type`；旧 `Bin` 配置兼容迁移；卸载/回滚扩展。
- 前端：LuaJIT 管理中心（目标/安装卡、版本/渠道列表、显式检查上游更新、下载缓存后安装、上传/URL、运行中停止引导、任务进度、模式选择与重启提示、修复/重装/卸载/回滚、错误映射）。
- 验收：第 6.5 全部测试与人工验收通过（内置兼容包安装、代理回退、409 运行保护、失败回滚/中断恢复、依赖失败提示、模式持久化、旧配置迁移）；非 Linux x64、非 64 位 DST 或独立分片容器显示不支持原因。

### Phase 4：玩家领域（快照、身份/历史、人物操作、名单管理、背包、日志、统计）
- 后端：实现 `playerstate`（内嵌版本化 Lua 脚本、请求 ID 标记、超时/单飞/缓存、身份/历史聚合）、`playerops`（动作目录/参数校验/模板转义/队列/确认验证/批量/审计/历史、moderation 动作）、复用 Phase 2 的 `room/access-lists`（接入玩家管理动作）、`playerinventory` 只读快照 DTO、`playerlog`/`statistics` v2；v1 复用新快照，移除固定延时反查日志；模型 `PlayerOperation`、迁移与索引。
- 前端：玩家中心（在线/全部玩家/操作历史/权限名单 Tab、详情 Drawer、实时体征、装备/背包实时与存档分区、动作面板、批量操作、确认分级/确认词/reason、执行结果、历史时间线）、玩家日志、统计图表、背包快照页；旧 `Panel/OnlinePlayers`/`TooManyItemsPlus` 迁移；`/panel` 重定向完成。
- 验收：第 7.7 全部测试与实机验收通过（首批动作逐项验证、注入/越界/离线拒绝、`set_godmode` 幂等、批量部分失败明细、队列限速、`ban/unban/admin/whitelist` 名单与审计一致、历史/身份聚合正确）；已确认结果在 3s 内同步到详情和列表；旧 players/inventory 接口经 v1 适配兼容；高风险确认/确认词/reason 有效；旧日志/统计数据在新历史视图一致。

### Phase 5：世界/人物监控与事件闭环
- 后端：多世界 Collector（全部世界日志、动态世界增删）、事件解析、Monitor Hub/SSE（replay/heartbeat/慢客户端）、采样器（世界指标/玩家快照按需）、告警规则、降级快照接口；`/api/v2/monitor/*`（含 `system` 主题）；旧轮询接口兼容适配。
- 前端：总览 Dashboard、世界监控、人物监控、事件时间线、告警中心/铃铛、图表（ECharts 懒加载）、SSE 连接状态与降级轮询、`visibilitychange` 降频。
- 验收：Master + Caves 事件均入库并可查；世界 CPU/RSS/在线/天数/玩家体征 SSE 实时；断线重连/降级/恢复通过；告警去重冷却正确；浏览器标签页切后台/恢复性能符合预算。

### Phase 6：其余业务模块全量迁移
- 后端：重写/拆分 `mods`（含修复、目录、诊断、UGC/ACF、任务化）、`backup`/`savehealth`（恢复保护/流式上传下载/快照 worker）、`automation`（schedule/autoCheck/update/flpatch，统一 worker/Job）、`fleet`/`agent` 协议 v2（能力协商、远程动作、传包 token、与本地共享 service）、`container`、`system`、`integrations`（AI/MCP/OpenAPI/lobby 代理/WebLink/KV）；全部接入 v2 与 v1 适配层。
- 前端：模组页面（搜索/目录/安装/更新/诊断/文件/UGC）、存档/备份/健康、玩家日志、系统/容器/诊断/定时任务/自动检查/FL 补丁/Fleet/工具（TooManyItems/CustomCommands/预装/地图）/WebLink/KV/帮助/GitHub；全部旧页面替换完成。
- 验收：所有旧功能在新 v2/新前端可达且行为等价；长操作全部走 Job；危险操作均有确认/审计；旧接口 v1 适配回归通过；Agent 与主站能力一致；各领域测试与前端测试通过。

### Phase 7：切换、清理与发布
- 前后端：默认启用新前端与新 v2 接口；观察期内保留 v1 适配层与旧二进制回滚包；完成数据迁移演练与升级/回滚验证；删除旧页面、旧路由组件（保留重定向）、旧 service/handler（不再被 v2 与适配层引用的）、旧依赖与死代码；清理文档/README/Swagger/配置示例；补齐 i18n 五语与可访问性/性能检查。
- 验收：`go test ./...`（CI 全量）和第 10.4 节前端门禁通过；升级演练（旧数据 → 新版本）与回滚演练通过；核心验收清单（房间/世界/LuaJIT/人物/监控/模组/备份/自动化/Fleet）全部通过；无遗留旧页面/旧接口调用；发布说明与迁移指南完成。

### 切换失败与退役条件

- **立即停写并回退受影响入口**：出现存档或名单不一致、重复执行、跨世界写入、无法恢复的任务或备份校验失败。登录、旧客户端关键流程、静态资源或核心路由回归也阻止继续放量。仅 SSE 不可用时先验证轮询与快照恢复；两者均失效则停用依赖实时状态的操作。
- **回退验收**：先撤新入口，再按第 3.6 节判断是否需要降级数据；核验旧端登录、房间与世界列表、任务最终状态、配置回读、最新备份和历史事件。恢复调度前确认没有第二个执行者。记录失败请求 ID、版本组合、数据差异与处置结果。
- **v1 退役**：至少经过两个发布周期，最后一个完整周期内无未迁移的已知调用方，旧路径使用记录已核对，公告期结束且迁移与回退演练通过。任一不满足则延长兼容，不按日期直接删除。Agent 协议按在线节点能力单独核对；前端旧书签持续保留。

---

## 12. 风险与待决策项

| 编号 | 风险/决策 | 说明 | 建议 |
|---|---|---|---|
| R1 | 发布源码与本地不一致 | CI 另行检出 `FRONTEND_REPO`，默认跟随 `main`，使用 npm；本地锁文件为 pnpm | 保持独立仓库，Phase 0 按第 10.4 节核实来源、固定提交和构建环境；产物无法追溯则不得发布 |
| R2 | 单集群 vs 多房间 | 后端 `ClusterMiddleware` 当前仅加载单集群；全量重构引入 `RoomResolver` 抽象但首版默认单房间实现 | 页面/接口按房间上下文设计；多房间数据模型与 Worker 注册支持预留，不作为 v2.0 强制验收项，切换前确认产品范围 |
| R3 | LuaJIT 仅 Linux x64 + 64 位 DST + Native Runtime | Windows/macOS/Linux ARM/独立分片容器无法在线安装（参照实现同样限制） | UI 与 Service 明确展示原因（`canInstall/reason`）；不要提供伪安装入口 |
| R4 | Lua 动作语义版本差异 | `c_setmoisture`、`c_goto`、`SetInvincible` 等在不同 DST 版本可能不同 | 动作需在目标版本测试服验证并加测试；未验证不开放 |
| R5 | 玩家快照依赖日志通道 | DST 控制台输出到 `server_log.txt`，大日志/轮转/缓冲可能影响 | 使用标记 + 超时 + 单飞 + 缓存；记录失败率；必要时降低采样 |
| R6 | SSE 连接与代理 | 部分反向代理缓冲/超时导致 SSE 断流 | 后端设置 `X-Accel-Buffering: no`、心跳；前端自动重连 + 轮询降级；文档提示 Nginx `proxy_buffering off` |
| R7 | LuaJIT 目录与网络 | 参照实现不依赖 `luajitCatalogUrl`：默认用内置兼容包，上游检查仅在显式点击时访问 GitHub；国内可走代理回退 | 引入内置兼容包 + 显式上游检查 + 可选自定义目录；未配置自定义目录仍可安装；上游检查失败不阻塞内置包与本地缓存 |
| R8 | 监控轮询负载 | 多玩家/多世界频繁执行控制台命令会影响游戏性能 | 按订阅与页面可见性采样；默认 3–5s；玩家数多时分批/限流；提供关闭监控的选项 |
| R9 | 配置保存覆盖 | 现有 `StartBeforeMiddleware` 每次启动覆盖世界 `customcommands.lua` | 以 Go 内嵌脚本为准并版本化；文档明确用户自定义需通过自定义命令 KV 或扩展脚本版本，避免静默覆盖 |
| R10 | 破坏性操作数据 | 删除世界/清理存档/恢复备份不可逆 | 强制确认 + 可验证的前置备份 + 运行态校验 + 审计 |
| R11 | 参考实现架构差异 | `lcy0828` 面向 Runtime Target + DST Installation + Agent（`targetId/installationId`、`runtime.luajit.v2`、文件锁/租约/事务），本项目当前单节点单集群，且现有模式用 `dstConfig.Bin` | 本期实现本机默认安装，Service/接口保留 target/installation 维度；按第 6 章映射表移植核心算法与安全机制，不照搬全部 Agent 协议；模式迁移兼容旧 `Bin` |
| R12 | 上游原包兼容性与 Steam 更新 | 上游包的 GLIBC/GLIBCXX 要求可能高于 Debian 12 默认版本，以目标机依赖检查为准；SteamCMD 更新可能覆盖托管启动入口 | 默认优先内置 Debian 12 兼容构建；安装前检查依赖并提示；检测 `needsRepair` 并提供修复/重装 |
| R13 | 全栈重构范围与周期 | 后端全领域 + 前端全页面同时重构，范围大，易出现“半迁移”状态与回归遗漏 | 严格按 Phase 0–7 领域切片；每领域先 v2 后端 + 适配测试再切换前端；每阶段可回滚、可独立验收；不跨阶段并行改同一领域 |
| R14 | v1 适配层漂移 | 旧 `/api/*` 适配层若复制业务逻辑会与 v2 行为不一致 | 适配层只做路径/DTO/包络转换，调用 v2 service；禁止在适配层写规则；用契约测试锁定旧关键响应；达到第 11 章退役条件后删除 |
| R15 | 数据迁移风险 | 版本化迁移、字段扩展、旧 `Bin`→`runtimeMode` 转换可能损坏用户配置 | 迁移前强制备份 DB 与关键配置文件；迁移事务化 + 校验 + 回滚；旧库 fixture 与升级/回滚演练纳入 CI/发布清单；只做增量不 DROP |
| R16 | 前后端并行开发契约漂移 | 前端完全重写时后端 v2 字段仍可能调整 | 契约先行：OpenAPI v2 + Zod schema + 示例 payload 评审通过后再实现；后端 Handler 契约测试与前端 schema 测试双向对齐；接口变更必须同步更新文档 |
| R17 | 旧 Agent 与协议升级 | Fleet/Agent 协议 v2 上线时旧 Agent 不支持新能力（LuaJIT/玩家操作/运行模式） | 能力协商 `capabilities`；能力不足返回明确错误并提示升级；控制器不静默回退到本机或其他节点；保持本地 Runtime 与 Agent 复用同一 service |
| R18 | 技术债清理不彻底 | 旧页面/旧 service/未使用依赖残留导致维护成本回升 | Phase 7 设删除门禁：无引用检查、dead code/依赖审计、路由清单与 API 清单核对；CI 禁止新增废弃路径/直接 fetch |

---

## 附录 A：旧路由 → 新路由映射

以 `dst-manage-web/src/routes.tsx` 及 `Panel`、`WorldPlayers`、`System` 的 `TAB_KEYS` 为基线。表中省略 `#`，例如 `/#/panel?tab=remote`。先解析 Hash 内的路径与查询参数，再按下表一次 `replace`；目标与当前地址相同则直接渲染。只保留目标页面认识的参数。未登录先保存站内目标，登录后恢复；无效目标进入 `/404`，不循环跳转。

| 旧路由 | 目标 | 规则 |
|---|---|---|
| `/`、`/dashboard` | `/dashboard` | 总览 |
| `/login`、`/init`、`/404` | 原路径 | 登录、引导与错误页；未知路径进 `/404` |
| `/userProfile` | `/system/profile` | 个人信息、修改密码 |
| `/panel`、`/panel?tab=panel` | `/room?tab=runtime` | 原默认是 GameOperator；保留启动控制与在线玩家入口；未知 Tab 同默认 |
| `/panel?tab=remote` | `/worlds/:uuid/console` | 按下方世界选择规则解析，不自动执行命令 |
| `/panel?tab=tmi`、`/toomanyitemsplus` | `/tools/toomanyitems` | 物品管理 |
| `/panel?tab=commands` | `/tools/custom-commands` | 自定义命令列表 |
| `/panel?tab=commandsEdit` | `/tools/custom-commands/edit` | 命令编辑 |
| `/panel?tab=operations` | `/system/jobs` | 可刷新的任务列表，支持打开任务抽屉 |
| `/world`、`/world/cluster`、`/home`、`/home/clusterIni` | `/room` | 房间配置 |
| `/world/players`、`/world/players?tab=admin`、`/home/adminlist` | `/room/access?tab=admin` | 原默认是管理员；未知 Tab 同默认 |
| `/world/players?tab=whitelist`、`/home/whitelist` | `/room/access?tab=whitelist` | 白名单 |
| `/world/players?tab=blacklist`、`/home/blacklist` | `/room/access?tab=blacklist` | 黑名单 |
| `/world/players?tab=inventory` | `/players/inventory` | 存档背包，保留有效玩家和世界筛选 |
| `/world/levels`、`/level2`、`/levels`、`/levels/levels` | `/worlds` | 世界列表 |
| `/world/mod-selector`、`/levels/selectorMod` | `/tools/mod-selector` | 保留 Assembly 跨世界模组配置，不降级为模组搜索 |
| `/world/preinstall`、`/levels/preinstall` | `/tools/preinstall` | 预装模板 |
| `/world/map`、`/levels/genMap` | `/worlds/:uuid/map` | 地图 |
| `/world/overview` | `/monitor` | 世界监控 |
| `/mods`、`/mod`、`/mod2` | `/mods` | 模组列表 |
| `/mods/add/:modId` | 原路径 | 保留有效 `modId`，不得丢失详情参数 |
| `/backups`、`/backup` | `/backups` | 备份与存档健康 |
| `/players/logs`、`/playerLog` | `/players/logs` | 玩家日志 |
| `/system`、`/setting` | `/system/config` | 默认、`tab=config` 或未知 Tab |
| `/system?tab=tasks`、`/system?tab=luajit`、`/system?tab=diagnostics`、`/system?tab=container`、`/system?tab=theme` | `/system/:tab` | 仅上述枚举可直接映射为子路径 |
| `/system?tab=autoUpdate`、`/system?tab=autoRestart`、`/system?tab=autoMod` | `/system/automation?tab=:tab` | 保留原自动化类别 |
| `/fleet` | `/system/fleet` | 多节点 Agent |
| `/fl-patch` | `/system/fl-patch` | FL 补丁 |
| `/lobby` | `/tools/lobby` | 大厅与服务器列表 |
| `/links`、`/link` | `/system/links` | Web 链接 |
| `/help` | `/system/help` | 帮助 |
| `/github` | `/system/about` | 关于 |

**世界选择规则**：优先使用链接中显式指定且存在的世界；未指定时使用仍有效的当前选择或唯一世界。显式目标已删除、多世界无法判断或列表为空时进入 `/worlds`，保留目标 Tab 意图并提示选择或创建，不能写死 `Master`。路由测试逐项覆盖表中入口、异常 Tab、未登录回跳、浏览器后退、刷新和目标缺失。

## 附录 B：关键文件索引（改造入口）

**后端：目标结构（新写/迁移入口）**
- `cmd/server/main.go`、`cmd/agent/main.go`：既有入口，仅作调用关系对照，不在本次 Go 改造范围内
- `internal/app/{app.go,dependencies.go,lifecycle.go}`：组合根/DI/启动停止（替代 `internal/api/app.go` 单体装配）
- `internal/platform/{config,database,errors,response,validate,auth,jobs,locks,sse,events,paths,process,fsutil}`：平台层
- `internal/api/router/`、`internal/api/handler/`、`internal/api/middleware/`：v2 路由 + v1 适配层、薄 Handler、中间件
- `internal/service/{auth,room,world,runtime,luajit,player,playerops,playerstate,playerinventory,playerlog,statistics,monitor,collect,logs,mods,backup,savehealth,automation,fleet,container,integrations,system}/`：领域服务
- `internal/worker/`：collector / monitor sampler / schedule / autoCheck / backup snapshot 后台组件
- `internal/agent/`、`cmd/agent/`：Agent 协议 v2；`internal/model/`：GORM 模型（新增 `player_operation.go` 等，保留历史表）
- `internal/service/luajit` 参考实现来源：`lcy0828/dst-admin-go` 的 `internal/luajit/{service.go,store.go,installer.go,archive.go,dependencies.go,transaction.go,bundled.go,upstream.go,github.go,download.go,packages/*}`、`agent/luajit_operations.go`、`shared/luajit.go`、`internal/httpapi/luajit_handler.go`、`deploy/luajit/`、`docs/luajit-installation.md`
- 待迁移/重写的现有入口（仅作对照）：`internal/api/app.go`、`internal/api/router.go`、`internal/api/handler/*.go`、`internal/service/**`、`internal/collect/collect.go`、`internal/middleware/{auth,cluster,idempotency,start_before}.go`、`internal/config/config.go`、`internal/database/sqlite.go`、`static/customcommands.lua`

**前端：目标结构（全新重写）**
- `dst-manage-web/{vite.config.ts,package.json,tsconfig*.json,.env.example}`：构建与开发代理配置
- `src/app/{providers,router.tsx,queryClient.ts}`、`src/layouts/{AppShell,Sidebar,Topbar,CommandPalette}`
- `src/features/{dashboard,rooms,worlds,players,monitor,luajit,mods,backups,logs,system,fleet,tools}/`
- `src/entities/*`（领域 DTO/查询/SSE 更新）、`src/shared/{api,ui,hooks,lib,i18n}`、`src/styles/{tokens,motion,base}.css`
- 待删除/替换的旧前端：`src/pages/*` 旧页面（见 5.9 处置表）、`src/lib/{http.ts,query.ts}`、`src/store/*` 旧结构、`src/layout/*`、`src/api/validated/*`、`src/lib/schemas/*` 旧 schema、`src/types/*`、旧测试中依赖旧响应结构的部分；迁移的仅限纯工具函数/资源/翻译词条。

---

## 附录 C：旧实现处置清单（重构验收时核对）

| 类别 | 旧实现 | 处置 |
|---|---|---|
| 后端单体装配 | `internal/api/app.go` 大段服务/路由/生命周期装配 | 拆入 `internal/app` + `api/router`，在 `internal/api` 保持现有入口调用契约 |
| 后端平台能力 | `internal/service/operation/*`、`internal/pkg/response`、`internal/middleware/*`、`internal/config`、`internal/database/sqlite.go` | 迁移实现至 `internal/platform/*`，旧包在 v2 迁移完成后删除；兼容包名不做长期保留 |
| 房间/世界/进程 | `service/{game,level,levelConfig,gameConfig,dstConfig,dstPath,archive,preinstall,dstMap,gameArchive,flpatch,update,container}`、对应 handler | 按领域合并/重写；旧文件删除（执行前以 v2 + v1 适配覆盖测试为准） |
| 玩家/统计/日志 | `service/{player,playerinventory,playerlog,statistics,world}`、`collect/collect.go`、`handler/{player_*,world,statistics,level_log}*` | 按第 7/8 章重写；删除旧固定延时日志反查，保留标记解析和事件采集；事件表保持兼容 |
| LuaJIT | `service/luajit/{luajit.go,catalog.go}`、`handler/luajit_handler.go` | 按第 6 章参考实现全量替换；旧接口由 v1 适配层委托 |
| 模组/备份/自动化/Fleet | `service/{mod,moddownload,backup,savehealth,schedule,autoCheck,fleet,webLink,kv}`、对应 handler、`internal/agent` | 重写/拆分/任务化；Agent 协议升级为 v2，旧协议适配达到第 11 章退役条件后删除 |
| 前端页面 | `src/pages/*`（50+ 页面/组件）、旧布局/路由/导航/store/hooks/样式 | 全部按 4/5 章重写；旧目录删除；路由重定向保留在 `app/router.tsx` |
| 前端数据层 | `src/lib/{http.ts,query.ts}`、`src/api/validated/*`、`src/lib/schemas/*`、`src/types/*` | 删除并用 `shared/api` + `entities/*` 重写；旧 schema 测试同步替换 |
| 旧路由/旧接口 | `/api/*` v1 接口、旧前端路径、`/api/operations/jobs*` 等 | v1 适配层按第 11 章退役，前端书签重定向持续保留 |
| 静态资源/配置 | `static/customcommands.lua`、模板文件、`config.yml` 示例 | 自定义命令脚本改为 Go 内嵌版本化；模板保留并校验；配置文档补充 v2 字段/环境变量 |
