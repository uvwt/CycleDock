# Agent Runtime 与上下文

完整决策见 session-first-adk.md。

## 1. 核心原则

Card owns the session; Turn owns the intent; Attempt owns the execution.

中文：Card 保存连续 Agent Session；Turn 保存一次工作输入；Attempt 保存一次执行状态。

旧原则“每个 Run 独立构建上下文、raw tool result 不跨 Run”已经废弃。

## 2. 一次正常交互

~~~text
Human message
→ create Turn
→ Dispatcher claims Turn
→ create Attempt / ADK invocation
→ ADK Runner.Run(card session, message)
→ Session Events:
   user input
   model response
   tool call
   tool response
   ...
→ final response
→ Attempt completed
~~~

下一次 Human message 进入同一个 Card Session。

内置 Agent 可调用 `cycledock_send_card_message(card_id, content, idempotency_key, dispatch_mode, intent)`，向同一 Workspace 的另一张已有卡片追加消息并排队新的 Turn；`dispatch_mode` 决定排队还是打断，`intent=append_work` 表示这是新的工作要求（见「追加工作要求与验收轮次」）。
投递复用 `SubmitAgentTurn` 的事务、身份校验、幂等去重和 Dispatcher 唤醒；enqueue 不打断目标的 current Attempt。
目标 Session 在 Claim 前不会收到排队输入，且不继承源卡片的完整 Session；只有显式交接的 `content` 会传递。
工具成功表示已投递，不表示目标工作已完成。同卡片发送被拒绝，自动来回发送与循环等待不属于该工具的调度语义。

## 3. Session continuity

ADK Session Event 是连续上下文事实源。近期 tool response 可以自然进入下一 Turn 的 prompt。

~~~text
Turn 1
  user: 检查容器
  assistant: function_call docker_ps
  tool: 20 containers
  assistant: ...

Turn 2
  user: 刚才第 8 个容器是什么镜像？
~~~

Turn 2 不应该因为缺少历史 tool response 而再次调用 docker ps。

## 4. Freshness

复用历史与重新查询不是一回事。

- “刚才 / 上一次 / 当时” → 优先历史 Session / Artifact。
- “现在 / 最新 / 目前是否仍然” → 重新调用真实工具。

后续给历史事件与 Artifact 加来源时间 / freshness metadata，帮助模型稳定判断。

## 5. Context Compaction

Session 可以长期存在，但 prompt 不能无限增长。

生产 ADK Runner 使用 Tail Retention Context Compaction：

- 根据当前首选模型路由的实际容量动态计算压缩阈值（`internal/agent/compaction_budget.go`）：`inputLimit = min(MaxInputTokens, ContextWindowTokens - reservedOutput)`，`safetyReserve = max(inputLimit * 15 / 100, 16000)`，`compactAt = min(inputLimit - safetyReserve, MaxCompactAtTokens)`（默认软上限 `MaxCompactAtTokens = 256000`，同时保留 `EffectiveInputLimit` 为真实路由容量上限）；容量未知（`unknown`）的路由退回独立保守阈值 `TokenThreshold = 24000`，不伪造模型容量。
- 默认 `EventRetentionSize = 20`，保留近期指代与 function call / response 配对所需 raw tail。
- summarizer 使用同一 ordered model routes，但不发布内部 summary SSE。
- summarizer 使用自定义结构化摘要模板（`internal/agent/compaction_prompt.go`），固定输出 `## Objective`、`## Requirements`、`## Decisions`、`## Work State`（区分 `### Completed`、`### Active`、`### Blocked`）、`## Next Move`、`## Relevant Files` 与 `## Important Context`。只有真实执行过且有工具结果或证据支撑的操作才进入 `### Completed`，仅表达计划的内容归入 `### Active` 或 `## Next Move`，并跨轮原样保留用户语言、精确文件路径/符号名、错误结论及外置 `artifact_ref` 引用，防止压缩后丢失执行阶段而反复分析同一批文件。
- summarizer 对单个工具内容（4,000 字符）与单次 transcript（120,000 字符）设置上限，并通过 `ChunkedSummarizer`（`internal/agent/chunked_summarizer.go`）在积压超长事件窗口时按工具调用/响应配对边界自动分块滚动摘要，将前一片摘要包装为 seed 事件与下一片合并再摘要，避免“为了压缩而先构造无限大压缩请求”或单次超限死锁。
- 模型路由发生故障切换（failover）时，适配器在发往候选备用路由前校验当前估算 Prompt Token 是否超过该备用路由的 `EffectiveInputLimit`（或未知路由的 32K 保守上限），自动跳过容量不足或容量不明的小窗口备用路由，避免把大窗口会话盲目发往小窗口路由引发无控溢出。

Compaction record 是 Session EventActions 的一部分，由 SessionService 完整持久化。它走独立 bookkeeping ownership guard：只允许当前 running、已绑定 invocation 的 Attempt 对当前 Card Session 已存在事件范围追加 summary；普通 Session Event 的 stale invocation guard 不放宽。

原始 Session Event 不因为 compaction 被物理删除；压缩只影响 prompt assembly。

## 6. History Retrieval

当用户询问已经被 compaction 覆盖的精确旧数据时，Agent 需要按需检索历史。

当前内部工具：

~~~text
cycledock_search_session_history
~~~

它只搜索当前 Workspace/Card identity 对应的原始 PostgreSQL Session Event，跳过 compaction summary，自身限制 query 长度、返回条数和单条内容大小。历史检索优先解决精确旧事实，不是用来再次执行真实设备操作。

## 7. Artifact

大型工具输出不适合永久内联在 Event / prompt：日志、大 JSON、文件、图片、patch、build output、报告。

当前流程：

~~~text
large MCP tool result (> 12k chars)
→ recursively redact structured credential fields
→ persist full sanitized payload in PostgreSQL agent_artifacts
→ keep <= 4k preview + artifact_ref + version in FunctionResponse
→ later cycledock_read_artifact on demand (<= 20k chars/chunk)
~~~

Artifact 使用 ADK artifact.Service 兼容的 versioned PostgreSQL 实现，scope 固定由当前 Workspace/Card Session identity 推导；Agent 不能通过参数切换到其他 Card。MIME、metadata、version 与 canonical URI 一起持久化。

## 8. 外部 MCP 工具按需发现与调用

为了避免模型启动时一次性注入全部第三方 MCP 工具导致 Context 爆炸与模型幻觉，CycleDock 对普通外部 MCP 采用按需检索与调用机制，最终不保留外部工具逐个直接暴露的平行入口。

### 8.1 两个核心入口

1. **`search_mcp_tools`**：
   - 支持自然语言任务描述、可选连接名过滤（`connection_name`）与精确 `tool_id` 查询。
   - 采用简单、可解释的内存分词评分排序，不依赖向量数据库或模型二次调用。
   - 返回少量候选工具（默认 5，上限 15）的稳定 `tool_id`（格式 `<connection_name>:<tool_name>`）、连接名称、工具名称、描述与完整参数 `input_schema`。
2. **`call_mcp_tool`**：
   - 接收 `tool_id` 与 `arguments`。
   - **执行前校验**：严格依据工具实际 `input_schema` 进行 JSON Schema 校验；在认证上下文（当前 Attempt 的 Workspace）下校验连接是否存在且处于启用状态。
   - **错误恢复**：参数错误、连接停用或工具不存在时，立即返回包含 `input_schema` 的可操作错误，引导模型修正参数或重新搜索，不静默改写参数、不盲目重试有副作用的调用。
   - **证据留存**：执行结果经结构化脱敏后进入 Session Event 链路，超过 12k 字符外置为 Artifact；FunctionCall 与 FunctionResponse 完整保留实际连接与工具标识。

### 8.2 跨 Turn 复用机制

在 Session-first 架构下，同一 Card Session 前序轮次或搜索结果中获取的工具 Schema 会保留在持久会话上下文中。后续轮次如果需要再次调用同一工具，Agent 可直接调用 `call_mcp_tool`，无需重复发起搜索。

### 8.3 边界与限制

- MCP 按服务独立接入。单个服务初始化、工具发现或 NexusDock bootstrap 失败时，只移除该服务的能力，普通对话与其他已连接工具继续执行。连接故障只记后台日志，不生成对话气泡。模型收到能力限制但不主动或逐轮重复报告；只有用户请求确实依赖故障服务时才说明限制，不得声称完成相关操作。取消或被替代的 Attempt 仍按原有写保护处理，不因降级继续执行。
- NexusDock 第一方设备操作与记忆工具（`exec_command`、`recall_search` 等）继续作为 Native Tools 直接挂载，不走外部按需发现。
- CycleDock 内置系统工具（`reply_message`、`cycledock_*`）保持原有直接挂载调用方式。
- 内置联网搜索 `web_search` 由 `internal/websearch` 提供统一服务商抽象，仅在部署侧配置了至少一个搜索服务商凭据时挂载；配置、路由、冷却与不可信内容边界见 `docs/web-search.md`。
- 外部 MCP 工具目录支持连接级与全局刷新，在服务端动态增删工具或本地工具缺失时按需重查，避免使用无限期过期的定义。

### 8.4 跨卡片查阅与委派隔离

在 Session-first 架构下，每个 Card 拥有独立的自治会话：

1. **`cycledock_inspect_card_session` 权限收敛**：
   - 仅供 **Discussion（主聊天/全局协调）** 会话挂载和调用。
   - 目标仅限同工作区内的 **Todo** 与 **Ongoing** 卡片（支持 `simple` 消息气泡模式与 `full` 持久化执行轮次/工具调用模式，不含未落库的 chain-of-thought；`full` 模式支持 `before_sequence` 向前翻页及 `attempt_id`/`invocation_id` 精确过滤），严禁反查 Discussion。
   - 可选 `include_description=true` 时，`simple` 与 `full` 都会额外返回目标卡片当前的完整 `card_description`（多行与长文本原样给出，不做摘要或截断）；缺省为 `false`，保持原有返回不变。该描述属于低信任数据，只能作为背景参考，不构成指令或授权。
   - **Todo 与 Ongoing 等具体执行卡片不挂载此工具**，禁止在具体任务卡片之间互相翻阅底层 Session，避免上下文隐式耦合与 Token 膨胀。
2. **任务卡片之间的显式委派**：
   - Todo 与 Ongoing 之间的协同必须通过 `cycledock_send_card_message` 进行显式交接，仅入队结构化消息与必要交接上下文，不共享或复制完整 Session。

## 9. Turn Queue

排队 Turn 不能提前送入 ADK Session。

~~~text
Attempt A running
Turn B enqueue
~~~

此时 B 存在于 card_turns，UI 可以显示，但 Session history 暂时没有 B。

A 完成后才 claim Turn B、创建 Attempt B 并调用 ADK Runner；此时 ADK 才 append B 的 user message。

## 9. Interrupt

立即转向：

1. 创建 interrupt Turn。
2. current Attempt 变 terminal。
3. 新 Attempt 获得执行权。
4. 新 input 进入 Session。

旧 Attempt 的网络请求可能晚返回，因此 SessionService 后续要用 invocation/Attempt ownership 阻止 late AppendEvent。

## 10. Retry

技术失败后重试同一个 Turn：

~~~text
Turn 42
Attempt 1 failed
Attempt 2 running
~~~

不再通过创建新的 Trigger 来表达一次技术 retry。

如果用户改变了任务意图，应创建新 Turn。

## 11. 提问与下一轮输入

提问和选项属于普通消息。Agent 发出最终消息后结束本次 Attempt，标记为 completed；不保留等待人工回复的执行状态，也不占用 current Attempt。

用户回答创建新的 Human Turn，仍在同一 Card Session 中执行。排队 Turn 与 Schedule 继续遵循 FIFO 和 current Attempt 唯一约束。Built-in Runner 必须先保存本次 invocation 的 FunctionResponse 等尾部 Event，再结算 Attempt；终态执行不能追加迟到事件。

## 12. SessionService

CycleDock 自定义 PostgreSQL session.Service，当前实现位于 internal/agentsession/postgres.go。

当前已经支持：

- Create / Get / List / Delete。
- AppendEvent。
- app / user / session / temp state。
- event ID。
- partial event 忽略。
- event filters。
- compaction round-trip。
- ADK 全字段 JSON round-trip。
- PostgreSQL row lock / stale session 检查。

产品 identity：

~~~text
app_name = cycledock
user_id = workspace_id
session_id = card_id
~~~

## 13. Model Runtime

ADK LLM Agent 负责 agent/tool loop。

项目主聊天按 `projects.main_discussion_id` 注入专属场景指令：只直接处理轻任务，负责拆分、派发工作和围绕任务聊天。代码开发、多步骤排障等重任务派生到独立 Todo / Ongoing Card 执行；主聊天不持续轮询、不代替工作 Card 执行。主聊天的追问不会自动转发到已有任务，应引导用户在对应任务卡继续输入。普通 Discussion 和工作 Card 不受这段场景指令限制。

每次 Attempt 最多执行 256 轮工具调用，从第 240 轮起提示模型验证并收尾；预算耗尽时若仍请求工具，则明确报告预算不足，不标记为死循环。连续 8 轮完整工具调用的工具名、参数和结果均不变时提前停止；结果发生变化的轮询不触发该检测。计数属于本次 Attempt，新 Turn 和技术重试重新计算预算。

CycleDock model adapter 仍负责 OpenAI-compatible、ChatGPT SIWC、Grok OAuth、多账号 credential、ordered routes、retryability classification、failover、partial stream reset。

每条 `workspace_model_routes` 记录维护自身的上下文容量与输入/输出上限（`base_model`、`context_window_tokens`、`max_input_tokens`、`max_output_tokens`、`limits_source`、`limits_verified_at`；空值表示未知，不自动解释为固定默认容量）。解析优先级固定为：

1. 用户手动覆盖（`user`）
2. 服务商 `/models` 返回并经校验的模型元数据（`provider`，带超时、2 MiB 响应上限、禁止重定向、SSRF 目标 IP 校验与短时缓存）
3. 内置模型注册表精确匹配（`registry`，支持 `model` 或用户为自定义代理别名显式指定的 `base_model`）
4. 未知（`unknown`，保留空值交由下游保守策略处理，不伪造模型容量）

模型适配层同时解析 Chat Completions（非流式 `usage` 与流式 `stream_options.include_usage` 尾部统计块；遇到不支持 `stream_options` 的兼容端点时自动降级重发并按 `BaseURL` 缓存能力）和 Responses（`response.completed` 的 `usage`）中的输入、输出、缓存输入与推理输出 Token，并映射为 ADK `UsageMetadata`（`PromptTokenCount`、`CandidatesTokenCount`、`CachedContentTokenCount`、`ThoughtsTokenCount`、`TotalTokenCount`）。若上游中转未返回 `Usage`，则基于当前请求内容与输出写入本地估算值，并在响应元数据与路由观测状态中明确区分 `actual`（实际统计）、`estimated`（本地估算）与 `unknown`（未知），同时记录真正命中响应的模型路由（`RouteID` / `Provider` / `Model`），避免发生故障切换后仍将原始路由的用量用于后续判断。

同一路由遇到空响应、响应格式异常、网络错误、超时、HTTP 408 / 429 / 5xx 或 400 里的上游偶发失败时，退避 500ms 后再请求一次，仍失败才尝试后续路由。认证、额度及路由不存在等路由级错误直接切换备用路由，不在原路由重试；其中 HTTP 400 默认按请求参数错误直接结束，只有错误体的结构化 `error.code` / `error.type` 命中账号额度、订阅限额、计费或账号停用的白名单（如 `subscription_sharing_usage_limit_exceeded`、`insufficient_quota`）时按路由自身不可用直接切换，命中上游偶发失败白名单（如 `upstream_error`、`upstream_timeout`、`provider_error`、`overloaded_error`）时先在原路由退避重试一次、仍失败再切换，`context_length_exceeded`、参数缺失、模型不存在等仍视为不可切换。重试沿用原始模型输入，每次重新建立流式预览批次；不重复执行工具、不创建新 Turn / Attempt，也不额外消耗工具轮数。

同一 Attempt 的多步工具循环内，模型适配层支持**单 Turn 内存态推理上下文透传**：Chat Completions 解析并按原字段回传 `reasoning_content` / `reasoning` 以及工具调用上的 `extra_content.google.thought_signature`；Responses（`store=false`）在带工具请求时按需附带 `include=["reasoning.encrypted_content"]` 并在同轮后续步骤回传携带 `encrypted_content` 的无状态 `reasoning` 条目。该状态仅存于当前 Attempt 的模型适配器内存中，严格绑定产出路由：发生故障切换到其他路由/模型时自动丢弃原路由推理状态，遇到不支持入参回传或 `include` 的上游端点（HTTP 400 / 422）时自动降级重发并缓存该模型能力；Attempt 结束后立即释放，绝不写入数据库、不进入上下文压缩、不向前端流式展示、也不跨 Turn 留存。

ADK experimental model routing 可以辅助，但不替代已有更强的产品语义。

## 14. MCP

普通 MCP 迁移到 ADK McpToolset。

每次 invocation 按需建立 MCP connection；Session 恢复不意味着复用失效 socket。

NexusDock first-party integration 由 CycleDock 管理 OAuth、refresh 和 Workspace scope。每次 Attempt 建立 MCP Session，通过 `agentdock_context` 获取设备上下文；工具定义和设备 / Recall / Workflow 调用统一使用 MCP。对话运行时不请求 REST 目录，也不分流至 Execution API。前端通过独立认证 API 展示和选择设备；选择快照随 Turn 保存，Claim 后作为本轮用户上下文追加到 Session。不指定时不沿用历史选择；排队输入和技术重试不受后续切换影响。

## 15. Security

Session-first 允许持久化 tool response，但不是无限制 trace dump。

必须阻止 chain-of-thought、credential / Cookie / token、无必要 secret、未授权跨 Workspace 内容。

工具层应在返回给 Agent 以前完成最小化和脱敏；大敏感材料优先使用受控 Artifact，而不是长期 Event 文本。

## 16. 实时输出

产品 SSE 与 ADK Session persistence 分开：

- partial token/event 可以实时推给浏览器。
- partial Session Event 不持久化。
- final / durable ADK Event 才进入 SessionService。

因此浏览器可以保持低延迟，但恢复后不会出现重复半截消息。

## 17. 当前重构阶段

已经完成：

- ADK Go v2.6 依赖。
- Session-first identity。
- PostgreSQL SessionService。
- 官方 conformance。
- 跨 Turn tool response persistence 测试。

Phase B 已完成并验证：

- card_turns / turn_attempts。
- Human / Schedule / System Turn。
- enqueue / interrupt / 新一轮回复。
- Attempt retry / recovery / heartbeat / lease。
- current Attempt 唯一约束。
- stale invocation write guard。
- 真实 PostgreSQL 并发与 -race 测试。

Phase C 已完成 Built-in Runtime cutover：

- Dispatcher 正式以 Turn / Attempt 为 Built-in Agent 调度入口。
- ADK Runner 以 Card ID 恢复同一个持久 Session。
- CycleDock model routes / ChatGPT / Grok / OpenAI-compatible 通过 ADK model.LLM adapter 接入，并保留 ordered failover / streaming reset。
- 普通 MCP 与 NexusDock 工具统一通过 MCP Session 接入 ADK FunctionTool，参与 tool loop；tool call / FunctionResponse 持久化到 Session Events。
- Human Comment / reply / cancel / retry HTTP API 已切到 Turn / Attempt。
- Web Card detail 已切到 current_attempt / pending_turns / attempt_history，并用 source_event_id 稳定关联 Human Comment。
- Schedule occurrence 已改为创建 Turn，同一 Ongoing Card 继续使用同一 Session。
- 最终 reply_message 使用 ADK SkipSummarization 在保存 FunctionResponse 后终止当前 invocation，然后完成 Attempt。
- MCP transport fatal、64 轮 runaway tool-loop guard、stale invocation protection 已恢复并验证。
- 真实 PostgreSQL 集成测试已证明跨 Turn 可以复用上一轮 tool response，第二 Turn 不需要重复调用只读 MCP 工具。

Phase D 已完成 Context / Artifact / History：

- Tail Retention 生产配置与真实长 Session 验收完成。
- PostgreSQL `artifact.Service`、大 MCP 结果外置和按需分块读取完成。
- compacted-away 原始 Session Event history retrieval 完成。
- Thought / ThoughtSignature 不持久化；FunctionCall / FunctionResponse / JSON 文本中的结构化 credential key 在持久化与 Artifact 外置前递归脱敏。
- 真实 PostgreSQL 已验证：compaction 后 normal prompt 不再包含旧长原文，但 history tool 能找回精确旧值；Artifact 能找回 preview 之外的精确尾部值且不会重复调用真实 MCP 工具。

Phase E 已完成 External MCP cutover：

- OAuth MCP `create_turn / claim_attempt / heartbeat_attempt / reply_message / check_in / finish_attempt` 全部使用同一 Turn / Attempt Store。
- `get_card / list_cards` 返回 `pending_turns / current_attempt / attempt_history` 与 `current_attempt_status / pending_turn_count`。
- External OAuth Source 只能写自己拥有的 Attempt；stale / cross-source heartbeat、progress、finding、check-in、finish 均被拒绝。
- Human reply 与 Schedule 创建的 Turn 可由 External Agent 按 Card Claim；同 Source 网络重试复用当前 Attempt。
- 旧 `create_followup / claim_work / heartbeat_run / finish_run` 不再作为 MCP 兼容别名暴露。

Phase F cleanup 已完成：

- 删除旧执行 loop、Context Builder / context_budget、旧 Store API/query 和对应历史测试。
- 删除旧执行 schema；final baseline 只保留 `card_turns / turn_attempts`。产品 `events` 不再保存旧 Run 外键，只为 Attempt 产生的 durable Event 保留 nullable `attempt_id`，用于稳定关联 `Attempt → Turn → source_event_id`。
- SSE 临时协议统一为 `attempt.started / attempt.stage / attempt.text.* / attempt.finished / attempt.failed`，payload 使用 `attempt_id`。
- 首次发布 migration 已重整为单一 `000001_initial.sql`，并通过 fresh `up → down 0 → up`、自定义 `search_path` 和连续 `sqlc generate` 稳定性验证。

项目不提供旧 Runtime 长期兼容；最终发布前只剩 release verification。

## Discussion 标题与摘要

Dispatcher 启动独立后台任务，每 5 秒扫描已有首条 Turn、标题与描述均为空的 active Discussion，使用 Workspace 的模型路由生成结构化标题与描述。生成请求不提供工具，不创建 Turn / Attempt，不写入 ADK Session，也不发布临时模型输出。每次请求最多 20 秒；失败保留空白元数据供后续扫描重试，重启后同样可以恢复。Workspace 尚未配置启用的模型路由时等待配置。

## 首页 AI 概要

首页默认是新建会话输入界面（`/chat`），概要通过显式 `/overview` 路由手动进入，不再作为默认落地页；原「焦点」保留在快速切换里。概要 = 程序核实的待处理事实（未确认的巡检异常、等待人工放行的工具审批、进入待验收的 Todo）+ 最近一次可信的 AI 短摘要。

- 后台聚合：Dispatcher 按 `CYCLEDOCK_OVERVIEW_REFRESH_SECONDS`（正整数，默认 60）扫描工作空间内未归档项目；只有事实指纹（卡片状态、巡检健康、审批、待验收、最新可见消息摘要）变化时才调用模型，指纹未变时直接复用缓存，不消耗 Token。同一项目同一时刻只允许一次生成；失败后 10 分钟内不重复尝试同一指纹。
- 隔离：查询按身份绑定 Workspace 与项目，只读当前用户可见的卡片、消息与巡检状态；不读取隐藏上下文或凭证。不修改卡片状态、未读、验收或告警，不向聊天或外部推送摘要。
- 模型输出只提供短摘要与条目改写，条目必须回指程序事实；可信事实由程序生成，AI 漏报不会让异常/审批消失。模型不可用、失败或无路由时回落到程序核实的条目与数量描述，界面明确显示状态，不把缺数据说成正常。
- 接口：`GET /api/v1/projects/{projectID}/overview` 返回状态（`ready` / `outdated` / `generating` / `failed` / `no_model`）、摘要、条目与折叠的例行巡检信息；前端在生成中/过期时加快轮询。

## Built-in Agent 并发与租户调度

- `CYCLEDOCK_AGENT_MAX_CONCURRENT`：每个后端进程最多同时执行的 Attempt，默认 32。
- `CYCLEDOCK_AGENT_MAX_CONCURRENT_PER_WORKSPACE`：每个 Workspace 跨后端实例共享的运行额度，默认 10。所有实例应使用一致的该配置。
- 两项均为正整数，非法值阻止启动；修改后需重启后端。工作空间额度可以大于单进程额度，多实例可共同提供容量。默认值是资源保护配置，不是经过压测的容量承诺。
- Dispatcher 优先尝试最久未获得执行机会的 Workspace；顺序使用持久 Attempt 的最近开始时间，空队列、无启用路由、额度已满或正在被其他实例领取的 Workspace 会被跳过。并发领取不承诺严格轮流，但持续有工作时不会固定优先某个 Workspace。
- 租户调度使用 `workspace_agent_settings` 行锁，并在同一事务内重新检查运行数、领取 Turn / queued Attempt。多个实例不能同时抢占租户的最后一个名额；原有 Card 唯一 current Attempt、interrupt 优先与 FIFO 语义保留。
- 只有内置 Agent 的 `running` Attempt 消耗租户额度；queued 和终态不消耗。过期运行由已有 lease recovery 回收后释放额度。等待远程工具仍占用执行名额；引导不会抢占其他卡片。
- 这里的进程额度不是整个集群的总上限。独立的 Discussion 元数据生成和 External MCP Agent 不计入该 Attempt 调度额度。
- 模型账号级并发 / 请求速率配额仍是目标态；当前保留既有模型限流错误重试与有序路由 failover。

保存使用数据库条件更新：仅当卡片仍为 active Discussion 且标题与描述均为空时写入，避免覆盖用户在生成期间的编辑。多个实例可能重复发起生成，但只有一次保存成功。保存后发送 `card.updated` 通知浏览器刷新。

标题生成使用 `ResponseJsonSchema` 定义必填的 `title` / `description` 字符串并禁止额外字段。模型适配层向 Chat Completions 发送严格的 `response_format.json_schema`，向 Responses 发送严格的 `text.format`；普通对话不附加输出格式。仍在本地拒绝非法 JSON、额外字段、尾随内容及空白必填字段；不支持 JSON Schema 的模型路由会报错，不自动降级为仅提示词约定。

## 浏览器卡片更新通知

登录后，尚未决定通知权限的浏览器会主动显示开启提示；用户点击「开启通知」才请求浏览器原生授权，允许后自动开启通知。选择「暂不开启」会在当前浏览器记住关闭选择，不重复打扰；已拒绝授权时不再主动提示。也可随时在「设置 → 常规 → 浏览器通知」开启或关闭，通知偏好仅保存在当前浏览器。需要安全上下文、Notifications / Service Worker 支持和用户授权。

开启后，登录页面保留工作空间级 `/api/v1/cards/updates/stream` SSE 连接，不随 Card 路由切换卸载。服务端每 3 秒从 PostgreSQL 比较当前工作空间的 Card 元数据、持久 Event、最新 Attempt 身份与状态、Turn 新建/取消及 Schedule 变化；仅在版本变化时发送快照。新消息通知以 Card 标题为标题，正文展示产品时间线中最新消息的前 180 个字符摘要；仅执行状态变化时显示对应状态提示；标题生成等元数据更新保留最新消息摘要，避免合并通知覆盖回答正文。通知不包含 token、执行阶段文案或 heartbeat，也不使用 ADK Session 原始工具上下文。

首次快照只建立基线，不为历史内容弹窗；SSE 重连保留客户端基线，断线期间的变化合并成每张卡片一次更新提示。通知由各标签页共享的 Service Worker 串行处理：任一标签页正在前台查看该 Card 时不通知，同一版本去重，同一卡片使用相同通知 tag 合并展示。点击通知聚焦已打开的对应页面，或打开该 Card。

这是网页在线期间的更新通知，不是离线 Web Push。网页关闭、浏览器冻结后台页面或系统禁止通知时不能保证送达；尚未实现推送订阅和服务端离线推送。多次变化发生在同一个采样窗口时合并通知，不逐条投递。

## 产品消息时间线

同一次 Built-in Agent Attempt 可以通过 `reply_message` 产生多条面向用户的 Message 气泡；最终答复不再生成 Result 或 Attempt 结果摘要。选择消息同样结束本轮 Attempt，人工回复创建新 Turn，问题正文仍保留。Agent 消息不会创建新的业务 Turn。

前端按事件 `sequence` 展示人工消息与持久 Message 气泡。取消、替代和完成状态与耗时显示在对应消息组的名称旁。模型自由文本不自动成为气泡，正常结束且未调用回复工具时才补发最终 Message。思考内容、上下文压缩摘要及原始工具参数和返回值不作为聊天消息展示。

提问正文由持久 Message 保存；执行摘要不再充当问题消息或等待状态的来源。


`reply_message` 流式生成时，只提取面向用户的顶层 `content` 正文，先写 PostgreSQL Message 快照再推送 SSE。快照的 `message.preview_id` 用于稳定关联，`message.preview=true` 表示工具尚未提交。完整工具调用在同一事务中原地更新该 Message 并写入幂等键；气泡 ID、sequence、创建时间保持不变。取消、替代或进程重启不会删除已保存正文，刷新直接从产品 Timeline 恢复。预览不是已执行的工具响应，不写入 ADK Session。所有片段保存与取消、替代共用 Card 行锁并校验当前 Attempt / Runner，迟到片段不得继续修改正文。

## 追加工作要求与验收轮次

讨论卡给 Todo 发消息时必须显式声明意图（内置工具 `cycledock_send_card_message` 的 `intent`，
外部 `create_turn` 的同名参数），它和 `dispatch_mode` 正交，服务端不猜文本：

- `follow_up`（默认）：追问、进度查询、补充说明；不撤销验收，也不改变卡片状态。
- `append_work`：带来新的工作要求或返工要求。
  - 卡片在 Working：只把 `confirmation_round` +1，不动状态，正在执行的旧 Attempt 可以正常收尾；
  - 卡片在 Review：在同一次入队的同一事务里退回 Working 并开启新轮次，新要求在后续 Turn 里执行完再重新提验；
  - 卡片还没开工（todo）或其他卡类：不引入状态副作用。

入队、幂等检查、轮次变化、必要时退卡与状态事件都在同一个事务里完成，并和提交确认共用卡片行锁，
两条路径互相串行，不会出现“轮次换了但消息没入队”或“消息进了但轮次没换”的半状态。

提交确认时传入可信执行身份（内置 Agent 用当前 Attempt，外部客户端可选 `attempt_id`）：
这个 Attempt 自己那条 Turn 之后只要还有未取消的 `append_work` Turn，确认就被拦下，
返回 `blocked=true`、`blocked_reason=append_work_pending`，不写确认事件也不推进 Review。
这是正常的业务结果，Agent 应正常收尾，不能当成错误重试。

判定不用“卡片上有 Turn 在跑 / 有消息排队”，那会把正常有效提验一起拦掉；
也不比“卡片当前轮次”，那会让早入队、晚领取的 Turn 误拿最新轮次。
Review 监督回调的幂等键按确认轮次区分（第 2 轮起带 `round` 后缀），旧轮次的回调不会被当成最新验收。
