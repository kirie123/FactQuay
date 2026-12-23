# 开源 CRM 源码对照

2026-12-24 静态阅读，链接固定到本轮取样版本。只调查有关机制，没有运行上游产品、验证其安全性或复制实现。

## Twenty

取样 aa8bbf3a2881eaaf40105c21edfb59e3188fa2b2。重点是工作空间上下文如何进入 MCP。

- [McpCoreController](https://github.com/twentyhq/twenty/blob/aa8bbf3a2881eaaf40105c21edfb59e3188fa2b2/packages/twenty-server/src/engine/api/mcp/controllers/mcp-core.controller.ts) 在入口组合 MCP 认证、访问策略、工作空间状态检查，并接入工作空间身份。
- [MCP 协议服务](https://github.com/twentyhq/twenty/blob/aa8bbf3a2881eaaf40105c21edfb59e3188fa2b2/packages/twenty-server/src/engine/api/mcp/services/mcp-protocol.service.ts) 构建工具集与调用上下文。[工具执行器](https://github.com/twentyhq/twenty/blob/aa8bbf3a2881eaaf40105c21edfb59e3188fa2b2/packages/twenty-server/src/engine/api/mcp/services/mcp-tool-executor.service.ts) 从已有工具集查找调用目标并记录指标。
- [OpportunityWorkspaceEntity](https://github.com/twentyhq/twenty/blob/aa8bbf3a2881eaaf40105c21edfb59e3188fa2b2/packages/twenty-server/src/modules/opportunity/standard-objects/opportunity.workspace-entity.ts) 分别表示金额、阶段、主要联系人与公司关系。

[AccessPolicyService](https://github.com/twentyhq/twenty/blob/aa8bbf3a2881eaaf40105c21edfb59e3188fa2b2/packages/twenty-server/src/engine/guards/access-policy/access-policy.service.ts) 对请求主体类型和策略做入口判断。入口允许某类应用连接，不能据此推断应用可操作所有业务字段。

采用按工作空间鉴权、按能力限定工具集、关系引用和类型化金额。FactQuay 对行业模板开放数据定义，对模型仅开放受控操作，不引入上游完整应用生态。

## Frappe CRM

取样 5249e2eb878e0be0f4c1ff3798f1c891da9a2439。重点是自动化重复执行如何处理。

- [CRM Lead](https://github.com/frappe/crm/blob/5249e2eb878e0be0f4c1ff3798f1c891da9a2439/crm/fcrm/doctype/crm_lead/crm_lead.py) 将转换委托到专门模块，并区分已有组织、联系人和字段映射。
- [conversion.convert](https://github.com/frappe/crm/blob/5249e2eb878e0be0f4c1ff3798f1c891da9a2439/crm/api/lead/conversion.py) 校验访问、锁定线索、查询历史转换，并提供拒绝、复用既有结果、再建机会三种选择。源码还包含受信任内部调用的权限例外。

采用锁定加历史转换回查。对 Agent 不开放跳过权限或强制另建的开关。新的独立项目用单独候选，普通重试不能增加机会数量。

## EspoCRM

取样 f79a8cc00b11e1db21ef38b4446656a03f188049。重点是操作涉及多种对象时如何拆开检查。

- [ConvertService](https://github.com/espocrm/espocrm/blob/f79a8cc00b11e1db21ef38b4446656a03f188049/application/Espo/Modules/Crm/Tools/Lead/ConvertService.php) 中转换、重复检查、字段映射和公司、联系人、机会处理分开；映射涉及源字段检查，创建涉及目标对象的范围检查。
- [FieldData](https://github.com/espocrm/espocrm/blob/f79a8cc00b11e1db21ef38b4446656a03f188049/application/Espo/Core/Acl/FieldData.php) 对字段读取和编辑提供不同访问入口。

采用源字段可读、目标可创建、关系可建立、目标字段可写分开校验。转换失败默认整体回滚。不能因允许读候选而默认允许复制所有个人信息。

## 何时直接使用现成 CRM

只有销售管道、联系人和报表需求时，先评估直接部署上述产品或连接既有系统。独立组件的成立条件是多个 Agent 和应用要在同一权限下复用可追溯证据、受控写入与持续采集进度。首轮只与一个外部系统验证对象映射，不维护三套双向同步。

## 许可证记录

[Twenty 根许可证](https://github.com/twentyhq/twenty/blob/aa8bbf3a2881eaaf40105c21edfb59e3188fa2b2/LICENSE) 说明以 AGPLv3 为主，部分 Enterprise 文件适用商业条款，部分包另有 MIT 声明。[Frappe CRM](https://github.com/frappe/crm/blob/5249e2eb878e0be0f4c1ff3798f1c891da9a2439/LICENSE) 与 [EspoCRM](https://github.com/espocrm/espocrm/blob/f79a8cc00b11e1db21ef38b4446656a03f188049/LICENSE.txt) 的根许可证文本均为 GNU AGPL v3。以实际引用文件、版本和依赖的条款为准。这份记录不构成对复用、分发或商用权的许可判断。后续若复用代码，先核对文件级来源、许可证与分发方式；本设计只借鉴机制。
