# Loom 文档导航

查当前行为从[当前架构](implementation/ARCHITECTURE.md)开始，定位文件用[代码地图](implementation/CODE-MAP.md)。评审改动先查[协作架构约束](design/ARCHITECTURE_RULES.md)，再对照[整体架构定稿](design/ARCHITECTURE-PLAN.md)的三视图，其中的目标目录、协议扩展和验收场景包含待实现项。

[需求与规划](requirements/) · [使用与部署](guides/) · [实现与协议](implementation/) · [设计与评审](design/) · [待完成的重构](todo/README.md) · [历史归档](archive/)

## 需求与规划

| 要确认的内容 | 维护位置 |
| --- | --- |
| 用户希望在什么场景看到什么结果 | [产品目标与需求](requirements/PRODUCT.md) |
| 哪些实现约束必须满足 | [技术需求](requirements/TECHNICAL.md) |
| 哪些想法仍需实验或决定 | [未来设想](requirements/IDEAS.md) |

### 需求维护规则

每个验收条件只维护一处。产品表记录用户可观察的结果，技术表记录明确指定的约束。例如，用户跨会话复用工作流属于产品需求，工作流采用 Markdown 属于技术约束。术语见[概念与关系](design/CONCEPTS.md)，设计取舍见[架构定稿](design/ARCHITECTURE-PLAN.md)，开发和验证见[迭代与验收](design/ARCHITECTURE_PRINCIPLES.md#7-迭代与验收)。

- 正式需求每行一个可单独验收的结果。变更时原地更新，取消时移除。待评估方案在未来设想中保留场景、收益和验证问题。确定实施后把验收条件转入对应表格，移除重复设想。
- 首次提需日期按 `YYYY-MM-DD` 记录，只有最早记录时写 `≤ YYYY-MM-DD`。修改日期记录最近一次需求内容变化，新增时与首次日期相同。排版、移动和状态变化保留原日期。无依据的日期写“未知”。
- 状态仅用“计划实现”和“已实现”。验收通过后更新状态。原表中的状态沿用上次记录，当前实现和验证范围分别查[架构说明](implementation/ARCHITECTURE.md)和[验收场景](design/ARCHITECTURE-PLAN.md#113-必须能观察到的结果)。

## 使用与部署

| 想了解的问题 | 文档 |
| --- | --- |
| 如何启动、配置和使用 Loom | [项目说明](../README.md) · [部署包](guides/DEPLOY.md) |
| 如何发送、引用、撤回、重投和跨群协作 | [协作与 Web 界面](guides/COLLABORATION.md) |
| 如何选择和编写工作流、初始化工作区 | [设置成员工作流](guides/WORKFLOWS.md) |
| 如何管理附件、发布文件和查看回放 | [存储服务](guides/STORAGE.md) |

## 实现与协议

| 想了解的问题 | 文档 |
| --- | --- |
| 一次发言怎样投递、执行和恢复 | [当前架构](implementation/ARCHITECTURE.md) |
| 组件、策略、协议和提示词分别在哪个文件 | [代码地图](implementation/CODE-MAP.md) |
| Server 和 Runtime 怎样下发、追加、确认和重连 | [执行协议](implementation/EXECUTION.md) |
| Harness 如何接入，怎样授权 MCP 工具 | [适配器](implementation/PROVIDERS.md) |

## 设计与评审

| 用途 | 文档 |
| --- | --- |
| 核对替换策略、模型或存储时仍须遵守的 R01–R12 | [协作架构约束](design/ARCHITECTURE_RULES.md) |
| 统一 Agent、Member、Participation、Session、Message 和 Delivery 的含义 | [概念与关系](design/CONCEPTS.md) |
| 确定组件关系、数据归属、行为和验收条件 | [整体架构定稿](design/ARCHITECTURE-PLAN.md) |
| 从场景推导边界并评审依赖方向 | [架构分析原则](design/ARCHITECTURE_PRINCIPLES.md) |

## 待完成的重构

重构方案、实验和评审记录先写入 [todo/](todo/README.md)。开发与验收完成后，先归档将被替换的正式原文，再将新内容移入对应目录。具体流程见[转正与归档](todo/README.md#转正与归档)。

## 历史归档

以下材料保留当时的判断和实验条件。查现行行为请使用上方入口。

| 归档材料 | 归档原因 | 当前参考 |
| --- | --- | --- |
| [原则核对与修订记录](archive/DESIGN-REVIEW-2026-12-31.md) | 2026-12-31 完成设计复核。记录六项修订和仍需验证的组合场景 | [协作架构约束](design/ARCHITECTURE_RULES.md) |
| [2.0 定稿](archive/ARCHITECTURE-PLAN.md) · [概念](archive/CONCEPTS.md) · [分析原则](archive/ARCHITECTURE_PRINCIPLES.md) | 2026-12-31 归档。三份原文相互引用，保留原文件名。2.1 已统一调度归属、参与关系和多次发言的处理 | [2.1 定稿](design/ARCHITECTURE-PLAN.md) · [概念](design/CONCEPTS.md) · [分析原则](design/ARCHITECTURE_PRINCIPLES.md) |
| [工作流指南原文（2026-12-31）](archive/WORKFLOWS-2026-12-31.md) | 原指南将默认模板中的目录约定推广到所有工作流。现行指南已分开说明工作流选择与初始化 | [设置成员工作流](guides/WORKFLOWS.md) |
| [设计说明](archive/DESIGN.md) | 汇集多个阶段的设计、实现和迁移笔记，职责与当前文档重叠 | [当前架构](implementation/ARCHITECTURE.md) · [新增和替换策略](implementation/ARCHITECTURE.md#新增和替换策略) |
| [早期调研结论](archive/RESEARCH.md) | 单二进制与每群单批次等假设已失效 | [代码地图](implementation/CODE-MAP.md) · [原始调研笔记](../research/) |
| [截至 2026-12-31 的架构复核记录](archive/ARCHITECTURE-REVIEW.md) | 保存不同轮次的失败样例和修复验证，行号和结果对应当时的工作区 | [验收场景](design/ARCHITECTURE-PLAN.md#113-必须能观察到的结果) · [验证入口](implementation/CODE-MAP.md#验证入口) |

归档目录保存被替换的正式原文和已结束的阶段性记录。归档原因、适用时间和现行入口在上表维护。
