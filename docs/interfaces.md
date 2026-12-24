# HTTP、MCP 和 CLI

本页为设计契约。当前命令通过 `factquay --help` 查看，命令和 HTTP 路径对应关系见 [接口清单](../internal/client/endpoints.go)。管理路由从 /admin/v1 开始，其他业务路由使用 /v1 前缀。当前批准入口仅在独立核对页，先 POST /v1/proposals/{id}/confirmations 获取短期确认，再带原决定、确认码与幂等键提交 decisions。CLI 未提供 proposals review。HTTP /v1 为准，后续用 OpenAPI、JSON Schema 和同一组验收样本校正。所有适配器经过同一操作目录、授权、校验、事务和审计。CLI 不直连数据库，MCP 没有额外权限。下表 HTTP 省略 /v1，CLI 省略 factquay。同步组是宿主接入阶段的扩展。

当前[销售操作与字段](sales.md)另含商机评审、角色管理、下一步和结构化跟进。

## 模型和一般客户端

| 意图 | HTTP | MCP 工具 | CLI |
| --- | --- | --- | --- |
| 身份、操作、限制和模板版本 | GET /context | fq_context | whoami |
| 可见集合及字段、关系、动作 | GET /collections、GET /collections/{id}/schema | fq_collections、fq_describe | collections list、schema show |
| 受控查询、只取所需字段 | POST /records/search、GET /records/{id} | fq_search、fq_get | records find、records get |
| 商机简报、角色及待确认事项 | GET /opportunities/{id}/brief | fq_deal_brief | opportunities brief |
| 关联及授权的证据片段 | GET /records/{id}/edges、GET /claims/{id}/evidence | fq_related、fq_evidence | records related、claims evidence |
| 待领、我的、逾期、待审等 | GET /queues/{view} | fq_queue | queues list |
| 主题、覆盖、积压、预算和缺口 | GET /watches/{id}、GET /watches/{id}/health | fq_watch、fq_health | watches get、watches health |
| 提交带出处的待核观察 | POST /observations | fq_observe | observations add |
| 预览及提出更改 | POST /proposals/preview、POST /proposals | fq_preview、fq_propose | proposals preview、proposals create |
| 查看提案及操作回执 | GET /proposals/{id}、GET /receipts/{id} | fq_proposal、fq_receipt | proposals get、receipts get |
| 查看上次以来的可见变化摘要 | GET /watches/{id}/digest | fq_digest | watches digest |
| 受限计数，主管按状态或商机阶段分组 | POST /records/aggregate | fq_aggregate | records aggregate |

工具发现先返回上下文、集合和结构，按角色加载查询或提议组。策略变化后重新发现，执行仍逐次鉴权。digest 是按主题、时段和授权裁剪的回顾，可重读，不产生消费确认。个人要找新方向时可用相同提案接口提交 hypothesis.create，无企业或预算前置条件。

## 受信任的调用方

以下受限动作不注册为模型工具。观察提交与上表共用入口，核实观察仅限有权人员。不能仅凭相同 URL、CLI 参数或请求中自述的身份取得权限。人工会话、采集服务、执行器和订阅分别发放凭据。

| 操作与角色 | HTTP | CLI 或入口 |
| --- | --- | --- |
| 人工认领、改派与追加跟进 | POST /records/{id}/assignments、POST /records/{id}/transfers、POST /records/{id}/activities | records claim、records transfer、activities add |
| 人工编辑开放字段 | PATCH /records/{id} | records edit，受控字段走提案 |
| 人工记反证或核实已登记观察 | POST /observations、POST /observations/{id}/reviews | observations add、observations review，核实需专门权限 |
| 人工批准、退回或拒绝 | POST /proposals/{id}/decisions | 独立核对页。proposals review 只发起并等待 |
| 安装模板、授予或撤回身份、绑定来源、主题、预算及订阅 | 独立 /admin/v1 管理面 | admin 子命令，分离管理凭据 |
| 采集器领取与续约 | POST /leases、POST /leases/{id}/renew | scans claim、scans renew |
| 采集器原子确认整页 | POST /ingest-batches | scans batch |
| 可信执行器领取、续约、提交或隔离抽取工作 | POST /extractions/claim、POST /extractions/{id}/renew、POST /extractions/{id}/results | extracts claim、extracts renew、extracts finish |
| 导入预览、提交、导出、进度、取消 | POST /jobs、GET /jobs/{id}、POST /jobs/{id}/cancel | import preview、import apply、export、jobs get、jobs cancel |
| 可信订阅打开快照、翻页 | POST /snapshots、GET /snapshots/{id}/pages | snapshots open、snapshots read |
| 拉取变化及确认消费 | GET /changes、POST /subscriptions/{id}/acks | changes pull、changes ack |
| 外部动作对账与结果回填 | GET /actions/{key}、POST /actions/{key}/receipts | actions get、actions report |

- 采集器领取分区得到 lease_id、generation、expires_at、checkpoint_version、resume_from 和剩余预算。整页提交包括前述绑定、输入位置、来源下一位置、解析状态、逐项外部标识及来源版本或可重放失败引用。批次成功时返回 batch_id、新检查点和允许公开的逐项输入状态。按来源记录受理情况，不能暴露隐藏业务匹配。无独立推进游标的接口。
- 可信执行器另领 extraction_id、代次、输入版本和允许片段。只把必要片段交给模型。模型输出是待校验的结构化数据，执行器提交结果时校验租约、版本、定位和用途。过期代次拒绝，已更正的旧内容不得成为当前事实。一般 fq_observe 只添待核观察，不能完成来源扫描或抽取任务。细节见[处理流程](discovery.md)。
- 同步只给获准的可信应用。快照返回 snapshot_id、watermark 和 expires_at，分页完成后才可启用水位。增量页含 events、page_receipt、next_cursor、has_more。消费确认不等于任务成功。见[重放与恢复](sync.md)。
- 管理面安装时先预览授权差异。导入提交引用预览摘要、模板版本和源文件摘要，过期须重做预览。导出需单独授权，文件分块读取时重验。批次取消只取消未提交部分。文件通过作业专属的分块端点上传或下载，每一块重新核对身份、作业归属、范围和偏移。

## 最小调用样例

1. 当前身份获准读取主题 W1 和版本 E1。采集器已登记公告，模型只能把下面的摘录标为待核。省略 HTTP 凭据，示例均为虚构。

~~~json
{
  "watch_id":"W1", "source_version_id":"E1", "external_key":"P17-A",
  "locator":"交付要求 / 第4条", "excerpt":"提交图纸目录及版本核对表",
  "observed_at":"2026-06-01T02:00:00Z", "run_ref":"scan-42"
}
~~~

2. 无论后台命中哪个项目，提交入口只给自身回执。接入方不得用返回值试探隐藏候选。

~~~json
{"status":"accepted","receipt_id":"R1","next_action":"read_authorized_queue"}
~~~

3. 可信处理完成后，有权的分析者从队列读到 C1 与证据 O1。先预览可见差异和授权要求，确认字段后再提案。预览不保留锁。示例中资格已核对，仍有替代解释。未披露的预算省略。

~~~json
{
  "kind":"candidate.convert", "target":{"id":"C1","revision":3},
  "schema_version":2, "evidence_revision":4,
  "evidence":[{"observation_id":"O1","source_version_id":"E1"}],
  "values":{"title":"北岸机电 P17 标段 A","owner_id":"U7",
            "next_action":"核实交付方式","next_action_at":"2026-06-03T02:00:00Z"},
  "inference":"可能需要版本核对工具",
  "counterevidence":"也可能仅需按要求提交表格"
}
~~~

4. 服务器保存规范化差异、目标、证据、受众、实际提交人和策略版本。待审只代表收到请求。

~~~json
{"status":"pending_review","proposal_id":"P1","proposal_revision":1,"receipt_id":"R2","next_action":"await_human"}
~~~

5. 人工界面核对后，以提案版本与一次性确认决定。若来源已更正则提示补证。若批准且无外部主库，返回正式对象引用 D1。发送任务可能仍处于 unknown，查询动作回执，不重建商机。完整竞态规则见[协作事务](collaboration.md)。

## 机器与人的输出

- HTTP 读取用短期凭据。产生副作用的命令需 Idempotency-Key，MCP 写工具以 idempotency_key 映射，CLI 用 --idempotency-key。现有对象更新需带预期版本，独立追加按动作键保护。幂等记录以租户、稳定主体及代理授权范围、操作和键隔离，绑定规范化输入摘要。同键异参拒绝。同一操作跨入口重试使用相同主体与键。超时先用原键重试或按回执查询，重放时重新授权。幂等保留窗口须显式公布，业务唯一约束在窗口结束后仍生效。键过期后先查业务身份，不盲重试。凭据续签保持原范围，变更主体或委托不能借用他人回执。
- 仅允许公布的查询字段和关系路径。实时列表按稳定排序键加 ID 做键集分页，明确空值和同值顺序。返回 consistency=live、next_cursor、as_of、truncated 和 coverage。游标绑定主体、策略版本、筛选、投影、排序与有效期。并发修改会使实时页漂移，全量同步另开受限快照。参见[条数与字节限制](capacity.md)。
- MCP 使用结构化结果，兼容文本仅含同一授权投影，按实际序列化总字节限量。工具层错误与协议错误分开。不把“等待批准”报告为协议异常。来源原文放入不可信数据区，不与操作指令混合。严禁把工具的只读提示当作权限检查。
- CLI 与本机 MCP 桥均按独立配置选择身份，禁止从另一个租户的默认配置回退取证。CLI 默认给人看，用 --json 仅向 stdout 输出结果，日志到 stderr，批量记录支持 JSONL。非交互缺参立即失败，禁用确认提示，不把密钥写入参数、历史或仓库。配置只保存端点、租户别名和凭据引用。--dry-run 只走预览。退出码 0 表示请求获受理，必须再读状态，不能当做已批准。
- 计划支持本机 stdio 桥和远程 Streamable HTTP。stdio 桥用受控进程凭据，远程按协商版本和授权规范处理受众、发现、会话与过期。禁止转交其他服务的访问令牌。连接与会话 ID 不充当访问授权。优先验证 2025-06-18 兼容配置，再逐版本验证较新客户端；未知版本不静默放行。依据 [MCP 生命周期](https://modelcontextprotocol.io/specification/2025-06-18/basic/lifecycle)、[工具](https://modelcontextprotocol.io/specification/2025-06-18/server/tools)、[授权](https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization)。

### CLI 体验示意

~~~text
factquay whoami --json
factquay schema show candidates --json
factquay queues list mine --json
factquay watches health W1 --json
factquay records find candidates --eq notice=P17 --fields id,revision,title --limit 10 --json
factquay observations add --stdin --idempotency-key W1-P17-A-E1 --json
factquay proposals preview --stdin --json
factquay proposals create --stdin --idempotency-key C1-r3-convert --json
factquay proposals get P1 --json
factquay receipts get R2 --json
~~~

| HTTP / CLI | 业务码 | Agent 下一步 |
| --- | --- | --- |
| 400、422 / 2 | INVALID_INPUT、SCHEMA_CHANGED | 按可见错误修正或重读定义 |
| 401、403 / 3 | UNAUTHENTICATED、FORBIDDEN | 停止，提示授权方，不自动扩权 |
| 404 / 4 | NOT_FOUND | 不披露隐藏对象 |
| 409 / 5 | VERSION_CONFLICT、STALE_EVIDENCE、KEY_REUSED、LEASE_LOST、ALREADY_ASSIGNED、ALREADY_DECIDED | 重读后重新决定，租约失效者停止提交 |
| 410 / 6 | CURSOR_EXPIRED | 实时页刷新，订阅重取快照并核对未决动作 |
| 413 / 2 | PAYLOAD_TOO_LARGE | 缩小批次，不能跳页或默默截断 |
| 429、503 / 7 | RATE_LIMITED、UNAVAILABLE | 遵循返回的退避时间，保留原幂等键 |
| 202 / 0 | PENDING_REVIEW | 留下回执等待，不循环重复创建 |

错误结构含 code、request_id、retryable、next_action 和脱敏字段提示。连接中断且结果不明时，标记 UNKNOWN_OUTCOME，保留原键确认，不能以新键盲重发。模型工具不得自动把建议改为已批准。
