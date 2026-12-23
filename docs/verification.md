# 运行范围与测试记录

2026-12-24。当前以代码、集成测试和本页为准。其他文档描述目标契约。

## 最新回归

在 Windows 下运行 PowerShell 7、Go、Docker Desktop、Python 3、Node 和 Chrome。以下脚本自动启动临时 PostgreSQL 17，分配随机回环端口，退出时停止该临时容器。首次执行须能下载镜像和依赖。运行基础测试可省略三个开关。

~~~powershell
npm install --prefix .local --ignore-scripts playwright
$env:FQ_BROWSER = 'C:/Program Files/Google/Chrome/Application/chrome.exe'
./tests/verify.ps1 -Browser -Stress -Race
~~~

| 检查 | 结果 | 边界 |
| --- | --- | --- |
| 依赖校验、go vet、Windows 集成及浏览器 | 通过，Go 语句覆盖率 87.1% | 不计 JavaScript、SQL、Python 语句覆盖 |
| API 成功调用 | 48/48 个不同的方法与路径组合在本轮审计中找到 2xx 记录 | 统计 CLI 映射去重及确认、决定两条人工路径。首页和 MCP 传输单测。不能证明所有输入与权限组合 |
| 认领争抢 | 100 轮，每轮 50 个同时请求，100 个事件、4,900 个冲突、0 次重试耗尽 | 同一轮竞争一条记录 |
| Linux Go 1.25 竞态检测 | 连续 3 轮通过，Go 语句覆盖率 87.1% | Docker 共享测试数据库，浏览器在 Windows 侧运行 |
| 运维命令 | 建库迁移、外部模式初始化、签发、轮换、旧令牌失效及委托禁止延时通过 | 在子进程调用命令入口 |
| 隔离恢复演练 | 单笔合成样本经 pg_dump、pg_restore、迁移、隔离与清理，保留 1 条主记录、1 条历史和 1 条事件，恢复凭据有效数为 0 | 参见[恢复手册](recovery.md)。未演练多租户选择性回灌 |

回归入口见 [业务测试](../records_test.go)、[请求构造及审计对照](../client_test.go)、[并发测试](../contention_test.go)和[网页操作](../tests/browser.cjs)。临时实例以 FQ_CHECK_ROUTES=1 启用接口对照，勿用于只运行部分子测试的情况。

## 手工复现条件

在单独的可丢弃 PostgreSQL 17 库运行。FQ_TEST_DATABASE 由测试环境提供，指向具有建角色权限的测试账号。测试会建表、配置角色、写入合成租户和记录，禁止对生产库执行。测试通过 SET ROLE fq_runtime 运行请求。没有设置该变量时集成测试会跳过。

~~~text
go mod verify
go vet ./...
go test -count=3 -cover ./...
go test -race -count=3 ./...
~~~

浏览器测试先执行 npm install --prefix .local --ignore-scripts playwright。设置 FQ_BROWSER 为本机 Chrome 可执行文件的绝对路径，FQ_BROWSER_TEST=1，再运行 go test -count=1 -run TestRecords/browser -v。依赖和本机凭据不提交。

## 已运行的检查

- 空库 Docker Compose 启动、应用受限账号、CLI 身份和队列查询。
- PostgreSQL 集成覆盖隔离、金额隐藏、认领冲突、重复操作键、撤权、成员配置和审计。两名主管并发批准，检查仅有一笔正式机会。修正了同一租户的授权共享锁和事件序号更新互相阻塞的问题。
- 采集租约失效接管、重复页面、抽取完成、快照与后续变化、重复拉取、错误回执和重放。分块导入、预览去重、导出和取消。
- 官方 MCP Go SDK 内存传输会话，工具发现、查询和提议。Chrome 无头测试完成核对页登录、批准、退出。Linux 容器执行 Go 竞态检测。

## 60 秒短测

先运行集成测试建好表及权限。在同一测试库设置 FQ_LOAD=1，运行 go test -run TestTeamLoad -count=1 -timeout 5m -v。每次会新写约 30 万行，保留数据供检查。

Windows Go 1.27.5 运行进程内 HTTP 处理器，连接 Docker Desktop 中的 PostgreSQL 17。Docker 引擎可用 32 个逻辑 CPU 和约 47 GiB 内存，未约束成设计里的 4 核机器。3 个租户各 10 万条合成主记录，50 个人员身份、10 个 Agent 身份。每秒计划发起 20 次，合计 1,200 次，非 200 响应 0 次。

| 操作 | 样本数 | P50 | P95 | P99 |
| --- | ---: | ---: | ---: | ---: |
| 列表 | 760 | 7.0 ms | 10.0 ms | 16.1 ms |
| 详情 | 240 | 8.0 ms | 14.0 ms | 16.0 ms |
| 追加跟进 | 200 | 11.0 ms | 16.1 ms | 20.3 ms |

只计处理器及数据库往返时间。没有客户端网络、真实模型推理、完整证据历史或附件。结束时进程 Go HeapAlloc 为 2,595,488 字节，Sys 为 20,818,168 字节，不能用作峰值 RSS。身份数不能解释为同时在途请求数。

## 当前限制

- 角色和集合采用内置定义。同租户同域内部可共享业务记录。授权域、角色、部分字段保护已经生效，细粒度规则编辑、企业登录、多级委托及跨域协作仍需扩展。
- MCP 支持本机 stdio 和受限的无状态 Streamable HTTP。企业 OAuth 接入、外部执行器、CRM 双向同步和业务宿主集成需另行部署或开发。来源许可与抽取质量须由接入方核实。
- 当前只导入观察数据。按集合导出当前记录。完整历史与权限备份请使用数据库备份，截断、灾难恢复和停用流程按部署环境核验。
- 短测不能证明长期稳定性、生产安全、资源隔离上限或全部场景均通过。完整测试目标见[性能设计](capacity.md)和[验收剧本](acceptance.md)。
