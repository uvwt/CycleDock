# 数据模型

本文描述 Session-first 目标模型。首次公开发布前不兼容旧 CycleDock DEV 数据，最终会重整 000001_initial.sql。当前开发分支允许用后续 migration 验证新模型，再在 cutover 后收拢。

## 1. 总体关系

~~~text
workspaces
  ├── workspace_memberships
  ├── sources
  └── projects
       └── cards
            ├── card_turns
            │    └── turn_attempts
            ├── card_schedules
            ├── card_activity
            └── agent session
                 ├── agent_session_events
                 └── artifacts
~~~

ADK Session 的产品身份不是额外领域实体：

~~~text
app_name   = cycledock
user_id    = workspace_id
session_id = card_id
~~~

## 2. workspaces / projects / cards

Workspace / Project 语义保持不变。

Card 仍保存三类业务状态：

- discussion: active / archived
- todo: todo / working / review / done
- ongoing: active / paused / archived

Card 是长期工作对象；Attempt status 不写入 Card。

Todo 的 `confirmation_round` 在每次真正进入 Working 时递增；Working → Working 不开启新轮次。
追加工作要求（`message_intent=append_work`）是唯一的例外：它即使在 Working 中也开启新轮次，
让上一轮已记录的确认不再计入阈值；普通追问（`follow_up`）不换轮次、不撤销验收。
`confirm` Event 保存确认所属的 `confirmation_round`，数据库按 Workspace / Card / Source / 轮次约束唯一。
确认阈值只统计 Card 当前轮次；退回 Working 后历史确认保留，但不参与新一轮计票。
旧幂等键重放仅返回原确认，不为新轮次追加确认；新一轮核实须使用新的幂等键。
提交确认时还要校验执行轮次：Attempt 自己那条 Turn 之后若存在未取消的 `append_work` Turn，
确认被拦下（`blocked=append_work_pending`），不写 `confirm` Event，也不推进 Review。

Discussion 派生 Todo / Ongoing 时新 Card 保存 source_discussion_id，并通过显式 Handoff Package 传递必要上下文。

### Card 已读游标

讨论未读状态不从 `cards.updated_at` 推导。Human Web 为每个
`(workspace_id, source_id, card_id)` 保存一个 `card_read_cursors`
记录，其中 `last_read_message_sequence` 指向该 Human Source 已看过的
最新用户可见消息。

- 用户可见消息只认产品 Timeline 中的 `comment / message` Event。
- `latest_message_sequence` 是 Card 当前最新可见消息序号；标题、置顶、
  Card 状态、Schedule、heartbeat 等元数据变化不会推进它。
- `unread` 只在“其他 Source 的最新可见消息 sequence 大于当前 Human
  Source 的 read cursor”时成立，因此用户自己刚发送的消息不会制造蓝点。
- 打开 Card 时服务端把 read cursor 单调推进到当前最新可见消息；
  `GREATEST` 保证并发/重试不会把游标倒退。
- 首次引入服务端游标时，迁移会把已有历史可见消息写成已读基线，避免升级后
  所有旧讨论一次性显示未读。

## 3. card_turns

目标字段：

~~~text
id uuid
sequence bigint identity
workspace_id uuid
card_id uuid
source human | schedule | system
created_by_source_id nullable
content text
dispatch_mode enqueue | interrupt
message_intent follow_up | append_work
schedule_id nullable
scheduled_for nullable
idempotency_key nullable
request_hash nullable
cancelled_at nullable
created_at
~~~

约束：

- Turn 是不可变输入方向。
- Human Turn 由消息产生。
- Schedule occurrence 唯一。
- enqueue Turn 可以 pending。
- pending Turn 不提前进入 ADK Session。
- 技术 retry / recovery 不创建新 Turn；它们在 turn_attempts 中形成同一 Turn 的后继 Attempt。

人工 Turn 可保存 `device_node_id` / `device_name`，表示用户发送该输入时选定的外部设备偏好；空字符串表示未指定。该字段不授予设备权限，不影响 Workspace scope，技术重试复用原 Turn 的值。人工 Comment 正文保持原样，设备提示在实际 Claim 后才进入 ADK 用户上下文。

## 4. turn_attempts

目标字段：

~~~text
id uuid
workspace_id uuid
card_id uuid
turn_id uuid
attempt_number integer
reason initial | retry | recovery
retry_of_attempt_id uuid nullable
invocation_id text nullable
runner_source_id uuid
model_route_id nullable
status queued | running |
       completed | failed | superseded | expired | cancelled
current_stage text
error_summary text
started_at nullable
heartbeat_at nullable
lease_expires_at nullable
finished_at nullable
created_at
updated_at
~~~

一个 Turn 可以有多个 Attempt；技术 retry 创建新 Attempt。

一个 Card 同时最多一个 queued / running Attempt。

invocation_id 必须能用于 Session Event stale-write 校验。

## 5. agent_sessions

ADK session.Service 的持久化对象：

~~~text
app_name text
user_id text
id text
state jsonb
created_at
updated_at

PRIMARY KEY(app_name, user_id, id)
~~~

CycleDock 正常业务中 app_name=cycledock、user_id=Workspace UUID string、id=Card UUID string。

Session state 只保存可序列化、确实属于 Agent runtime 的动态数据。业务状态仍在 Card / Turn / Attempt 表中。

## 6. agent_session_events

当前基础字段：

~~~text
sequence bigint identity
app_name text
user_id text
session_id text
id text
invocation_id text
occurred_at timestamptz
event jsonb
~~~

event 保存 ADK Session Event 的可恢复表示，包括 LLM content、function call、function response、EventActions、state delta、artifact delta、compaction metadata、branch / isolation scope 与 long-running tool metadata。

约束：

- partial streaming chunk 不持久化。
- temp state delta 不持久化。
- Event 缺少 ID 时 storage 必须分配。
- compaction record 必须完整 round-trip。
- 不保存 chain-of-thought / secret。
- terminal / stale Attempt 的迟到 Event 后续必须在写入层拒绝。

当前实现已满足 ADK session.Service conformance，并已接入 Attempt / invocation ownership guard；running Attempt 首个 Event 绑定 invocation_id，Runner 在结算前保存同 invocation 尾部 Event，terminal / superseded Attempt 的迟到写入会被拒绝。

## 7. scoped ADK state

为满足 ADK state scope：

~~~text
agent_app_state
agent_user_state
agent_sessions.state
~~~

前缀语义：

- app: app scope。
- user: Workspace scope，因为 ADK user_id = workspace_id。
- 无前缀：Card Session scope。
- temp: 单 invocation 临时状态，不持久化。

## 8. agent_artifacts

Phase D 已接入 ADK `artifact.Service` 的 PostgreSQL 实现。`agent_artifacts` 以 `(app_name, user_id, session_id, file_name, version)` 为主键，并保存 `genai.Part` JSON、MIME、metadata 与创建时间；外键绑定 `agent_sessions`，因此 Artifact scope 与 Card Session 一致。

自动版本分配使用 PostgreSQL advisory transaction lock，保证同一 logical file 的并发保存得到唯一递增版本。

当前大型 MCP 结果阈值为 12k 字符：完整脱敏 payload 存 Artifact，Session Event 只保留最多约 4k preview、artifact ref/version/length。Artifact reader 的 Workspace/Card identity 从当前 Session 推导，调用方不能传入其他租户 identity。

## 9. card_activity

产品 Timeline 与 ADK Session Event 分开。

card_activity 只记录 Human 可理解的业务事实，例如 card status change、review、schedule change、archive/reopen、handoff created。

它不复制完整 model/tool trace。

## 10. schedules

Ongoing Schedule 继续属于 Card。

~~~text
Schedule occurrence
→ card_turns(source=schedule)
→ Dispatcher
→ Attempt
→ same Card Session
~~~

Scheduler 不直接调用 Agent。

## 11. credentials / model routes / MCP

模型账号、Route、MCP、NexusDock OAuth 的 Workspace scope 继续独立存储。

Session event 绝不能把 access token、refresh token、Cookie、API key、bearer token 作为普通上下文持久化。

## 11.1 card_followups

子任务确认进入待验收时，系统自动在主聊天上登记一条后续跟进事项，防止主聊天核对完却忘了安排合入等后续动作。它是内部记录，不出现在用户可见的待办清单里，也不改变卡片状态。

- `source_card_id` 指向产生回调的子任务卡，`card_id` 是承接跟进的主聊天。
- `status`：`open` 待处理、`waiting` 已登记事件等待、`awaiting_user` 等待用户决定、`settled` 已核实完结、`superseded` 被新一轮替代。
- `review_idempotency_key` 记录是哪一次确认触发的。同一张卡返工后再次进入待验收会插入新行，旧行标记 `superseded`，旧的完成不能抵消新一轮。
- `watcher_id` 关联 `card_watchers`：模型用 `cycledock_watch_event` 等待外部结果时，跟进事项挂到这个 watcher 上，事件到达或超时都会把主聊天叫回来。
- `next_check_at` 是下一次核查时间。到期由维护循环入队一条主聊天轮次，幂等键按跟进 ID 与核查序号生成，重复扫描不会排出重复轮次。

并发上，同一张子任务卡同一时刻最多一条未完结记录（部分唯一索引）；登记、状态迁移与催办入队都在事务内完成，工作区之间互不可见。

## 12. 并发不变量

数据库与事务必须共同保证：

- 一个 Card 最多一个 current Attempt。
- pending Turn FIFO。
- Schedule occurrence 去重。
- interrupt 与旧 Attempt finish 并发时旧 Attempt 不能回写。
- Session AppendEvent 按 Session 串行化。
- stale invocation 不得写 Session。
- Workspace / Card tenant scope 不可跨越。

## 13. 当前迁移状态

首次发布 baseline 已完成重整：数据库只保留当前 Session-first 模型，正式 migration 只有 `000001_initial.sql`。

- `card_turns / turn_attempts` 是唯一执行调度模型。
- `agent_sessions / agent_session_events / agent_artifacts` 保存持久 Agent Session、原始 Event 与大结果 Artifact。
- `events` 只保存产品 Timeline 事实；旧 Run 外键已删除。Attempt 产生的 Message/Check-in 等事件使用 nullable `attempt_id` 关联当前 Attempt，UI 可由 `attempt_id → turn_attempts.turn_id → card_turns.source_event_id` 稳定组织因果轮次，同时 `sequence` 始终保留真实审计顺序。
- 不保留旧 DEV Runtime 数据迁移或兼容表。
- final baseline 已验证 fresh `up → down 0 → up`、自定义 PostgreSQL `search_path` 与稳定 `sqlc generate`。
