# ZigProbe 完整产品实现计划

## Summary

构建一套受 Nezha 启发的完整监控与运维平台：`Zig` 探针通过带 token 的 `WebSocket` 长连接入 `Go` 宿主端；宿主端负责探针接入、状态聚合、站点/端口监控调度、告警引擎、任务下发、Web terminal 代理、`SQLite` 持久化和前端 API；`Vite` 前端作为完整控制台，提供多探针管理、实时状态、历史指标、监控目标、告警、任务和终端入口。

第一版按“单机可完整闭环”的产品做，不拆外部时序库，不接外部身份系统。安全边界定为：探针侧预共享 token，控制台侧本地账号登录 + 基础 RBAC。指标历史保留短期聚合历史，默认支撑近 30 天展示与告警回溯。

## Implementation Changes

### 1. 仓库与子系统
- 建立 monorepo：`host/`、`agent/`、`web/`、`docs/`。
- `host/` 划分 7 个子系统：接入网关、探针注册/目录、状态聚合、监控调度器、告警引擎、任务/终端服务、HTTP/WS API。
- `agent/` 划分 4 个子系统：配置与启动、WS 会话、模块运行时、任务/终端执行器。
- `web/` 划分 6 个域页面：概览、探针、监控目标、告警、任务、设置/用户。

### 2. 探针协议与 Zig 端能力
- 统一消息信封：`type`、`version`、`agent_id`、`session_id`、`timestamp`、`seq`、`payload`。
- 入站消息固定为：`hello`、`auth`、`capabilities`、`telemetry`、`heartbeat`、`task_result`、`terminal_data`、`terminal_closed`。
- 出站消息固定为：`auth_result`、`task_assign`、`task_cancel`、`terminal_open`、`terminal_input`、`terminal_resize`、`error`。
- Zig 首批内置模块固定为：
  `host_info`：主机名、平台、架构、内核、探针版本。
  `system_health`：CPU、内存、磁盘、负载、网络累计值。
  `process_snapshot`：基础进程/服务状态快照。
  `site_probe_runner`：执行 HTTP/TCP/Ping/SSL 检查。
  `task_executor`：执行受限命令任务。
  `terminal_bridge`：伪终端桥接，收发字节流。
- `agent_id` 是稳定身份，`session_id` 每次连接重建。
- 模块按“模块名 + 模块版本 + 结构化 payload”上报，不为单一指标硬编码独立协议。
- 第一版不做热插拔插件，但模块注册模型必须允许后续新增。

### 3. Go 宿主端核心能力
- WS 接入层负责 token 校验、协议版本校验、限流、连接生命周期和错误关闭。
- 状态机固定为：`registered`、`online`、`stale`、`offline`、`disabled`。
- 探针目录负责身份登记、token 摘要存储、标签分组、显示名与备注。
- 状态聚合层维护“最近值视图”和“短期历史桶”，历史按分钟/小时聚合存库。
- 监控调度器负责站点/端口/SSL/Ping 监控计划，并把执行任务下发给指定探针。
- 告警引擎支持阈值类和可用性类规则，首版动作支持站内事件和 Webhook。
- 任务服务支持一次性任务与计划任务；计划任务先做 cron 表达式的子集。
- Web terminal 由宿主端代理浏览器与探针之间的字节流，默认只允许管理员和操作员访问。
- 控制台鉴权采用本地账号 + 会话管理 + RBAC。
  角色固定为：`admin`、`operator`、`viewer`。
- 前端实时更新统一走宿主端到浏览器的 WS，不让浏览器直接碰探针。

### 4. SQLite 数据模型
- `users`、`sessions`、`roles`：本地账号、登录会话、角色映射。
- `agents`：探针身份、名称、标签、系统摘要、当前状态、首次/最近出现时间。
- `agent_tokens`：token 摘要、启停状态、轮换时间。
- `agent_sessions`：连接会话、上线下线时间、断开原因、客户端版本、最近心跳。
- `agent_capabilities`：模块名、模块版本、启用状态、最近上报时间。
- `metric_latest`：每个探针每个模块的最近快照。
- `metric_history`：分钟级/小时级聚合历史，保存近 30 天。
- `monitor_targets`：HTTP/TCP/Ping/SSL 监控目标及调度配置。
- `monitor_results_latest`、`monitor_results_history`：最近结果和聚合历史。
- `alert_rules`、`alert_incidents`、`alert_deliveries`：规则、触发实例、通知记录。
- `tasks`、`task_runs`：任务定义、执行记录、计划触发记录。
- `terminal_sessions`：终端打开者、目标探针、起止时间、关闭原因。
- `events`：认证失败、状态变化、规则触发、任务失败、终端异常等统一事件流。

### 5. Vite 完整控制台
- 仪表盘：在线/离线探针、告警数、监控目标健康度、任务最近结果、关键趋势。
- 探针列表页：状态、最近心跳、负载摘要、标签、监控归属、异常标记。
- 探针详情页：基础信息、实时状态、历史图表、模块能力、最近事件、任务入口、终端入口。
- 监控目标页：HTTP/TCP/Ping/SSL 目标列表、目标详情、最近结果、证书到期提示。
- 告警页：规则管理、当前告警、历史事件、投递状态。
- 任务页：一次性任务、计划任务、运行记录、失败详情。
- 终端页：浏览器内终端会话、窗口大小同步、断线提示、权限检查。
- 设置页：用户、角色、探针 token、系统参数。
- UI 方向固定为高信息密度控制台，优先表格、状态标签、时间线、趋势图和结构化面板，不做大屏风格。

## Public APIs / Interfaces

- Zig 配置字段固定为：
  `host_ws_url`
  `agent_id`
  `token`
  `heartbeat_interval`
  `enabled_modules`
  `site_probe_concurrency`
  `task_exec_policy`
  `terminal_enabled`
- 宿主端 HTTP API 固定覆盖：
  认证登录/登出、用户信息、探针列表/详情、历史指标、监控目标 CRUD、告警规则 CRUD、任务 CRUD、执行记录、终端会话管理。
- 浏览器实时 WS 固定推送：
  探针状态变化、最新指标更新、监控结果变化、告警事件、任务状态变化、终端会话状态。
- 任务接口第一版只支持白名单命令和超时/并发限制，不开放任意 root 操作。
- 终端接口第一版只支持单跳代理，不做录屏回放和文件传输。
- 协议版本通过 `version` 显式协商；不兼容时宿主端拒绝接入并生成事件。

## Delivery Order

1. 打通底座：Go 宿主、Zig 探针、WS 握手、认证、状态机、探针列表。
2. 加上模块化上报：主机信息、系统健康、最近值展示、短期历史落库。
3. 完成完整控制台骨架：登录、RBAC、仪表盘、探针详情、事件流。
4. 接入监控调度：HTTP/TCP/Ping/SSL 目标、结果展示、历史曲线。
5. 接入告警：规则、触发、事件流、Webhook。
6. 接入任务系统：一次性任务、计划任务、结果查看。
7. 接入 Web terminal：终端代理、会话控制、权限与审计。
8. 做收尾：错误处理、断线重连、批量测试、文档和部署说明。

## Test Plan

- 协议测试：握手、错误 token、版本不兼容、重复 `agent_id` 重连、乱序或重复 `seq`。
- 宿主端测试：状态机流转、历史聚合、监控调度、告警触发/恢复、任务超时、终端会话回收。
- Zig 端测试：模块注册、周期上报、站点探测执行、任务执行结果、终端桥接稳定性。
- 数据层测试：探针/目标/规则/任务 CRUD，历史写入与查询正确性。
- 前端测试：登录与 RBAC、列表筛选、详情图表、告警流、任务执行态、终端入口权限。
- 端到端场景：
  新探针首次注册。
  多探针在线并持续上报。
  HTTP 目标失败后触发告警并恢复。
  下发一次性任务并返回结果。
  打开 Web terminal、调整窗口、主动断开。
  探针失联后进入 `stale/offline` 并在控制台实时体现。

## Assumptions

- 宿主端只实现 `Go` 版本；`Rust` 不在本轮范围。
- 时序历史采用 `SQLite` 聚合存储，不引入独立时序数据库。
- 控制台用户认证固定为本地账号 + RBAC，不接 OAuth/OIDC。
- 告警通知首版只做站内事件和 Webhook，邮件/IM 渠道后补。
- 任务与终端以“可控、可审计、默认收敛权限”为原则，不追求完全开放的远程管理能力。
- 前端由我们全新设计，不依赖外部现有项目样式。