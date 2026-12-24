# 客户、项目参与人和商机评审

FactQuay 的销售能力使用通用记录、版本、提案、事件与回执。场景说明见 [商机评审 Skill](../skills/deal-review/SKILL.md)，启动方式见[快速开始](quickstart.md)。所有例子均为虚构业务。服务按已记录事实生成提示，语言理解、录音转写、对话和建议由获准的上层应用负责。

## 对象与约束

~~~text
companies 1 ── * contacts
companies 1 ── * opportunities 1 ── * activities
contacts  1 ── * participants  * ── 1 opportunities
candidates 0..1 ── 0..1 opportunities
~~~

- 企业在同一租户和授权域内按注册地区、登记编号识别。联系人以 parent 关联企业，from 和 until 为任职有效日期，含首尾日，按 UTC 判断。一个客户可以同时有多个项目。
- 新商机从企业发起，以企业 ID 和项目编号区分。候选转化的商机沿用来源项目键，parent 保留原候选。绑定企业使用独立的 company_id。两种项目键不会自动匹配，导入前应查询是否已存在对应商机。未关联的旧记录仍可读，不自动按名称合并。
- 参与关系使用独立集合 participants。parent 是商机，contact_id 是联系人。同一人可在不同项目承担不同角色，也能在同一项目承担多个角色。同一商机、联系人和角色仅一条有效关系。当前仅支持同一企业的联系人。结束关系保留历史。任职期结束后，简报不再计入该角色。
- 销售阶段 stage 与记录状态 state 分开。新建和新转化的商机从 discovery 开始，旧数据不强制补填。qualified、quoted、negotiating 对应资格确认、报价和协商。won、lost 均需原因，结束后不再生成行动提醒。阶段由人确认，未配置行业专属阶段门槛。
- 一条商机有一个当前下一步和时间，责任人跟随商机负责人。计划变更留在历史版本中。独立的多条待办、依赖、完成凭证和消息投递仍需外部任务系统或后续扩展。

## 录入与变更

工作台可登记企业，在企业下新增联系人、商机。商机详情提供关联、角色、跟进、计划和阶段表单。需要主管批准的操作会创建提案。团队模式下主管不能审批自己的提案。外部主库模式拒绝以下六项本地销售变更。

POST /v1/proposals/preview 和 POST /v1/proposals 共用请求体。先读取目标 id、revision 和现有字段。预览只校验和展示差异，提交使用 Idempotency-Key。每项 values 均包含 title。下表补充其余字段。创建商机以企业为 target，其他命令以商机为 target。

| kind | values | 审批生效时 |
| --- | --- | --- |
| opportunity.create | project_ref、owner_id、next_action、next_action_at | 校验有效销售或主管身份，建立独立商机。项目编号使用 1 到 128 位字母、数字、下划线或连字符 |
| opportunity.link | company_id | 只可首次绑定企业，保留原候选引用 |
| participant.add | contact_id、role、source_ref | 校验所属企业与有效期，新增关系 |
| participant.end | contact_id、role、source_ref | 结束匹配的有效关系并记录结束依据 |
| followup.log | note、source_ref、direction、occurred_at，可选成对的 next_action、next_action_at | 保存沟通活动。若含下一步，则同事务更新计划，任何一步失败均回滚 |
| opportunity.plan | next_action、next_action_at | 返回 previous_plan 供审阅，批准后替换当前计划 |

角色可用 user、technical、procurement、decision、champion、finance。方向可用 customer、outbound、internal。时间采用带时区 RFC 3339，沟通发生时间不能晚于当前时间。来源编号在每笔商机的结构化跟进中唯一，同一场会议的不同活动要使用不同分段编号。仅用获准共享的短标识。系统不校验外部原件真实性。自由文本不会自动脱敏，禁止在摘要、标题、来源编号中复制受限联系方式、底价或其他不应在授权域内共享的材料。

权限按既有角色执行。分析员可查简报、预览和提出建议，不能凭分析员令牌完成审批。读写均经过请求身份、授权域和访问策略检查。提交提案后如源记录版本过期，需要重新读取再提出。新增项目角色、结束角色、绑定企业和修改计划会推进商机版本。仅追加活动不修改商机版本。

## 查询和判断

| 入口 | 说明 |
| --- | --- |
| GET /v1/opportunities/{id}/brief | CLI 使用 factquay opportunities brief ID。MCP 使用 fq_deal_brief 并传 id |
| GET /v1/collections/{id}/schema | companies 与 opportunities 的 proposal_fields 返回本次新增的提案字段，具体必填规则见上表 |
| POST /v1/records/search | eq 可按 company_id、project_ref、stage、parent、contact_id、role、direction 筛选。按企业查 opportunities，按商机 parent 查 participants 或 activities |
| GET /v1/records/{id}/edges | 可查询企业、联系人和参与关系的关联引用。结果可能包含历史关系，注意状态和分页 |
| POST /v1/records/aggregate | 主管可对 opportunities 按 stage 分组。小于 3 条的组不返回，缺失不能推断为零 |

简报按商机读取有效项目角色和最近活动。只展示 10 条有效角色和 5 条最近活动摘要，并返回截断标识。participant_count 是有效角色条数。决策角色与最近来往时间按全量记录判断。无方向的普通笔记不会计入客户回应。未关联企业、决策人未确认、客户回应未记录、最近一次我方联系后无已记录回应、计划缺失或逾期、来源变更分别提示。未记录不等于没有发生。简报不提供联系人私密字段，不推算成交概率，不产生任务或外发。

## 可复核的模拟

试点与续费属于同一企业。技术人员在试点中负责技术评估，在续费中负责决策。试点沟通提到价格异议和未批预算。我方答应发送验收表。预期试点保持 discovery，计划变更等待独立审批，续费计划不变，试点仍提示缺少决策角色。重复跟进不能生成第二条，同名的其他企业联系人不能挂入本商机。

[自动回放](../internal/server/deal_test.go)读取 Skill 中的示例 JSON，不解释或执行文件里的指令。测试走真实 MCP 会话和本地 HTTP 服务，审批由另一身份模拟。使用 [verify.ps1](../tests/verify.ps1) 配置临时数据库，或在一次性测试库中设置 FQ_TEST_DATABASE 后运行以下命令。

~~~text
go test -count=1 -v -run TestRecords/cli_and_mcp ./internal/server
~~~

这项测试检查数据与权限边界，不衡量模型从自然语言抽取信息的准确率。
