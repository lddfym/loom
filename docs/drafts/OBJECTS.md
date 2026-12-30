# Loom 设计评审稿 · 对象、协议与协作

> [本轮寻址方向](ARCHITECTURE_REVIEW.md)采用短、唯一且不含业务语义的 MemberID。Web 仍可展示 @名字。下文通过名字解析模型点名的示例仅作早期方案参考。

> [从实际场景推导行为和数据](SCENARIO_REVIEW.md)复核下文的职责边界，特别是逐人投递、尝试内交付结论和上下文清空时机。新增建议待评审。

> [消息、投递与执行时机](MESSAGE_FLOW.md)说明有序内容块、群内编号解析和按收件人分轮。收件目标、引用资料和是否接续相互独立。

2026-12-28 · 本轮评审面向目标设计。第 1 至 7 节的 Server 对象是待评审的数据契约，尚未落成 Web API。第 7 至 9 节标明当前 Runtime 与 Storage 实现。第 10 节给出验收场景，第 11 节列出现行差距和待决定事项。示例中的阈值、模型和目录仅用于说明。

## 评审结论

**保留七个协作对象。** Agent、Session、Member 定义参与者与边界。Message、Delivery、Execution 分别保存一次表达、每名收件人的投递、一次实际处理尝试。Trigger 在条件满足时产生消息。一个职责只有一个地方决定，避免对相同事实维护两套可写状态。

以“登录评审”为例。用户同时请开发和测试检查一段代码。开发收到追加说明，运行中给测试发来新的要求。测试所在机器恰好断线。Loom 必须能回答四个问题。

| 用户要核实的事实 | 读取什么 | 不可据此推断的事 |
| --- | --- | --- |
| 谁说过什么，引用了什么 | Message 与各群的历史位置 | 群里可见不能证明已送到某位成员 |
| 谁需要处理，谁还在等 | Delivery 及每名成员的顺序 | 已提交不能证明 Harness 收到了输入 |
| 哪些输入已交给 Harness，谁作了回答 | Execution 的逐条输入回执、结果与回复关联 | 执行成功不能证明业务已验收，也不能保证有非空回复 |
| 实际运行中发生过什么 | Runtime 上报的进度和可选的 Record | 没有 Record 不能证明工作未发生 |

### 系统边界与状态归属

成员接入的横向对称与两层适配的纵向分工见[协作架构讨论稿](COLLABORATION.md#成员接入与执行分层)。

| 边界 | 持有和决定 | 对外提供 |
| --- | --- | --- |
| Server 知识管理 | Knowledge、Version、Relation 的内容、版本与关联 | 给 Agent 建立索引，供成员按授权选用。变更时提供复核候选 |
| Server 协作中的 Messaging | 统一发布，校验身份、权限和目标 | 为 Web、AIMemberAdapter 和 Trigger 记录群消息、历史位置和逐人投递 |
| Server 协作中的 AIMemberAdapter | 成员消费顺序、输入构建、执行状态和回复解析 | 通过资源管理提交输入与控制，处理回执并交回正式回复 |
| Server 资源管理 | 可联系的 Runtime 实例、已声明能力和 Harness 下发窗口 | 提供路由、收发和可用窗口。进程选择和本机执行先后交给 Runtime |
| Runtime | Worker 管连接与回执，Prepare 准备目录与文件，Scheduler 在每个 Harness 内选择可执行工作 | 逐输入回执、预览、最终结果和资源状态。无需解释群组语义 |
| Harness Adapter | 原生能力发现、进程或会话的打开、续接、插话、中断、关闭和观测 | 把各 Harness 差异封装在本机，向 Runtime 暴露实际支持的能力 |
| Storage | Artifact 文件、Record 交互记录、访问控制、存储索引及回收 | Web 与 Runtime 按授权直连。Server 维护协作数据和资源引用 |
| Web | 选择成员、引用、发送、查看轨迹和显式控制 | 展示 Server 已确认的事实。刷新不改变处理进度 |

### 对象关系与可重建视图

```text
Agent ──作为 AI 身份──┐
User  ──作为真人身份──┴─ Member ──属于── Session
                           │ 发送            │ 创建者在本群
                           ▼                 ▼
                        Message ◀──到期── Trigger
                           │ 0..N 个实际收件人
                           ▼
                        Delivery ──按成员组织── Inbox
                           │ 合并 / 追加 / 重试
                           ▼
                        Execution ──最终结果── 0..1 条回复 Message
```

- **Session History**。持久化群内位置与消息引用，按序读取正文。它不能代替每名成员的消费记录。
- **Inbox**。按 Member 查询有效投递。AI 待消费工作由执行输入关联和回执进一步筛选。
- **Member Context**。构建输入时按成员可见范围、已交付历史、当前输入和引用资料选取。原生会话失效后可以重建可见部分。
- **协作轨迹**。引用关系说明资料来源，已交付输入与最终回复说明哪次处理产生了回答。允许分叉与合并。两种关系不可互相替代。
- **Owner、Task、Coordinator**。Owner 是本群一名 AI Member。业务任务由 Session 承载，需要独立团队和历史才拆子群。委派、追问、汇总由成员通过普通消息完成，建议取消独立 Coordinator。
- **Skill、Workflow、MCP**。手册和 Skill 都可作为 Knowledge 独立演进。Workflow 表达业务做法，首版由模型遵循。MCP 连接工具。Loom 指定要提供的能力，Harness 报告实际可观测的加载和连接状态。已配置不能证明已加载或调用。

### 贯穿全程的标识

| 标识或位置 | 范围 | 用途 |
| --- | --- | --- |
| AgentID / MemberID | 全局身份 / 一次入群身份 | 投递、顺序、上下文隔离按 MemberID |
| MessageID / HistorySeq | 消息实体 / 某群内的位置 | 跨群共享一条消息，展示编号按群确定 |
| (MessageID, MemberID) / DeliveryOrder | 一份投递 / 一名成员的收件顺序 | 一个消息可投多人，同一投递补入下一轮时保留身份 |
| ExecutionID / index | 一次尝试 / 该尝试内每个方向的帧位置 | WebSocket 的 id 取 ExecutionID，输入、输出各从 0 编号。Server 不把群 MessageID 当成交互 ID |
| NativeSessionID | 特定原生环境的上下文 | 多次尝试可复用，不能用于判断某条输入是否已处理 |
| RecordID | 一条可观测记录 | 同一交互共享前缀，后缀从 1 递增。与帧位置无一一对应关系 |

下文 ID 为字符串，时间用 RFC 3339。Server 领域示例时长用秒，现行 Runtime 的 idle_timeout 使用时长字符串。可选字段未设置时省略。示例呈现校验后的对象，调用方不得伪造身份、计数、执行结果或投递状态。JSONL 的每行是一条独立数据。

## 1. Knowledge、Version、Relation

Knowledge 保存稳定身份，Version 保存不可变内容，Relation 说明两份知识的联系。下面依次是两份知识、各自的版本和一条关联。

```jsonl
{"id":"k1","title":"登录手册","form":"manual","current_version_id":"v1"}
{"id":"k2","title":"登录评审","form":"skill","current_version_id":"v2"}
{"id":"v1","knowledge_id":"k1","files":[{"path":"login.md","text":"空密码必须拒绝。"}]}
{"id":"v2","knowledge_id":"k2","files":[{"path":"SKILL.md","text":"---\nname: login-review\ndescription: 评审登录校验逻辑\n---\n验证空密码被拒绝。"}]}
{"id":"r1","from_id":"k2","to_id":"k1","description":"评审中的空密码用例依据登录手册的输入校验规则。"}
```

- 建议用文件集合同时表达单篇手册和完整 Skill 包。路径相对知识包根目录。示例只展示文本文件。版本只能指向所属知识，更新时保留旧版本。
- 首版示例用 manual、skill 两种交付形式。Workflow 可以写进手册或 Skill。经验可以沉淀到任一种形式。关联按知识 ID 双向检索，改动手册只提示复核，模型判断是否要同步修改 Skill。

## 2. Agent

```json
{"id":"a1","name":"张三","description":"登录模块评审","tags":["账号"],"knowledge":["k2"]}
```

必填 id、name。description、tags、knowledge 可选。knowledge 是优先发现的知识 ID 列表，不授予访问权限。执行环境由 Member 选择，已提交的工作使用 Execution 中固定的版本与配置。

**知识更新路径。** 手册 k1 修订后发布新版本，沿 r1 找到 k2，请维护者或模型复核登录用例。需要更新才为 k2 发布新版本。Agent.Knowledge 继续指向 k2。后续首次提交选择可用版本并固定在执行中，已运行的输入不被改写。首版无需在每次执行前用模型重新组装 Skill。

## 3. Session

```json
{
  "id":"s1","name":"登录评审群","tags":["登录","评审"],"owner_member_id":"m1","state":"open",
  "max_auto_deliveries":30,"auto_delivery_count":0
}
```

- id、name、owner_member_id、state 必填。owner_member_id 指向本群 AI 成员。首次建群与创建 Owner 一起完成。state 建议只存 open、closed。可选 parent_session_id 表示上级群。tags 是本群标签列表，省略时为空。业务流程按 Knowledge 组织，由成员按需加载。
- 无 goal。工作要求和变更通过 Message 传达。群名用于检索。成员列表由 Member.session_id 查询，消息顺序由群历史条目记录。
- max_auto_deliveries 是正整数，示例 30 尚非默认值。auto_delivery_count 是 Server 维护的非负整数。真人主动发言清零，AI 到 AI 按实际放行的收件人数计数，重传不计。超限的整批投递等待确认。计数与待确认投递分别保存。真人新发言使本群已有待确认投递全部失效，保留原消息。明确放行或取消仅作用于指定批次。放行先清零再计入本批实际放行数，取消不改计数。

**会话管理。** 负责人分工与汇总，群内每名成员都可主动发消息。父群和子群分别维护历史，跨群首版仅开放已关联群之间的 Owner 通信。父群要求返工和子群重新交付均使用新消息。汇报、验收、关群是不同动作。关群前检查未决工作并停止该群的新计划触发。

**自动协作。** 由发送群在放行前按一条消息的去重后 AI 收件人数统一检查额度，检查、扣减与投递放行须保持一致。AI 创建的计划同样适用。重试、重放、浏览及工具调用不计数。系统定时发送不能代替真人主动发言清零。超限整批保留，现有运行可完成。同群可以同时有多次待确认投递。旧项不占用成员投递顺序，也不阻塞新协作。

## 4. Member

下列两名 AI 成员都来自 a1，另有一位真人。示例仅保存每名成员自己添加的标签。

```jsonl
{"id":"m1","session_id":"s1","name":"登录开发","agent_id":"a1","context_epoch":1,"tags":["后端","评审"],"config":{"runtime_id":"dev","harness":"codex","model":"m","effort":"high","cwd":"/srv/login"}}
{"id":"m2","session_id":"s1","name":"登录测试","agent_id":"a1","context_epoch":1,"tags":["测试"],"config":{"runtime_id":"dev","harness":"codex","model":"m","effort":"low","cwd":"/srv/test"}}
{"id":"m3","session_id":"s1","name":"小林","user_id":"u1"}
```

- id、session_id 必填。agent_id 与 user_id 二选一。AI 成员持有 config，至少指定 runtime_id、harness、cwd。模型与思考强度可沿用 Harness 默认值。真人没有执行配置。
- Member.name 是群内展示和点名用的名字，独立于 Agent.name。建议入群时确定名字，出现重名时提示区分。最终绑定 MemberID，改名不重定向已发布的消息。历史展示当前群内名，退出后显示最后身份。重新入群分配新 MemberID。详见[成员命名与渲染示例](PROMPT.md)。
- 建议 tags 只写成员自有标签。展示和检索取 Session.tags 与 Member.tags 的去重并集，真人和 AI 都适用。群标签变化对已有和新加入的成员同时生效。m1 的有效标签为登录、评审、后端。群删除评审后，m1 自己添加的评审保留，m2 的评审消失。继承仅限当前群，不回写 Agent，也不改变权限或投递目标。
- AI 成员主动清空时递增 context_epoch，清空前的在途输入按原快照收尾，禁止跨清空边界追加。只检查本成员在当前上下文代次的 Native Session。无法续接则重建成员上下文，不查找历史 Native Session。交付未决时先核实。

**身份与配置的变更。** 入群身份固定，替换成另一 Agent 时分配新的 MemberID。仅切换模型、Harness 或工作目录仍是同一 Member，未提交的工作采用新配置。旧结果始终归原尝试，不能覆盖新身份或把已失效的原生上下文重新激活。

## 5. Message 与群历史条目

以下为两条用户消息和一条 AI 回复。首次发送后追加的限制独立保留在群历史中。

```jsonl
{"id":"q1","session_id":"s1","sender_member_id":"m3","content":[{"type":"mention","member_id":"m1"},{"type":"text","text":" 检查登录校验"}],"created_at":"2026-12-28T08:00:00Z"}
{"id":"q2","session_id":"s1","sender_member_id":"m3","content":[{"type":"mention","member_id":"m1"},{"type":"text","text":" 只读检查"}],"created_at":"2026-12-28T08:00:02Z"}
{"id":"q3","session_id":"s1","sender_member_id":"m1","content":[{"type":"text","text":"空密码会被拒绝。"},{"type":"artifact","artifact_id":"f1"}],"created_at":"2026-12-28T08:00:10Z"}
```

- session_id 是发送群，sender_member_id 是发言者。content 是不可变的有序块列表，支持 text、mention、reference 和 artifact。点名与引用保留在原句位置。目标和引用是从块提取的只读视图，不另存两份可写数组。计划消息另存 trigger_id、scheduled_at 以便去重和追溯。
- mention 中 member_id 和 session_id 二选一，后者在首次建立 Delivery 时只投给目标群当前 Owner。仅本次正文的点名产生收件人，按实际成员去重。无目标时只发布。跨群须校验权限，广播需明确选择范围。选择连续不自动沿用上条的收件人或引用。
- reference 仅用于群内消息，必填 message_id，可选 excerpt。跨群消息必须自包含，不允许携带 reference。Server 按权限固定要分享的原文或摘录。整条引用递归展开，摘录只带选区。引文中的点名和附件不会自动产生投递或文件转发。

- AI 正常输出的来源由 Server 从 Execution.reply_message_id 反查本次已交付的 inputs，再经 Delivery 找到原消息。例如 q3 回答 q1、q2，无需把两条消息再作为引文发送。没有点名时仍可在群内查看回答。需要对方继续处理时才向其投递。
- 群历史条目仅记录顺序和消息引用。跨群消息可出现在多份历史中。每群 history_seq 单调递增，同群同消息只入列一次。

```jsonl
{"session_id":"s1","history_seq":1,"message_id":"q1"}
{"session_id":"s1","history_seq":2,"message_id":"q2"}
{"session_id":"s1","history_seq":3,"message_id":"q3"}
```

### 回复和引用如何组合（建议）

把「回复」作为发送时的操作。选择成员只设置目标，选择具体消息则预选原作者并附上原消息。选择「引用」只添加资料，收件人由发送者另选。三个例子都沿用 q3，原作者是 m1。

| 用户 m3 的操作 | 目标 | 本次带给收件人的资料 |
| --- | --- | --- |
| 回复成员 m1 | m1 | 无 |
| 引用 q3 中的文字，请 m2 复核 | m2 | q3 的选中片段 |
| 直接回复 q3 | m1 | q3 自身的正文 |

```jsonl
{"id":"q4","session_id":"s1","sender_member_id":"m3","content":[{"type":"mention","member_id":"m1"},{"type":"text","text":"继续检查移动端。"}],"created_at":"2026-12-28T08:01:10Z"}
{"id":"q5","session_id":"s1","sender_member_id":"m3","content":[{"type":"mention","member_id":"m2"},{"type":"reference","message_id":"q3","excerpt":"空密码会被拒绝。"},{"type":"text","text":"这个结论在移动端也成立吗？"}],"created_at":"2026-12-28T08:01:20Z"}
{"id":"q6","session_id":"s1","sender_member_id":"m3","content":[{"type":"mention","member_id":"m1"},{"type":"reference","message_id":"q3"},{"type":"text","text":"这个结论是怎么验证的？"}],"created_at":"2026-12-28T08:01:30Z"}
```

m2 收到 q5 后只需向提问人 m3 回答，m1 不会因被引用而收到投递。若 m2 选择「回复 q5」，则直接引用 q5，构建输入时一并带上 q5 引用的 q3 摘录。q6 给 m1 的输入可组织为以下文本。

```text
发件人  用户 m3
引用    登录开发 在本群 #3 的发言
        空密码会被拒绝。
本次问题  这个结论是怎么验证的？
```

Server 解析引用并构造输入，Runtime 仍接收 text 和 artifact。该简化保留了投递与上下文语义。当目标、引用和正文完全相同时，历史无法区分「点击回复」和「选择全文引用并发给原作者」两种界面操作。首版建议接受这一点。

### 消息的双向转换

Web 直接编辑和展示有序块。AIMemberAdapter 先为收件人选定上下文，再调用 [Prompt](PROMPT.md) 的 BuildInput 渲染输入。同一组件的 ParseOutput 按配套格式将最终回答解析为有序内容块。调度不由转换函数决定。编号解析使用 (发送群 ID, history_seq) 找到稳定 MessageID。展示时按接收群的可见位置渲染。详见[群内编号和按人分轮示例](MESSAGE_FLOW.md)。

### Agent 如何填写收件人和引用（语法提案）

Web 通过选择器提供收件人和选中的原文。AI 成员通过最终回复里的标记表达同样的选择。两种入口都由 Server 校验并写成同一种 Message。以下语法供讨论。

假设小林是 m3，q5 是本群第 5 条消息。Server 为 m2 提供自己的身份、可联系对象，以及本次输入涉及的消息编号与原文。稳定规则可以复用，无需注入全部群历史。

```text
你是 登录测试。可联系 @登录开发、@小林。
本群 #5 小林问「这个结论在移动端也成立吗？」
所引 #3 登录开发 写道「空密码会被拒绝。」
```

m2 希望请 m1 针对小林的问题补充测试，可输出一句话。

```text
@登录开发 请针对 [[#5]] 补充移动端空密码测试。
```

Server 将点名和引用解析成有序块，位置由块顺序表达。后续按块内的稳定标识投递。

```json
{"id":"q7","session_id":"s1","sender_member_id":"m2","content":[{"type":"mention","member_id":"m1"},{"type":"text","text":" 请针对 "},{"type":"reference","message_id":"q5"},{"type":"text","text":" 补充移动端空密码测试。"}],"created_at":"2026-12-28T08:02:00Z"}
```

m1 收到以下输入。小林没有被点名。q7 只保存对 q5 的直接引用，生成 Input 时沿 q5 的引用再取 q3 的摘录。

```text
发件人  登录测试
收件人  登录开发（你）
摘录    本群 #3 登录开发「空密码会被拒绝。」
引用    本群 #5 小林（引用 #3）「这个结论在移动端也成立吗？」
正文    @登录开发 请针对 [[#5]] 补充移动端空密码测试。
```

| 意图 | Agent 最终回复中的写法 | Server 处理 |
| --- | --- | --- |
| 只请小林继续工作 | @小林 请提供复现步骤。 | 只填目标 m3 |
| 回复小林的第 5 条消息 | @小林 关于 [[#5]]，请提供复现步骤。 | 目标 m3，引用 q5 |
| 请同事看另一人的资料 | @登录开发 请核对 [[#5]]。 | 目标 m1，引用 q5 |

- 建议首版只要求模型掌握点名和整条引用。普通 #5 只作文字，避免误把 Issue 或 PR 编号变成引用。模型指定逐字摘录的语法待定，Web 选中的片段仍可直接提交。
- 点名按给模型的名单解析，发送时复查身份和权限。编号只在发送群解析，校验发送者可见且允许向目标分享。只见过摘录不能据此转发未授权全文。跨群发送时禁止携带引用，要求发件人写清必要内容。
- 若目标有歧义或引用不可用，建议保留回复，显示未投递原因，不猜测目标或丢掉资料后继续派发。重连补回沿用已保存的解析结果。引文、示例代码、历史与工具输出中的标记均不触发投递。
- Server 负责将结构化消息组织成接收者的自然语言上下文。Runtime 继续使用 text 和 artifact 内容块。AI 无需另调 MCP 发送同一条回复。

### Message → Input 与 Output → Message（建议）

Server 按收件人把一条或多条 Message 组织成一次 Input。Input 可以含文本和文件引用，Prompt 是其中面向模型的文本表达。首帧另带执行快照。Runtime 回传的最终 Output 由 Server 解析为新 Message。群历史保留原消息。Execution 保存实际输入或可以精确重建它的不可变引用。模型看到的材料应与发送者明确选择的内容一致。

**发送时确定引用。** 以下是独立示例。在群 s9 中，张三的消息 x1 排在 #42，李四的消息 x2 排在 #44。李四输出中的 `[[#42]]` 按发送群解析成 x1。校验可见性及分享权限后固定被引用的正文版本或摘录。该示例仅限群内。

```jsonl
{"id":"x1","session_id":"s9","sender_member_id":"zhang","content":[{"type":"text","text":"登录异常可能是 Cookie 过期导致的。"}],"created_at":"2026-12-28T09:10:00Z"}
{"id":"x2","session_id":"s9","sender_member_id":"li","content":[{"type":"mention","member_id":"wang"},{"type":"text","text":" 请验证 "},{"type":"reference","message_id":"x1"},{"type":"text","text":" 中提到的 Cookie 过期问题。"}],"created_at":"2026-12-28T09:12:00Z"}
```

**下发时组织输入。** Server 取王五本轮的 Delivery，按各自来源展开显式引用。以下只展示本轮消息部分。称谓和协作规则可由稳定的系统指令提供，引用资料放在本轮输入里。

```text
你是王五。李四在本群 #44 发给你一条消息。

引用资料（本群 #42，张三）
> 登录异常可能是 Cookie 过期导致的。

当前消息（本群 #44，李四）
@王五 请验证 [[#42]] 中提到的 Cookie 过期问题。
```

- 首版建议显式引用在当前输入中出现一次。即使 Native Session 曾见过该消息，也不假定模型仍记得原话。若已在本次组装的历史中完整呈现，则沿用带编号的原文，避免重复。只选片段时不得借去重扩展为整篇。连续消息合并保留各自作者、编号及引用对应关系，追加输入独立携带其所需的引用。
- 只沿显式 reference 块递归。若 #42 引用了 #41 的复现步骤，王五将同时看到 #41 和 #42。相邻消息、执行输入、工具轨迹、附件及原作者的私有历史不自动纳入。引用本身不会向张三投递，也不在王五的队列中新增一份 x1。
- 原生会话重建时，王五可使用的历史由上下文恢复规则决定，与李四本次引用的范围分开。发送前无法解析、无权分享或超预算的引用应指出问题，请求调整，不能静默丢失。

**收到最终输出后发布。** 假设王五完成验证后输出「@李四 已复现，刷新 Cookie 后登录恢复。」Server 只解析这份最终输出，按王五的身份生成 x3。它没有引用标记，不携带 x2 的引用。由执行输入和最终回复的关联可查到 x3 回答了 x2。

```json
{"id":"x3","session_id":"s9","sender_member_id":"wang","content":[{"type":"mention","member_id":"li"},{"type":"text","text":" 已复现，刷新 Cookie 后登录恢复。"}],"created_at":"2026-12-28T09:15:00Z"}
```

如果王五写「@李四 关于 [[#44]]，已复现」，新消息只保存对 x2 的直接引用。Server 在为李四构建 Input 时沿 x2 → x1 展开，依次呈现 #42、#44、王五的新消息。Server 使用相同交互 ID 的终态去重，预览和工具事件均不生成群消息。

### 递归引用的边界（试行建议）

1. 每条 Message 只保存直接引用。以本轮投递顺序为起点，按稳定的引用顺序遍历。先展示被引用的资料，再展示引用者，最后展示本轮请求。分支共享同一资料时正文仅呈现一次，保留每个来源的关联。每条引用都必须在本群可见。
2. 每一层都要验证可见、可分享和可用范围。摘录视为叶子，不从其原消息继续扩展。相同来源的不同摘录不能互相覆盖。去重键包含消息、版本和选区。不要扫描原文中的编号重新建立关系。
3. 以当前路径检测环，以本次已展开集合去重。保留本轮正文的预算，限制遍历工作量和展开后的输入大小。遇到循环、权限不足、来源缺失或超预算时，明确提示无法完整展开并要求调整，不悄悄删除依据或扩大分享范围。预算值待实测。
4. 同一次执行重传复用已冻结的输入，避免按变化后的群历史重算。原生会话重建只恢复该成员获准使用的历史。引用提供本次所需资料，不赋予对其他群历史的读取权限。

### System Prompt 与前缀缓存（建议）

- 同一套有效配置下，Server 以确定性顺序生成相同的 System Prompt。共享规则在前，稳定的成员职责随后。成员名单、时间、消息编号、引用和当轮业务材料放在新增 Input 中。动态信息只在有需要或发生变化时提供。权限始终按当前授权校验，实际规则变更应及时生效。
- 本轮输入按必要的环境变化、引用资料、当前请求排列。正常续接只追加新输入，不改写已提交的历史。新建或恢复时再组织必要历史。显式引用可作为本轮重点再次出现，避免重复整段历史。将重复文字追加到末尾仍需处理新增的 token。
- Server 到 Runtime 每次新交互仍可通过 input[0] 的 snapshot 传递有效 system_prompt。追加输入沿用当前快照。Runtime 在打开原生会话或启动进程时应用配置，复用期间不把同一系统指令反复拼进普通消息。System Prompt 变更后按兼容性规则重新打开资源。
- 现行 internal/server/collaboration/thread.go 将成员名单和工作流写入系统指令，internal/runtime/harness/resource.go 按系统指令全文等条件判断资源复用。Codex 在 thread/start 或 thread/resume 传 developerInstructions，Claude 启动时传 --append-system-prompt。上述分层为待验证调整。
- [OpenAI 的缓存说明](https://developers.openai.com/api/docs/guides/prompt-caching/)和 [Anthropic 的缓存说明](https://platform.claude.com/docs/en/build-with-claude/prompt-caching)描述的是模型 API 的前缀复用。Harness 仍可能改写历史、工具定义与指令。进程复用、原生会话续接和模型侧缓存命中需分别观察。
- 验证建议采用同一组多轮样例，包含群成员变更、深层引用、共享引用和原生会话重建。分别检查答案是否使用正确依据、是否漏掉新限制、输入与缓存读取量、首字延迟及进程重开次数。仅在 Harness 提供指标时记录缓存数据，缺失不能当成零命中。

### Session History 是按群组织的有序视图

Message 是消息实体。每条历史位置保存群、群内序号和消息 ID。读取历史时按群内序号排列并取得对应消息。视图可据此重建。位置关系本身需要保留，仅靠发送时间和发送群无法还原另一群中的顺序。群内可见、实际投递和 Harness 已接收分别由历史条目、Delivery 和输入回执表达。

独立示例中，主群 s1 的 Owner 向子群 s2 发送 q9。正文保存一次。两群历史各追加一条位置记录。

```jsonl
{"id":"q9","session_id":"s1","sender_member_id":"m1","content":[{"type":"mention","session_id":"s2"},{"type":"text","text":"请在移动端复测登录后 Cookie 到期的行为，确认跳转到登录页并回报复现步骤。"}],"created_at":"2026-12-28T09:00:00Z"}
{"session_id":"s1","history_seq":42,"message_id":"q9"}
{"session_id":"s2","history_seq":7,"message_id":"q9"}
```

Message.session_id 固定为发送群，历史条目的 session_id 指这份历史属于哪个群。两条位置记录都指向 q9。每群内序号唯一，同一消息重复到达不占用新序号。序号只供本群展示和定位。跨群发送不能附带来源群的引用。获准投递并写入 s2 后，s2 成员可在本群讨论中按 #7 引用 q9。可以直接把消息 ID 追加到各群有序日志，不要求新增表或服务。

## 6. Delivery 与 Trigger

### Delivery

```jsonl
{"message_id":"q1","member_id":"m1","new_turn":false}
{"message_id":"q2","member_id":"m1","new_turn":false}
```

- 每份投递只对应一名实际收件人。以 (message_id, member_id) 为唯一键，重试沿用该投递，不单独分配 ID。按成员保留稳定的投递顺序。Inbox 是对这些记录的查询。
- 每条消息独立确定目标和引用。Delivery.new_turn 为静态属性。真人主动发送默认 false，可指定 true，AI 发言默认 true，Trigger 触发固定 true。真人接收时忽略。独立消息新开一轮，随后的连续消息仍可补充该轮。分轮与引用互不影响。
- Delivery 具有逐人处理状态。成员侧保存跳过和重新入队等决定，正式提交与交付进度依据输入关联和回执得出。按消息可查所有实际收件人的状态，按成员可查 Inbox。重投策略见[协作架构三视图](ARCHITECTURE_VIEWS.md)。详见[引用完整性与级联撤回](MESSAGE_FLOW.md#6-引用完整性与级联撤回)。

### 谁可以改变投递与执行状态

| 动作 | 前提 | Server 保存的变化 |
| --- | --- | --- |
| 发送 | 身份、目标、分享范围有效 | 保存 Message 与群历史位置，放行时为每个实际收件人生成 Delivery。跨群以目标群为地址，创建投递时确定 Owner，重复处理沿用已解析结果 |
| 送达真人 | 真人是明确目标 | 在群中提供可见内容及通知，无需 Runtime。不能把真人未读解释成待执行工作 |
| 级联撤回 | 目标和所有直接、间接引用者均为本人消息，有撤回权限且均未被 AI 消费 | 原子删除消息、各群位置和投递，不保留撤回标记或占位。与引用发布、首次及追加提交互斥 |
| 离线跳过与手动重投 | 因离线跳过且尚未正式提交的收件 | 离线跳过未提交工作。恢复后由有权用户选择重新入队，复用原投递，保留历史收件位置，在当前队尾另开一轮 |
| 决定分轮 | 同一成员按序消费 | 按 new_turn 决定分轮，允许跨发送者合并，不主动等待。已排队的独立消息形成边界，后续连续消息可以补充它 |
| 首次提交 | 前序处理明确，资源窗口可用 | 持久化 Execution、快照、输入、Delivery 映射，再发送 input[0]。等待资源时不预建 Execution |
| 本轮追加 | 同一轮、配置不变、可追加文本 | 保留原快照和交互 id，新增输入 index。现行协议禁止追加文件，建议放入补充轮 |
| 明确拒绝追加 | 证明该位置未进入 Harness | 该输入保留 rejected，原 Delivery 在本轮结束后优先补入下一轮。停止或取消时不自动续跑 |
| 追加交付未知 | 已核对且原轮结束，输入最终回执为 unknown | 保留原回执并暂停该成员后续提交。提示重复执行风险，用户确认后复用同一份 Delivery 手动重投，在队尾另开一轮。其他成员可继续 |
| 用户要求停止 | 已提交且未终结 | 持久化停止意图后发 interrupt。由最终结果判断是否取消成功，不能回滚已发生的外部操作 |

例：A、B 为连续消息，C 独立，D 连续。若 A、B 已在处理且 C 已排队，D 应接续 C。即使 Runtime 有空位也不能将 D 插回 A、B。

### Trigger

用户或 AI 可设置计划。下面是评审结束后再创建的空闲提醒。示例尚未触发。

```json
{
  "id":"t1","session_id":"s1","creator_member_id":"m3",
  "content":[{"type":"mention","member_id":"m1"},{"type":"text","text":"复核有无遗漏"}],
  "rule":{"kind":"session_idle","seconds":600},
  "state":"active","created_at":"2026-12-28T08:01:00Z"
}
```

rule 按 kind 四选一，依次是定时、延时、周期和连续空闲。周期示例只展示固定间隔。

```jsonl
{"kind":"at","at":"2026-12-29T08:00:00Z"}
{"kind":"delay","seconds":1800}
{"kind":"periodic","first_at":"2026-12-29T08:00:00Z","interval_seconds":86400}
{"kind":"session_idle","seconds":600}
```

state 取 active、completed 或 cancelled。可选 next_fire_at 记录下一次到期时间。空闲计时中断时清除该值。计划触发后用 trigger_id 和原定触发时刻去重，创建普通消息。触发前不占执行资源。无论创建者是谁，触发产生的 AI 收件投递均设 new_turn=true。

**空闲判定。** 用户或 AI 通过 Web 或 MCP 创建计划。每次触发复查权限、群状态和创建者身份。仅已设置空闲计划的群需要计时。没有待消费的 AI 投递、没有未结束的执行、没有未核实结果，三项同时满足时才计时。空闲计划自身不算待执行工作。新工作重置计时，到期复核，默认提醒一次。用户可查看并取消 AI 创建的计划。是否收齐汇报由成员判断。

## 7. Execution

一次 Execution 是 Server 为一名 AI 成员向一个 Runtime 发起的一次处理尝试。两端使用同一个交互 ID，各自保留完成职责所需的数据。一次尝试可以接收多次输入，最多有一份最终输出，准备失败时可以完全没有 Harness 调用。

### Server 侧收尾时的状态示例（讨论稿）

```json
{
  "id":"e1","member_id":"m1","context_epoch":1,"runtime_id":"dev","instance_id":"boot-A",
  "snapshot":{"harness":"codex","model":"m","effort":"high","cwd":"/srv/login"},
  "knowledge_versions":["v2"],
  "inputs":[
    {"index":0,"message_ids":["q1"],"state":"delivered"},
    {"index":1,"message_ids":["q2"],"state":"delivered"}
  ],
  "state":"completed","resolved_cwd":"/srv/login",
  "result":{"native_session_id":"thread-9","model":"m"},
  "reply_message_id":"q3"
}
```

- 这是 Server 在释放执行状态前可见的完整示例。首次提交才创建。收尾后按原 ID 保留同一 Execution 的结果与必要关联，详见[协作草稿第 4 项](COLLABORATION.md)。context_epoch 固定本次尝试所属的成员上下文代次，仅供 Server 使用。snapshot 固定执行配置。可选 knowledge_versions 记录实际选定的版本。临时授权不进入长期业务快照。
- 一次尝试只服务一名成员。每个输入的 message_ids 按顺序与尝试上的 member_id 配对即可确定来源投递。若首次提交前已合并，只有 index 0，message_ids 为 ["q1","q2"]。此关联由 Server 保留，不增加 Runtime 协议字段。此例 q2 在提交后追加，仍使用 e1。未收尾时还需保留实际提交内容或可精确重建它的不可变引用，便于断线重传。
- state 是尝试进度，建议取 submitted、preparing、queued、running、cancelling、completed、failed、cancelled、unknown。输入状态由逐条回执更新。原生会话 ID、实际模型、绝对工作目录仅在已知时填写。失败可带 error_code 和 error。
- 成功回复通过 reply_message_id 关联，现行协议允许空输出，成员应回复却未回复时标明缺失。重传使用同一 id 和 index。确认需要重做才创建新的执行，并可用 retry_of 关联前次尝试，沿用原始投递。

### 同一 Execution 收尾后（字段示例）

下例展示上述 e1 收尾后可查询的业务事实。终态核对和去重还需保留必要的来源与提交依据，具体存储布局留给 Store。

```json
{
  "id":"e1","member_id":"m1","context_epoch":1,
  "inputs":[
    {"index":0,"message_ids":["q1"],"state":"delivered"},
    {"index":1,"message_ids":["q2"],"state":"delivered"}
  ],
  "state":"completed","reply_message_id":"q3",
  "resolved_cwd":"/srv/login","result":{"model":"m"}
}
```

两份示例描述同一次尝试的不同阶段。未发布回复时省略 reply_message_id。正文从 Message 读取，原生轨迹按需另查 Record。历史回放无需保留完整 Prompt、配置快照或临时访问凭据。

### Runtime 侧的运行状态（现有实现）

以下是同一 e1 在追加期间的逻辑快照，便于对照 Server 的完成记录。仅示意 Runtime 内存里的状态，无需新增报文或持久化对象。

```json
{
  "id":"e1","phase":"running","resolved_cwd":"/srv/login",
  "inputs":[
    {"index":0,"state":"delivered"},
    {"index":1,"state":"running"}
  ],
  "can_steer":true,"next_output_index":0
}
```

1. Worker 收到新 id 的 input[0]，解出请求和配置，创建 Execution。准备工作目录及附件，准备完成后才交给对应的 Harness 调度队列。
2. 相同 id 的后续 input 按 index 追加。在 Adapter 取走首批输入前到达的文本可合并进首批。取走之后通过原生插话交付，若不支持则明确拒绝。取走首批是判断边界，不能只看 running。Runtime 按位置去重和报告交付状态，不解释群消息。
3. 获得资源后，Adapter 创建或续接 Native Session，调用 Conversation.Turn。工具步骤、增量输出和插话属于当前尝试。delivered 仅说明某一输入已交给 Harness，尝试仍可继续或失败。delta 仅预览。
4. Runtime 收尾后移除活动 Execution，保留逐条输入结论与终态回执供重连补发。成功以 output 结束，失败或取消以状态结束。Server 可靠保存结果后发送 ACK，Runtime 释放回执。进程和 Native Session 仍可复用。断线未确认时 Server 只能显示已知进度。
5. 若 input[1] 明确被拒，e1 的正式回复只关联实际交付的 (q1, m1)。建议 Server 保留 (q2, m1) 待补充轮。若交付未知先核实，不重复执行。若 input[1] 成功交付则按第 8 节的正常示例处理。

实现参照 internal/runtime/execution/execution.go、internal/runtime/worker/dispatch.go、internal/runtime/harness/resource.go。Server 现行结构见 internal/server/collaboration/execution/execution.go，仍含 Assignment 等旧字段。上面的 Server 示例是目标结构。

## 8. Runtime、Harness、Model 与原生会话

以下按现行 WebSocket 字段展示注册及本例的关键帧。省略 sync、中间状态及附件上传过程。模型 m、能力值和目录均为示例。

```jsonl
{"kind":"register","runtime_id":"dev","instance_id":"boot-A","workspace_root":"/srv","harnesses":[{"name":"codex","max_concurrency":2,"queue_limit":256,"models":[{"id":"m","name":"Example","efforts":["low","high"]}],"capabilities":{"persistent":true,"streaming":true,"interrupt":true,"steer":true,"live_model_switch":false,"resume":true}}]}
{"kind":"message","id":"e1","type":"input","index":0,"content":[{"type":"text","text":"检查登录校验"}],"snapshot":{"harness":"codex","model":"m","effort":"high","cwd":"/srv/login"},"record_meta":{"group":"s1","group_created_at":"2026-12-28T07:50:00Z","first":{"source":"loom","version":2,"session_id":"s1","member_id":"m1","agent_id":"a1"},"next":{"source":"loom","version":2}}}
{"kind":"status","id":"e1","index":0,"state":"delivered","resolved_cwd":"/srv/login","can_steer":true}
{"kind":"message","id":"e1","type":"input","index":1,"content":[{"type":"text","text":"只读检查"}]}
{"kind":"status","id":"e1","index":1,"state":"delivered"}
{"kind":"message","id":"e1","type":"output","index":0,"content":[{"type":"text","text":"空密码会被拒绝。"},{"type":"artifact","artifact_id":"f1"}],"result":{"native_session_id":"thread-9","model":"m"}}
{"kind":"ack","id":"e1"}
```

- runtime_id 是稳定的资源身份，instance_id 标识当前启动实例。Harness 按 Runtime 下的 name 区分，Model 按 Harness 下的 id 区分。进程归 Runtime 管理，无独立 Server 业务协议。
- 上例只展示交给 Harness 的任务正文，点名已由 Server 解析。首帧固定 snapshot，追加复用该配置。输出从 0 独立编号。群消息 q1、q2、q3 通过 Server 的投递和回复映射关联 e1。
- 下次执行可在新 input[0] 顶层带 native_session_id 续接 thread-9。原生会话可跨执行复用，不能单独用来识别交互。Server 可靠保存终态后确认。
- 现行协议还包括 sync、inventory 和 interrupt。具体字段见仓库内 docs/EXECUTION.md、internal/api/execution/frame.go 和 registration.go。

### 通信操作与调度职责

| kind | 方向 | 关键字段与行为 |
| --- | --- | --- |
| register | Runtime → Server | runtime_id、instance_id、harnesses、reports。重连时核对逐输入结论与待确认终态 |
| sync | Server → Runtime | settings、storage、reports。同步设置和可用凭据，恢复调度前处理停止请求 |
| inventory | Runtime → Server | harness、running、queued、idle、max_concurrency、startup_ms。供观察负载，不能证明某条消息已交付 |
| message | 双向 | input 提交或补充，delta 预览，output 返回完整结果。只有首个 input 携带 snapshot 和可选的续接、记录元数据 |
| status | Runtime → Server | 有 index 的逐输入状态，或无 index 的 failed、cancelled 终态。error_code 可注明可识别的失败原因 |
| interrupt | Server → Runtime | 按 id 请求停止，和撤回群消息分开 |
| ack | Server → Runtime | 按 id 确认终态可靠保存。输入回执不承担整轮 ACK 的职责 |

以下为独立示例。e2 请求停止，e3 在续接阶段明确未接受输入。不能把两条终态解释成同一次执行。

```jsonl
{"kind":"sync","settings":{"limits":{"codex":2},"idle_timeout":"10m"}}
{"kind":"inventory","harness":"codex","running":1,"queued":0,"idle":0,"max_concurrency":2,"startup_ms":210}
{"kind":"interrupt","id":"e2"}
{"kind":"status","id":"e2","state":"cancelled"}
{"kind":"ack","id":"e2"}
{"kind":"status","id":"e3","state":"failed","error_code":"native_session_unavailable_before_input","error":"原生会话不可用，本次输入未被接受"}
{"kind":"ack","id":"e3"}
```

Server 按 Runtime 与 Harness 分别维护提交窗口，首轮下发占用一个名额，进入 running 或提前结束时释放一次。追加、停止和补回不重复占用名额。窗口满时保留 Server 侧待投递工作。Runtime 在每个 Harness 内按同一策略调度，综合排队时间、被超越次数和兼容资源的复用收益，同分按先到顺序。按需启动，兼容时复用，空闲超时回收。队列软限制和实际并发上限分别控制下发量和资源占用。

### 正常完成与重连共用的处理顺序（已确认）

1. **核对来源**。验证派发时的 Runtime 实例、交互 ID 和输入位置。相同结果重复到达只补 ACK，冲突结果转核实。相同 RuntimeID 换实例保留资源绑定，不能由此推断旧工作未发生。
2. **确定结果**。按实际交付的输入关联消息。保存逐输入状态、终态、执行所用环境、原生会话结果及回复内容。空 output 标明缺少公开回复，不能自动补造业务结论。
3. **一次业务提交**。ResultHandler 组织结果处理，Prompt 解析最终输出，Messaging 校验发布和投递。将上一步的结果与实际产生的回复、历史位置、投递或待确认目标、未投递原因及额度变更一起持久化。见[业务提交与结果确认](COLLABORATION.md#业务提交与结果确认)。
4. **再确认**。Server 确认整次业务提交成功后发送 ACK。此时无需等接收者实际执行完。确认尚未写入时由 Runtime 补回，确认完整写入后由 Server 恢复未完成动作。首版文件写入中断可能需要人工核对。Runtime 进程同时丢失且缺少可靠凭据时保留 unknown，不承诺外部副作用恰好一次。

Server 或连接异常时，Runtime 暂停新开工，已在 Harness 运行的工作可继续。恢复后先核对再放行。准备阶段明确报告没有接受输入且原生会话已失效时，建议至多自动重建一次，沿用原 Delivery，创建新执行并记录 retry_of。若输入可能已经生效，禁止依错误文案自动重跑。

## 9. Artifact 与 Record

以下分别是文件元数据和第一帧输入记录。文件内容由 Storage 单独提供，聊天消息只带文件 ID。

```jsonl
{"storage_id":"default","artifact_id":"f1","name":"review.txt","size":128,"media_type":"text/plain","state":"ready"}
{"id":"e1-1","observed_at":"2026-12-28T08:00:01Z","direction":"input","meta":{"source":"loom","version":2,"session_id":"s1","member_id":"m1","agent_id":"a1"},"data":{"format":"adapter","text":"检查登录校验"}}
```

Record 的 id 由交互 ID 和从 1 开始的观测顺序组成。direction 取 input 或 output。meta 来自首帧或后续帧模板，data 保存经处理的原生事件或适配器数据。批写时外层使用 group、group_created_at、records 和可选 last_ids。Record 的观测顺序与协议的输入输出 index 各自独立。字段见 internal/api/storage/record.go。

**数据路径。** Server 发放访问所需的元数据与临时授权。Web 和 Runtime 直接传输文件。浏览器本地文件及准许转存的外部资源先生成 Artifact 引用。Runtime 准备附件完成后才调度。Harness 可通过配置的发布工具上传产物，在回复中带文件 ID。引用消息不隐式转授权附件。

**保留边界。** Recorder 在 Adapter 可观测的输入、输出、收尾处采集，经独立批写路径送入 Storage，按记录 ID 去重。Storage 管索引和回收，Artifact 按最近使用情况、Record 按旧群组整组回收。回放资料过期时显示缺失，群消息和执行结果仍可查。若再次执行必须读取已过期文件，应明确要求补充。

## 10. 走查场景与预期结果

**本轮验证范围。** 已解析 19 组 JSON 或 JSONL 示例，检查身份、跨群位置、递归引用、投递与回复映射。14 帧 WebSocket 示例通过现行 Go 类型严格解码，覆盖七种 kind。临时测试验证了 Runtime 重复追加同一输入只保留一个位置，取消和原生会话失效能分别识别。现有 API、Server 协作、Runtime 执行、调度和 Worker 相关测试通过。未进行真实模型调用、缓存性能对比或崩溃注入。以下列出目标验收场景。

1. 按建议的命名策略，将 a1 改名，m1、m2 保持各自的群内名。将 m1 改名后，历史消息与原有投递仍绑定 m1。m2 不会收到发给 m1 的输入。
2. 切换 m1 的模型后，e1 的已提交配置保持原值。用户可从两条消息分别查到同一次尝试和同一份最终回复。
3. 重放 e1 的 output 仍只生成 q3 一次。关闭 Record 采集后仍能从 q3 回查 q1、q2 和实际交付状态。
4. s1 的目标变化直接发送新消息。收件人、输入映射和群历史可以说明谁收到过变更。没有收到变更的成员不会因修改某个群字段而自动获知。


| 场景 | 应验证的结果 |
| --- | --- |
| 一条消息同时点名两位 AI，第一位刚提交时用户撤回 | 撤回和首次提交只有一方成功。无部分撤回、部分执行 |
| 两人同时产出点名消息，群额度只剩一次 | 只有一份单人投递可放行。重放结果不再扣减。发言清零不靠语义判断 |
| 两条引用分支指向同一资料，一条另含受限来源 | 原文只展开一次，保留分支关系。无权转发的部分不泄露，界面提示调整 |
| 首次输入已交付，追加先于完成消息发送但未交付 | 只把已确认交付的输入算作回答依据。明确拒绝则进入补充轮，未知则先核实 |
| 同群一名成员更换模型，另一人仍在运行 | 原执行及已接收的追加使用原快照。新提交采用新配置，其他成员不受影响 |
| 正常 output、重连补回、写入后未 ACK 三种路径 | 回复、续接依据、委派与计数完全一致，各产生一次。故障注入应覆盖每个持久化边界 |
| 后台编译 40 分钟没有发言 | 仍有活跃执行，不触发空闲提醒。完成后重新计算连续空闲时长 |
| 同一 Agent 以两名成员加入，成员表发生变更 | 身份、收件与上下文隔离。名单更新不应迫使无关执行重开，授权变化立即重新校验 |

## 11. 对照现行实现的评审结论

以下是源码走查发现及设计建议。文件位置基于本轮工作树。第 10 节中的故障场景仍需实现和验证。

| 优先级 | 证据与风险 | 建议处理方式 |
| --- | --- | --- |
| 高 | internal/server/collaboration/scheduler.go:289–315 先保存并 ACK，之后才处理后续委派。recovery.go:33–38、82–136 对已完成记录跳过后续处理，补回路径也未执行相同的委派逻辑。可能看得到回答却没有人接手 | 统一结果入口。原子提交结果和投递决定后再 ACK，重复补回不再派发 |
| 高 | internal/server/collaboration/agent.go:317 与 turn.go:199–216 分别清除和保存旧线程。execution/recovery.go:15–29 恢复附件与文本，未保留与正常路径相同的续接信息 | 旧结果归旧尝试。按成员、当前配置、实际消费进度及清空边界检查续接，正常与补回共用规则 |
| 高 | internal/runtime/execution/execution.go 的 digest 覆盖输入帧。Server 重新拼引用、替换临时附件授权或更改快照可能让同位置重发产生冲突 | 重连先查回执。需要重发时校验原输入一致性。若短期授权已变，不能把变化后的帧冒充重传。具体续签方案待定 |
| 中 | internal/server/collaboration/recovery.go:41 仍处理预建的 pending Execution。现行交互输入和新设计的多人投递语义不完全相同 | 将提交前排队归 Delivery。Server 只在首次提交时创建 Execution |
| 中 | internal/server/collaboration/thread.go:63–91 将名单和工作流写入 System Prompt，internal/runtime/harness/resource.go:35 以全文相等作为复用条件之一 | 将动态资料移到新增 Input，保留稳定规则，按第 5 节实测效果和缓存收益 |
| 中 | internal/api/execution/frame.go 允许成功空输出。成员成功处理后应有可见回答 | 并列显示执行结果与回复缺失，保留审计依据。后续决定是否提供人工补答入口 |
| 中 | internal/api/execution/protocol.go:20 已定义原生会话失效码，Codex 适配器只在特定续接异常下明确返回它。并非所有错误都证明输入没被接受 | 按适配器逐项验证可识别失败，其他情况保留核实路径 |

### 定稿前需要决定的三个问题

1. **额度参数**。按批独立确认已明确。默认阈值与单批超额提示仍待选定。
2. **引用无法完整展开时怎么处理**。建议首版明确提示缩小选区或移除引用。输入预算、遍历上限与模型指定摘录语法尚未固定。
3. **断线后如何安全补交**。终态 ACK 边界已确定。尚需明确未决输入的恢复验证和短期附件授权失效时的续签方式。
