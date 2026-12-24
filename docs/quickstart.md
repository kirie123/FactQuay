# 本地运行和验收

需要 Docker Compose v2。以下为 PowerShell 示例。第一次使用空目录和独立数据库。Compose 只在本机 8077 端口发布 HTTP，PostgreSQL 不映射主机端口。不要把测试配置直接暴露给公网。

## 启动

在项目根目录执行，首次生成两份独立随机密码。已有 .env 时保留原值，丢失数据库密码后不能靠重新生成来恢复旧卷。

~~~powershell
if (!(Test-Path .env)) {
    Set-Content .env -Encoding ascii @("FQ_DB_ADMIN=$([guid]::NewGuid().ToString('N'))","FQ_DB_APP=$([guid]::NewGuid().ToString('N'))")
}
docker compose up -d --build
docker compose ps
~~~

setup 只做初始化和幂等建表，正常退出后 app 使用 fq_runtime 身份。operator 使用部署账号，禁止把它的数据库凭据交给模型。以下命令创建两个独立身份，默认有效 24 小时。返回的令牌保存在当前进程变量中，勿粘贴到聊天或日志。

~~~powershell
$reviewer = docker compose run --rm --no-deps -T operator issue demo sales supervisor manager
$agent = docker compose run --rm --no-deps -T operator issue demo sales researcher analyst
$env:FQ_TOKEN = $agent
docker compose exec -T -e FQ_TOKEN app factquay whoami --json
~~~

首次 issue 会自动建团队租户。其他模式应在发放任何身份之前执行 `docker compose run --rm --no-deps -T operator init demo personal` 或将 personal 改为 external。个人模式允许本人批准普通需求假设。external 表示外部 CRM 拥有正式商机，FactQuay 只登记建议。选择模式不会自动连接外部系统。

已有成员到期使用相同参数将 issue 换成 rotate，旧令牌随即失效。撤销的身份不能轮换恢复。委托身份也不能用 rotate 延长时效。admin 可通过 admin add 提交 actor、role、digest（强随机令牌的 SHA-256 十六进制摘要）和 ttl_minutes（1 至 1440）。委托 analyst 还需有效的销售或主管 sponsor 和非空 purpose，有效期最多 60 分钟。purpose 用于记录用途，不能代替字段授权。部署身份可另发 admin 管理成员、auditor 查审计、sales 跟进、engineer 核实、collector 采集、extractor 提取、consumer 同步。角色以相同租户、相同授权域为共享边界。不同客户分别创建租户。

## 提交第一条需求假设

~~~powershell
'{"kind":"hypothesis.create","values":{"title":"Drawing revision checks"},"inference":"Verify time spent on manual comparison"}' |
    docker compose exec -T -e FQ_TOKEN app factquay proposals create --stdin --idempotency-key demo-h1 --json
$reviewer
~~~

打开 [本地审核页](http://127.0.0.1:8077/)，粘贴主管令牌，选择「待我审」。确认变更后批准。仅在私人终端查看令牌，避免录屏和共享。随后在终端核实结果。

~~~powershell
docker compose exec -T -e FQ_TOKEN app factquay records find hypotheses --json
~~~

同一提案重复传入相同操作键，返回原受理回执。用 proposals get 加提案 ID 查询当前状态。撤销或换用其他身份后不能借原回执读数据。

## 本机 CLI 和 MCP

也可使用 Go 1.25 或更新版本构建。CLI 默认访问本机，使用 FQ_URL 可切换可信实例。只向受信任的主机发送令牌。

~~~powershell
go build -o factquay.exe ./cmd/factquay
$env:FQ_TOKEN = $agent
./factquay.exe --help
./factquay.exe schema show candidates --json
./factquay.exe records find candidates --limit 10 --fields id,title,revision --json
~~~

在 MCP 客户端将启动命令设为构建出的绝对路径，参数为 mcp，传入 FQ_URL 和仅有分析权限的 FQ_TOKEN。也可用 docker compose exec -T -e FQ_TOKEN app factquay mcp。凭据通过宿主的安全存储注入。也可用支持 Bearer 凭据的本机 MCP 客户端连接 http://127.0.0.1:8077/mcp，使用分析员身份。无状态 HTTP 入口只支持 POST，不提供 OAuth 登录和浏览器跨域调用。后台凭据和主管会话不可继承。具体可用命令见 [接口清单](../internal/client/endpoints.go)。

## 从一个受控来源连续采集

[Python 示例](../examples/feed.py)只读取运维人员指定的 JSON 接口。将 FQ_SOURCE 设为获准接口的固定地址，非本机地址强制使用 HTTPS，不跟随跳转。不要用模型输出拼接该地址。先发放 collector 角色给 crawler、extractor 角色给 reader，并由主管调用 watches create 提交 {"watch_id":"W","collector":"crawler"}。各进程按职责注入 FQ_COLLECTOR 或 FQ_EXTRACTOR，FQ_URL 指向服务。

来源接收 cursor 参数，首次为空。示例返回体如下。

~~~json
{"complete":true,"next":"page2","items":[{"external_id":"P17","version":1,"excerpt":"Submit revision list"}]}
~~~

外部调度器调用 python examples/feed.py collect W cycle1，一次确认一页。相同操作超时复用 cycle1，下次新扫描改用新编号，等上一租约到期再开始，默认 60 秒。调用 python examples/feed.py extract W work1 领取一次抽取，下一项使用 work2，直至返回 empty。示例只把摘录送人工复核。遇到已知来源停机、许可变动或页内容不完整时，先停用调度器。上游必须提供可比较的版本号、连续游标与获准保存的摘录。

## 升级和停用

先在隔离环境保留数据库备份并还原核验。使用相同 Compose 项目名和 .env，执行 docker compose up -d --build。若表结构已不兼容，不要只回退镜像。使用 docker compose stop 停止，docker compose start 恢复，docker compose down 保留命名卷。此配置不自动建立异机备份。
