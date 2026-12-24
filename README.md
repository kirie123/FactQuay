# FactQuay · 事实港

独立部署、供人和 Agent 共用的业务数据服务。能回答四个问题。**这条信息从哪来？上次以来变了什么？谁在处理？这次操作到底有没有成功？**

**开发预览版**　提供 Go 服务、PostgreSQL 存储、网页核对、CLI 和 MCP（stdio 及无状态 HTTP）。建议在隔离环境使用合成数据试跑。下文及 docs 中的设计目标不代表所有能力均已完成，不建议托管生产数据。

**[本地启动与第一条提案](docs/quickstart.md)** · [实现与测试记录](docs/verification.md) · [接口设计](docs/interfaces.md)

支持从空库启动和独立运行，不要求部署大模型或聊天平台。需要持续收集资料时，由获准的外部程序调用采集接口。

## 销售工作台

同一企业可以并行管理多笔商机。每笔商机独立记录参与角色、沟通方向、下一步和销售阶段。销售人员核对跟进，分析员提出变更建议，主管审批。已接入外部主库的租户继续由上游管理正式商机。

[数据模型和操作](docs/sales.md) · [商机评审 Skill](skills/deal-review/SKILL.md) · [销售模拟](internal/server/deal_test.go)

## 代码导航

从仓库根目录执行 `go build -o factquay ./cmd/factquay` 或 `go run ./cmd/factquay --help`。Windows 可将输出名改为 factquay.exe。容器启动命令和数据卷沿用原配置。

| 目录 | 职责 | 从这里开始 |
| --- | --- | --- |
| [cmd/factquay](cmd/factquay) | 单一可执行文件入口 | [main.go](cmd/factquay/main.go) 区分普通客户端、运维和服务启动 |
| [internal/api](internal/api) | 客户端和服务端共享的输入类型与标识符规则 | [types.go](internal/api/types.go) |
| [internal/client](internal/client) | 统一命令目录、HTTP 客户端、CLI、MCP 工具 | [endpoints.go](internal/client/endpoints.go) |
| [internal/server](internal/server) | 鉴权、租户隔离、事务、业务流程与服务端测试 | [http.go](internal/server/http.go) → [transaction.go](internal/server/transaction.go) → [records.go](internal/server/records.go) |
| [internal/postgres](internal/postgres) | 表结构、索引、行级策略和应用授权，供 Go 与 Compose 共用 | [schema.sql](internal/postgres/schema.sql) 和 [grants.sql](internal/postgres/grants.sql) |
| [web](web) | 嵌入二进制的人工核对页 | [review.html](web/review.html) |
| [deploy/postgres](deploy/postgres) | 部署角色、定期维护、隔离恢复脚本 | 操作前阅读[恢复手册](docs/recovery.md) |
| [examples](examples) · [tests](tests) | 外部调用示例、浏览器脚本和整体验证入口 | [feed.py](examples/feed.py) · [verify.ps1](tests/verify.ps1) |
| [docs](docs) | 使用说明、设计目标和测试证据 | [启动](docs/quickstart.md) · [实测](docs/verification.md) |

Go 测试和被测包放在一起。修改业务流程时先从 internal/server 下的 workflow、sales、scan、jobs、sync 对应文件入手。业务写入共用一次授权检查、事务、事件与回执处理。新增可调用操作时同步检查客户端目录和接口验收。

## 一天的使用过程

早上，两个搜索主题都找到工厂的一份公告。销售只领一次，工程师可以同时补充资格反证。中午，公告改了截止日，旧审批会被拦住。下午，主管确认参与，销售看到负责人和下一步。夜间补采重读一千份原文，第二天只呈现实质变化，另列哪些来源中断。取消宿主安装后，团队仍能用独立审阅页和 CLI 处理原来的数据。

个人也可以只找产品机会。把多家企业反复提到的问题、替代品成本和反证放进一个待验证假设，不必先虚构客户。两种用法见[发现流程](docs/discovery.md)。

## 设计目标与验收标准

| 旧设计可能失效的地方 | 本版决定 | 通过标准 |
| --- | --- | --- |
| 两个主题各建候选，各自加锁仍会重建商机 | 同一授权域内用稳定项目编号与标段等跨主题去重，主题处置独立 | 一项目、一负责人、两条发现关系。另一个标段仍能进入队列 |
| 人工在改资料，后台不停刷新版本 | 业务版本、来源版本、扫描统计分开 | 重读不打断审批，来源更正会拦截旧决定 |
| 模型能跳过失败页，电脑离线时看起来一切正常 | 可信执行器确认采集，抽取有独立队列，显式报告缺口 | 原文可重取时单项重试。不可补采时显示未覆盖 |
| 只限条数，没有内存和排队边界 | 按字节和工作量限流，给交互和后台分别保留连接 | 大租户补采时，其他人的查询和审批仍满足[测试门槛](docs/capacity.md) |
| 原稿没写清离开聊天平台后谁能批准 | 独立身份、最小审阅页、HTTP、MCP 和 CLI 共用契约 | 第二个宿主和无模型环境都能接手，见[验收](docs/acceptance.md) |

## 各方负责什么

| 层 | 首版职责 | 明确留在外部或后续 |
| --- | --- | --- |
| 通用核心 | 租户、主体、授权、集合、版本、关系、证据、提案、决定、回执、审计、处理进度 | 不读取宿主私表，无房间、销售阶段、模型密钥或 IM 依赖 |
| 可选业务模板 | 定义字段、稳定业务键、映射、队列视图和获准动作。首个为机会发现与跟进 | 供应商交付异常只做迁移性验收。暂不做通用低代码平台、任意脚本和全套 CRM |
| 接入面 | HTTP 为准，CLI 可批处理，MCP 按任务发现，浏览器完成受保护的人为决定 | 既有 CRM 先只读映射。通用双向同步和回调后置 |
| 使用方 | 提供合法来源、在线调度及采集器。可选模型判断、协作、任务和消息 | 搜索质量、外发、客户成交、实际收益由使用方核实 |

**默认部署**　一个服务和一套 PostgreSQL，建议用 Go。单人也使用同一协议和隔离规则。先用一个发布物做单实例验证，暂不要求缓存集群、独立消息队列、搜索引擎或向量库。持续搜索依赖在线执行器。纯本机部署在休眠时暂停，团队共用的服务器可在个人电脑离线时继续采集。

## 按角色阅读

- 产品与交付先看[发现流程](docs/discovery.md)、[多人协作和事务](docs/collaboration.md)、[试用与验收](docs/acceptance.md)。
- 接入方看[接口、错误与重试](docs/interfaces.md)、[数据与部署](docs/architecture.md)、[同步和恢复](docs/sync.md)。
- 工程评审看[权限](docs/access.md)、[资源预算与压测](docs/capacity.md)、[销售对象与审批机制](docs/sales.md)。

建议后续评估 Apache-2.0，当前未授予开源许可。发布前确认贡献权属、许可证、名称和示例数据。
