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
| 依赖校验、go vet、Windows 集成及浏览器 | 通过，项目内跨包 Go 语句覆盖率 88.6% | 不计 JavaScript、SQL、Python 语句覆盖 |
| API 成功调用 | 48/48 个不同的方法与路径组合在本轮审计中找到 2xx 记录 | 统计 CLI 映射去重及确认、决定两条人工路径。首页和 MCP 传输单测。不能证明所有输入与权限组合 |
| 认领争抢 | 100 轮，每轮 50 个同时请求，100 个事件、4,900 个冲突、0 次重试耗尽 | 同一轮竞争一条记录 |
| Linux Go 1.25 竞态检测 | 连续 3 轮通过 | Docker 共享测试数据库，浏览器在 Windows 侧运行 |
| 运维命令 | 建库迁移、外部模式初始化、签发、轮换、旧令牌失效及委托禁止延时通过 | 在子进程调用命令入口 |
| 隔离恢复演练 | 单笔合成样本经 pg_dump、pg_restore、迁移、隔离与清理，保留 1 条主记录、1 条历史和 1 条事件，恢复凭据有效数为 0 | 参见[恢复手册](recovery.md)。未演练多租户选择性回灌 |

回归入口见 [业务测试](../internal/server/integration_test.go)、[请求构造](../internal/client/client_test.go)、[审计对照](../internal/server/routes_test.go)、[并发测试](../internal/server/contention_test.go)和[网页操作](../tests/browser.cjs)。临时实例以 FQ_CHECK_ROUTES=1 启用接口对照，勿用于只运行部分子测试的情况。

### 目录调整后的验证

- 从仓库根目录构建 Windows 可执行文件和 Linux 镜像。用已有测试卷升级，setup 成功退出，核对页返回 200，运维轮换成功。容器内 CLI 与宿主机 CLI 读取同一授权身份，返回相同租户、授权域、角色和配置。
- 合并覆盖率取自 `go tool cover -func=.local/coverage.out` 的 total 行，限定本项目模块路径。各包单次输出不能直接相加。web 与 internal/postgres 是内嵌资源，分别通过核对页和数据库迁移实际加载。
- 重构后在 Windows 上执行 120 秒混合负载，共 240 页、12,000 个来源条目，生成 2,400 个任务，全部完成，失败请求为 0。与原 Linux 长测的运行环境不同，不直接比较延迟。

## 手工复现条件

在单独的可丢弃 PostgreSQL 17 库运行。FQ_TEST_DATABASE 由测试环境提供，指向具有建角色权限的测试账号。测试会建表、配置角色、写入合成租户和记录，禁止对生产库执行。测试通过 SET ROLE fq_runtime 运行请求。没有设置该变量时集成测试会跳过。

~~~text
go mod verify
go vet ./...
go test -count=3 -cover ./...
go test -race -count=3 ./...
~~~

浏览器测试先执行 npm install --prefix .local --ignore-scripts playwright。设置 FQ_BROWSER 为本机 Chrome 可执行文件的绝对路径，FQ_BROWSER_TEST=1，再运行 go test -count=1 -run TestRecords/browser -v ./internal/server。依赖和本机凭据不提交。

## 已运行的检查

- 空库 Docker Compose 启动、应用受限账号、CLI 身份和队列查询。
- PostgreSQL 集成覆盖隔离、金额隐藏、认领冲突、重复操作键、撤权、成员配置和审计。两名主管并发批准，检查仅有一笔正式机会。修正了同一租户的授权共享锁和事件序号更新互相阻塞的问题。
- 采集租约失效接管、重复页面、抽取完成、快照与后续变化、重复拉取、错误回执和重放。分块导入、预览去重、导出和取消。
- 官方 MCP Go SDK 内存传输会话，工具发现、查询和提议。Chrome 无头测试完成核对页登录、批准、退出。Linux 容器执行 Go 竞态检测。

## 60 秒短测

先运行集成测试建好表及权限。在同一测试库设置 FQ_LOAD=1，运行 go test -run TestTeamLoad -count=1 -timeout 5m -v ./internal/server。每次会新写约 30 万行，保留数据供检查。

Windows Go 1.27.5 运行进程内 HTTP 处理器，连接 Docker Desktop 中的 PostgreSQL 17。Docker 引擎可用 32 个逻辑 CPU 和约 47 GiB 内存，未约束成设计里的 4 核机器。3 个租户各 10 万条合成主记录，50 个人员身份、10 个 Agent 身份。每秒计划发起 20 次，合计 1,200 次，非 200 响应 0 次。

| 操作 | 样本数 | P50 | P95 | P99 |
| --- | ---: | ---: | ---: | ---: |
| 列表 | 760 | 7.0 ms | 10.0 ms | 16.1 ms |
| 详情 | 240 | 8.0 ms | 14.0 ms | 16.0 ms |
| 追加跟进 | 200 | 11.0 ms | 16.1 ms | 20.3 ms |

只计处理器及数据库往返时间。没有客户端网络、真实模型推理、完整证据历史或附件。结束时进程 Go HeapAlloc 为 2,595,488 字节，Sys 为 20,818,168 字节，不能用作峰值 RSS。身份数不能解释为同时在途请求数。

## 8 小时持续混合负载

2026-12-24 在提交 a6a8ee4 上启动。该二进制构建于目录重构之前，未包含后续的个人审批和外部 CRM 模式。重构版本的测试结果见上方。当前复现入口为 [TestSoak](../internal/server/soak_test.go)。先在一次性 PostgreSQL 17 库执行 TestRecords 初始化，再设置 FQ_TEST_DATABASE、FQ_SOAK=8h，执行 `go test -run '^TestSoak$' -count=1 -timeout 9h -v ./internal/server`。测试写入较多数据，不在普通回归中启动。

应用侧使用 Linux 容器，限制 4 核和 1 GiB，Go 软目标 768 MiB，连接池上限 16。数据库独立部署，未限制在同一份 CPU 和内存预算内。三个租户各预置 10 万条可压缩的合成记录。50 个人员和 10 个 Agent 身份合计每秒约 18 个交互请求，另有 3 个采集和 3 个抽取身份。每页 50 项，页内重复率 80%。请求通过进程内 HTTP 处理器和真实数据库，不包含互联网、真实模型调用或客户端渲染。

8 小时内合计 1,874,136 次请求，记录失败 0 次。采集 57,600 页，共 2,880,000 个条目。生成抽取任务 576,000 个，完成 576,000 个。TestSoak 通过，计入准备时间共 28,808.87 秒。

下表报告所有 5 分钟窗口中最大的 P95 与 P99。分租户记录的列表和采集按各租户各窗口取最大值。两个分位数可能来自不同窗口。

| 类型 | 样本数 | 最差窗口 P95 | 最差窗口 P99 |
| --- | ---: | ---: | ---: |
| 列表 | 345,600 | 12.459 ms | 22.358 ms |
| 详情 | 115,200 | 9.164 ms | 18.311 ms |
| 追加跟进 | 57,600 | 12.897 ms | 22.077 ms |
| 采集整页 | 57,600 | 38.610 ms | 123.518 ms |
| 采集租约 | 2,136 | 26.152 ms | 33.055 ms |
| 领取抽取 | 720,000 | 15.472 ms | 24.723 ms |
| 提交抽取 | 576,000 | 17.202 ms | 27.128 ms |

96 次强制 GC 后的 HeapAlloc 采样在 2,131,448 至 2,570,336 字节之间，结束为 2,343,760 字节。Go Sys 最大采样 21,059,848 字节。没有测量窗口内瞬时峰值、进程 RSS 或数据库内存。

不据此承诺生产 SLA、整机资源上限或全部故障恢复目标。

## 当前限制

- 角色和集合采用内置定义。同租户同域内部可共享业务记录。授权域、角色、部分字段保护已经生效，细粒度规则编辑、企业登录、多级委托及跨域协作仍需扩展。
- MCP 支持本机 stdio 和受限的无状态 Streamable HTTP。企业 OAuth 接入、外部执行器、CRM 双向同步和业务宿主集成需另行部署或开发。来源许可与抽取质量须由接入方核实。
- 当前只导入观察数据。按集合导出当前记录。完整历史与权限备份请使用数据库备份，截断、灾难恢复和停用流程按部署环境核验。
- 短测不能证明长期稳定性、生产安全、资源隔离上限或全部场景均通过。完整测试目标见[性能设计](capacity.md)和[验收剧本](acceptance.md)。
