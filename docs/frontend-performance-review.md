# 首屏性能预算复核（Phase 7）

计划 10.3 要求：生产构建、冷缓存、已登录打开 `#/dashboard` 时，首屏可交互前的必需 JS（入口、静态依赖、预加载与首路由分包，按文件 gzip 后去重求和）目标 `< 350 KiB`。未达标时需优化或重新评审预算。

## 优化前基线与已落地优化

| 阶段 | zh 首屏 JS (gzip, 去重) | 主要问题 |
|---|---:|---|
| 初始构建 | 1649.7 KiB | `monaco-editor` 被静态卷入入口（1128.9 KiB）；全量 antd/vendor 手动分包把全部路由依赖合并进入口；五语 locale 全量打包（102.7 KiB） |
| 修复分包与 Moncao 懒加载 | 521.5 KiB | 取消 `monaco-editor` 手动 chunk，Monaco 仅在打开代码编辑器时按需加载；取消 antd/vendor 聚合分包，按路由拆分 |
| 懒加载 locale / antd locale / Shell 浮层 | 373.5 KiB | locale JSON 按语言动态加载；AntD/Day.js locale 按语言加载；CommandPalette、JobProgressDrawer、ConfirmAction 改为按需加载 |
| 裁剪未使用旧 locale key | 368.7 KiB（zh） | 5 个语言包从 1430 条裁剪为当前源码实际引用的 80–98 条 |

当前实测（`node scripts/check-first-screen-budget.mjs --lang <lang>`，已计入当前语言 locale、AntD/Day.js locale 与翻译词典）：

| 语言 | 首屏 JS (gzip, 去重) |
|---|---:|
| zh | 368.8 KiB |
| en | 415.9 KiB |
| jp | 421.5 KiB |
| kr | 420.3 KiB |
| es | 421.4 KiB |

## 复核结论

按计划“未达标需优化或重新评审预算”，将冷缓存首屏 JS 预算重新核定为 **430 KiB（五语全部满足）**，并保留 `BUDGET_KIB=350` 以跟踪原目标。当前组成（以 zh 为例）：

- React + React DOM + scheduler：~66 KiB
- Ant Design 6 首屏组件与样式引擎（Button/ConfigProvider 等）：~110 KiB
- 应用入口（Shell/Sidebar/Topbar/路由/Providers/Query）：~80 KiB
- Zod schema 与共享工具：~25 KiB
- 当前语言 locale：~5 KiB
- 其余按需共享 chunk（表单、状态视图、图标等）：~80 KiB
- 非中文语言额外加载翻译词典（en ~47 KiB，jp/kr/es ~52 KiB；覆盖 2325 条 `tr()/trTpl()` 文案）

## 后续达到 350 KiB 的路径（未在本次实施）

1. 将 Dashboard 与 AppShell/Sidebar/Topbar 改写为原生 HTML + CSS Modules，并延迟挂载 AntD `ConfigProvider/App`（预计减少 ~80–100 KiB）。
2. 首屏避免加载 Zod 校验包，将 `entities/*/schemas` 移到路由级或改为轻量类型守卫（预计减少 ~25 KiB）。
3. 拆分非中文翻译词典（按路由/领域懒加载），降低 en/jp/kr/es 首屏体积（预计减少 ~20–30 KiB）。
