export type Identity = {
  human_account_id: string;
  display_name: string;
  email?: string;
  role: string;
  workspace: { id: string; name: string };
  source: { id: string; name: string; kind: string };
};
export type Workspace = {
  id: string;
  name: string;
  role: string;
  is_personal: boolean;
};
export type LoginMethods = {
  password: boolean;
  providers: { id: string; name: string; start_url: string }[];
};
export type OAuthConsentParams = {
  response_type: string;
  client_id: string;
  redirect_uri: string;
  scope: string;
  state: string;
  code_challenge: string;
  code_challenge_method: string;
  resource: string;
};
export type OAuthConsentInfo = {
  client_id: string;
  client_name: string;
  redirect_uri: string;
  scope: string;
  resource: string;
  workspace_name: string;
};
export type OAuthConsentDecisionInput = OAuthConsentParams & {
  decision: "approve" | "deny";
};
export type OAuthConsentDecisionResult = {
  redirect_to: string;
};
export type Project = {
  id: string;
  name: string;
  description: string;
  created_at: string;
  updated_at: string;
};
export type NotificationPreferences = {
  todo_completion_notifications_enabled: boolean;
};

export type CardKind = "discussion" | "todo" | "ongoing";
export type TodoState = "todo" | "working" | "review" | "done";
export type OngoingState = "active" | "paused" | "archived";
export type Card = {
  id: string;
  project_id: string;
  kind: CardKind;
  title: string;
  description: string;
  discussion_state?: "active" | "archived";
  todo_state?: TodoState;
  ongoing_state?: OngoingState;
  source_discussion_id?: string;
  health?: string;
  current_attempt_status?: string;
  /** 当前运行中 Attempt 的认领/开始时间（RFC3339 UTC）。 */
  current_attempt_started_at?: string;
  /** 当前运行中 Attempt 的认领者名称（如 Cycle Agent 或外部 OAuth 客户端名）。 */
  current_attempt_runner_name?: string;
  /** 当前运行中 Attempt 的认领者来源类型（cycle_agent | oauth_client）。 */
  current_attempt_runner_kind?: string;
  /** 当前运行/排队 Attempt 所属 Turn 的真实触发来源（human | schedule | system | trigger）。 */
  current_attempt_turn_source?: string;
  /** 当前阅读游标之后、来自人工 Turn 的最新未读 Agent 回复事件 ID。 */
  unread_human_reply_event_id?: string;
  /** 上述人工轮次未读回复的事件序号，用于定位和按上限推进已读游标。 */
  unread_human_reply_sequence?: number;
  latest_attempt_status?: string;
  latest_message_sequence?: number;
  last_read_message_sequence?: number;
  marked_unread?: boolean;
  unread?: boolean;
  /** 被安全守卫挂起、等待人工确认的工具调用数量；仅列表摘要返回。 */
  pending_tool_approval_count?: number;
  /** 卡片自身附带的图片数量（例如新建待办时附带的参考图）。 */
  attachment_count?: number;
  /** 卡片自身附带的图片元数据（创建返回或单卡详情返回）。 */
  attachments?: AttachmentMeta[];
  pinned_at?: string;
  notifications_muted?: boolean;
  /** 待办完成/待验收通知的卡片级覆盖：default 跟随工作区默认，on/off 显式覆盖。 */
  todo_notification_mode?: "default" | "on" | "off";
  builtin_agent_enabled?: boolean;
  /** Ongoing 卡已保存的巡检判定条件（自然语言一句话）；未配置为 null/缺省。 */
  checkin_disabled?: boolean;
  checkin_criteria?: string | null;
  preferred_model_route_id?: string | null;
  /** 卡片会话级思考强度覆盖；空字符串表示跟随当前路由默认。 */
  preferred_reasoning_effort?: string;
  /** 当前生效模型可选的思考档位；空/缺省表示该模型没有档位证据，输入框隐藏选择器。 */
  reasoning_levels?: string[];
  /** 若该讨论卡由某个远程通道自动创建并托管，返回关联通道信息；标题与描述只读。 */
  managed_by_remote_channel_id?: string;
  managed_by_remote_channel_name?: string;
  managed_by_remote_channel_platform?: string;
  created_at: string;
  updated_at: string;
};
export type ToolApproval = {
  id: string;
  tool_name: string;
  arguments: Record<string, unknown>;
  risk_level: "low" | "medium" | "high" | "critical" | string;
  reversible: boolean;
  reason: string;
  scope_type?: "device" | "mcp" | "tool" | string;
  scope_target?: string;
  scope_label?: string;
  allow_session_whitelist?: boolean;
  purpose?: string;
  status: "pending" | "approved" | "rejected" | "superseded";
  resolution_comment?: string;
  resolved_at?: string;
  created_at: string;
};
export type CardToolWhitelist = {
  id: string;
  scope_type: "device" | "mcp" | "tool" | string;
  scope_target: string;
  scope_label?: string;
  tool_name?: string;
  created_at: string;
};
export type AttachmentMeta = {
  id: string;
  workspace_id?: string;
  card_id?: string;
  kind?: "image" | "text" | string;
  file_name?: string;
  storage_encoding?: "identity" | "gzip" | string;
  mime_type: string;
  size_bytes: number;
  stored_size_bytes?: number;
  line_count?: number;
  width: number;
  height: number;
  url: string;
  status?: "active" | "purged" | "expired" | string;
  created_at?: string;
  expires_at?: string;
};
export type CommentQuote = {
  event_id: string;
  sender: string;
  text: string;
};
export type TimelineEvent = {
  id: string;
  sequence: number;
  attempt_id?: string;
  source_card_id?: string;
  source_card_title?: string;
  tool_approval_id?: string;
  tool_approval?: ToolApproval;
  type:
    | "comment"
    | "progress"
    | "finding"
    | "result"
    | "message"
    | "checkin"
    | "checkin_ack"
    | "confirm"
    | "reject"
    | "status_change"
    | "tool_approval";
  actor_kind: string;
  actor_name: string;
  content: string;
  message?: {
    type?: "text" | "attachment" | "choice";
    content?: string;
    url?: string;
    alt?: string;
    images?: string[];
    attachments?: AttachmentMeta[];
    quote?: CommentQuote;
    widget?: { question: string; options: { value: string; label: string }[] };
    end_turn?: boolean;
    preview_id?: string;
    preview?: boolean;
    model?: string;
  };
  checkin_status?: string;
  created_at: string;
};
export type TurnOrigin = {
  source: PendingTurn["source"];
  kind?: string;
  card_id?: string;
  card_title?: string;
  created_at: string;
  content?: string;
  filtered?: boolean;
  /** content 是按既有字段重算的可读摘要，不是触发原文本身。 */
  summary?: boolean;
};
export type Attempt = {
  origin?: TurnOrigin;
  device_node_id?: string;
  device_name?: string;
  model?: string;
  id: string;
  turn_id: string;
  source_event_id?: string;
  attempt_number: number;
  reason: "initial" | "retry" | "recovery";
  retry_of_attempt_id?: string;
  status: string;
  current_stage?: string;
  progress_summary?: string;
  error_summary?: string;
  can_retry?: boolean;
  created_at: string;
  started_at?: string;
  finished_at?: string;
};
export type PendingTurn = {
  device_node_id?: string;
  device_name?: string;
  id: string;
  sequence: number;
  source: "human" | "schedule" | "system" | "trigger";
  dispatch_mode: string;
  source_event_id?: string;
  content: string;
  created_at: string;
};
export type Schedule = {
  id: string;
  enabled: boolean;
  frequency: "daily" | "weekly" | "monthly" | "interval";
  day_of_week?: number;
  day_of_month?: number;
  interval_minutes?: number;
  hour: number;
  minute: number;
  timezone: string;
  next_trigger_at: string;
};
export type ScheduleInput = Omit<Schedule, "id" | "next_trigger_at">;
export type ProjectSchedule = Schedule & {
  card_id: string;
  card_title: string;
  ongoing_state: OngoingState;
  last_triggered_at?: string;
  last_attempt_status?: string;
  last_attempt_finished_at?: string;
};
export type ActivityAgent = {
  id: string;
  name: string;
  kind: "cycle_agent" | "oauth_client";
};
export type ProjectActivity = {
  id: string;
  card_id: string;
  card_title: string;
  card_kind: CardKind;
  activity_type: "event" | "attempt" | "turn";
  status: string;
  content: string;
  actor_name?: string;
  source_id?: string;
  source_kind?: "human" | "cycle_agent" | "oauth_client";
  occurred_at: string;
};
export type CardDeviceUsagePage = {
  items: {
    device_name: string;
    device_node_id: string;
    observed_at: string;
    status: "succeeded" | "failed";
    duration_ms: number;
    purpose?: string;
    attempt_status: string;
    error_summary?: string;
    turn_id: string;
    turn_number: number;
    attempt_number: number;
    source: "human" | "schedule" | "system" | "trigger";
    schedule_id?: string;
    scheduled_for?: string;
  }[];
  next_cursor?: string;
};

export type CardDetail = {
  card: Card;
  current_attempt: Attempt | null;
  timeline: TimelineEvent[];
  pending_turns: PendingTurn[];
  attempt_history: Attempt[];
  schedules: Schedule[];
  health: string;
  last_checkin: TimelineEvent | null;
  has_more_before?: boolean;
  oldest_sequence?: number | null;
};

export type CardTimelinePaged = {
  timeline: TimelineEvent[];
  has_more_before: boolean;
  oldest_sequence?: number | null;
  attempt_history: Attempt[];
};

/**
 * 快速切换「最近」的一行：会话 + 当前用户本人最后那条可见消息。
 * sequence/message_id 指向 Timeline 里真实存在的事件，用来定位回原对话。
 */
export type RecentChat = {
  card_id: string;
  message_id: string;
  sequence: number;
  preview: string;
  occurred_at: string;
};

export type DoneCardsPaged = {
  cards: Card[];
  total_count: number;
  has_more: boolean;
};
export type Provider = "chatgpt" | "grok" | "openai_compatible";
export type ModelLimitsSource = "user" | "provider" | "registry" | "unknown";
export type ModelLimits = {
  context_window_tokens?: number;
  max_input_tokens?: number;
  max_output_tokens?: number;
  source: ModelLimitsSource;
  verified_at?: string;
};
export type ModelCatalogItem = {
  id: string;
  name: string;
  limits?: ModelLimits;
  /** 该模型可选思考档位；缺失表示没有档位证据（未知），界面按未知处理。 */
  reasoning_levels?: string[];
  /** 档位证据来源：上游 /models 声明、后缀校验探测或用户手填。 */
  reasoning_levels_source?: "provider" | "probe" | "manual";
};
export type APICredential = {
  id: string;
  name: string;
  base_url: string;
  api_key_env: string;
  api_key_configured: boolean;
};
export type APICredentialInput = {
  name: string;
  base_url: string;
  api_key?: string;
  api_key_env?: string;
  clear_api_key?: boolean;
};
export type ModelRoute = {
  id: string;
  enabled: boolean;
  provider_type: Provider;
  credential_id: string;
  api_credential_id?: string;
  api_credential_name?: string;
  provider_base_url: string;
  model: string;
  base_model?: string;
  api_key_env?: string;
  api_key?: string;
  api_key_configured?: boolean;
  clear_api_key?: boolean;
  context_window_tokens?: number;
  max_input_tokens?: number;
  max_output_tokens?: number;
  limits_source?: ModelLimitsSource;
  limits_verified_at?: string;
  /** 思考强度档位；空字符串表示跟随模型默认，不下发任何档位。 */
  reasoning_effort?: string;
  /** 实际生效的档位（手填优先，其次自动识别）；缺失表示未知。 */
  reasoning_levels?: string[];
  reasoning_levels_source?: "provider" | "probe" | "manual";
  /**
   * 用户手填的支持档位；为空表示跟随自动识别（上游声明 → 后缀探测）。
   * 手填优先于自动结果，清空后回到自动。
   */
  reasoning_levels_manual?: string[];
  /**
   * 该路由当前是否按 CPA 的模型名括号后缀下发档位（gpt-6.3-astra(high)）。
   * 只读展示兼容字段：设置页不再提供勾选，是否沿用只看存量证据（手写后缀或已落库的
   * model_suffix 下发方式）；新路由有档位时就按标准 reasoning_effort 下发，模型 ID 不变。
   */
  reasoning_suffix_compatible?: boolean;
};
/**
 * 保存路由时的提交形态：手填档位用逗号分隔文本提交（空字符串表示清空、回到自动识别），
 * 与接口读取回来的数组形态区分开，避免把两种形状混用。
 */
export type ModelRouteInput = Omit<ModelRoute, "reasoning_levels_manual"> & {
  reasoning_levels_manual?: string;
};
export type AgentSettingsInput = Omit<
  AgentSettings,
  | "configured"
  | "source_id"
  | "api_credentials"
  | "builtin_agent_runtime_enabled"
  | "routes"
> & {
  routes?: ModelRouteInput[];
};
export type AgentStatus = {
  model_configured: boolean;
  builtin_agent_enabled?: boolean;
  builtin_agent_runtime_enabled?: boolean;
};
export type AgentSettings = {
  configured: boolean;
  builtin_agent_enabled?: boolean;
  builtin_agent_runtime_enabled?: boolean;
  routes: ModelRoute[];
  api_credentials?: APICredential[];
  system_instructions: string;
  source_id?: string;
  default_model_route_id?: string;
  discussion_model_route_id?: string;
  plan_model_route_id?: string;
};
export type ModelAuthAccount = {
  id: string;
  display_label: string;
  expires_at: string;
};
export type ModelAuth = {
  provider: "chatgpt" | "grok";
  available: boolean;
  connected: boolean;
  reason?: string;
  warning?: string;
  expires_at?: string;
  accounts: ModelAuthAccount[];
};
export type ModelAuthStart = {
  authorization_url: string;
  manual_callback?: boolean;
};
export type AuthorizedAIClient = {
  client_id: string;
  name: string;
  source_id: string;
  authorized_at: string;
};
export type GrokStart = {
  flow_id: string;
  verification_url: string;
  user_code: string;
  expires_at: string;
  interval_seconds: number;
};
export type ToolGuardMode = "block_high_risk" | "strict";
export type ToolGuardSettings = {
  mode: ToolGuardMode;
  model_route_id?: string;
  timeout_seconds: number;
  custom_rules: string;
};
export type MCPConnection = {
  id: string;
  name: string;
  url: string;
  token_configured: boolean;
  enabled: boolean;
  timeout_ms: number;
  tool_guard_enabled?: boolean;
};
export type DeviceToolGuard = {
  id?: string;
  device_node_id: string;
  device_name?: string;
  enabled: boolean;
  created_at?: string;
  updated_at?: string;
};
export type MCPInput = Omit<MCPConnection, "id" | "token_configured"> & {
  bearer_token: string;
  clear_bearer_token?: boolean;
};
export type DeviceTarget = { node_id: string; name: string };
export type NexusDevice = {
  id: string;
  name: string;
  online: boolean;
  os: string;
  arch: string;
  agent_version: string;
};
export type DevicePlugin = {
  name: string;
  version?: string;
  enabled: boolean;
  description?: string;
  skills_count?: number;
  mcp_count?: number;
  format?: string;
};
export type DeviceSkill = {
  name: string;
  description: string;
  source_type?: string;
  plugin_name?: string;
};
export type DeviceDynamicMCP = {
  name: string;
  display_name?: string;
  description?: string;
  status?: string;
  tool_count?: number;
  source_type?: string;
  plugin_name?: string;
};
export type NexusFleetDevice = {
  id: string;
  name: string;
  online: boolean;
  os?: string;
  arch?: string;
  agent_version?: string;
  capabilities?: string[];
  plugins?: DevicePlugin[];
  skills: DeviceSkill[];
  dynamic_mcp: DeviceDynamicMCP[];
  error?: string;
};
export type NexusFleetResponse = {
  available: boolean;
  connected: boolean;
  devices: NexusFleetDevice[];
};
export type NexusDevices = {
  available: boolean;
  connected: boolean;
  devices: NexusDevice[];
};
export type NexusConnection = {
  available: boolean;
  connected: boolean;
  manage_url?: string;
  connected_at?: string;
  authorized_subject?: string;
};
export type TestResult = {
  ok: boolean;
  code: string;
  message: string;
  duration_ms: number;
  tool_count?: number;
};

export type ModelCallTrace = {
  id: string;
  call_index: number;
  purpose: string;
  model_route_id?: string;
  model_id: string;
  response_model?: string;
  provider: string;
  started_at: string;
  finished_at: string;
  duration_ms: number;
  status: string;
  input_tokens: number;
  output_tokens: number;
  cached_input_tokens: number;
  reasoning_output_tokens: number;
  usage_source: string;
  error_code?: string;
  error_summary?: string;
};

export type TraceOverview = {
  origin?: TurnOrigin;
  attempt_id: string;
  turn_id: string;
  status: string;
  started_at?: string;
  finished_at?: string;
  error_summary?: string;
  model_calls: ModelCallTrace[];
  model_call_count: number;
  compaction_count: number;
  total_input_tokens: number;
  total_output_tokens: number;
};

export type TraceEvent = {
  sequence: number;
  id: string;
  invocation_id: string;
  occurred_at: string;
  event: any;
};

export type TraceEventsResponse = {
  events: TraceEvent[];
};

export type TriggerProvider = "github" | "circleci" | "generic";
export type TriggerAuthMode =
  | "github_hmac_sha256"
  | "circleci_hmac_sha256"
  | "generic_hmac_sha256"
  | "bearer";
export type TriggerRoutingMode =
  | "fixed_card"
  | "match_watchers"
  | "create_todo";
export type TriggerDeliveryStatus =
  | "triggered"
  | "filtered"
  | "ignored"
  | "cooldown"
  | "rejected";
export type TriggerDispatchMode = "enqueue" | "interrupt";

export type TriggerFilterConfig = {
  events?: string[];
  actions?: string[];
  conclusions?: string[];
  branches?: string[];
  repositories?: string[];
  json_matches?: Record<string, string>;
  match_key_path?: string;
};

export type TriggerCardRef = {
  id: string;
  project_id: string;
  kind: CardKind;
  title: string;
};

export type WorkspaceTrigger = {
  id: string;
  name: string;
  provider: TriggerProvider;
  auth_mode: TriggerAuthMode;
  signature_header: string;
  secret_hint: string;
  webhook_path: string;
  enabled: boolean;
  routing_mode: TriggerRoutingMode;
  target_project_id?: string;
  target_project_name?: string;
  target_card_id?: string;
  target_card_project_id?: string;
  target_card_kind?: CardKind;
  target_card_title?: string;
  dispatch_mode: TriggerDispatchMode;
  filter_config: TriggerFilterConfig;
  cooldown_seconds: number;
  last_triggered_at?: string;
  last_delivery_status?: TriggerDeliveryStatus;
  last_delivery_reason?: string;
  last_delivery_at?: string;
  created_at: string;
  updated_at: string;
};

export type CreateTriggerInput = {
  name: string;
  provider: TriggerProvider;
  auth_mode?: TriggerAuthMode;
  signature_header?: string;
  secret?: string;
  enabled?: boolean;
  routing_mode: TriggerRoutingMode;
  target_project_id?: string;
  target_card_id?: string;
  dispatch_mode?: TriggerDispatchMode;
  filter_config?: TriggerFilterConfig;
  cooldown_seconds?: number;
};

export type UpdateTriggerInput = {
  name?: string;
  enabled?: boolean;
  signature_header?: string;
  routing_mode?: TriggerRoutingMode;
  target_project_id?: string;
  target_card_id?: string;
  dispatch_mode?: TriggerDispatchMode;
  filter_config?: TriggerFilterConfig;
  cooldown_seconds?: number;
};

export type TriggerWithSecretResponse = {
  trigger: WorkspaceTrigger;
  secret: string;
};

export type TriggerDelivery = {
  id: string;
  trigger_id: string;
  trigger_name?: string;
  delivery_id: string;
  provider: TriggerProvider;
  event_type: string;
  event_action: string;
  signature_valid: boolean;
  status: TriggerDeliveryStatus;
  reason: string;
  match_keys: string[];
  payload_summary: string;
  triggered_turn_id?: string;
  triggered_watcher_turn_ids: string[];
  created_card_id?: string;
  linked_cards?: TriggerCardRef[];
  received_at: string;
};

export type WatcherKind = "event" | "wakeup";
export type WatcherStatus = "armed" | "triggered" | "expired" | "cancelled";

export type CardWatcher = {
  id: string;
  card_id: string;
  project_id?: string;
  project_name?: string;
  card_title?: string;
  card_kind?: CardKind;
  kind: WatcherKind;
  match_key?: string;
  note: string;
  dispatch_mode: TriggerDispatchMode;
  status: WatcherStatus;
  expires_at: string;
  triggered_turn_id?: string;
  resolved_reason?: string;
  resolved_at?: string;
  created_at: string;
  updated_at: string;
};

export type RemoteChannelPlatform =
  | "weixin"
  | "wecom"
  | "feishu"
  | "dingtalk"
  | "qq"
  | "telegram";

export type RemoteChannelRole = "main_chat" | "scheduled_push";

export type RemoteChannelTransport =
  | "long_poll"
  | "websocket"
  | "stream"
  | "webhook";

export type RemoteChannelPushFilter = "all" | "warnings_only";

export type RemoteChannelGroupPolicy = "mention_only" | "allowlist" | "all";

export type RemoteChannelRuntimeStatus =
  | "disabled"
  | "starting"
  | "connected"
  | "reconnecting"
  | "error";

export type ProjectPrimaryPushMode = "last_active" | "channel" | "none";

export type ProjectPrimaryPushRoute = {
  project_id: string;
  mode: ProjectPrimaryPushMode;
  channel_id?: string | null;
  effective_channel_id?: string | null;
  effective_channel_name?: string;
  effective_channel_platform?: RemoteChannelPlatform;
};

export type RemoteChannelConfig = {
  base_url?: string;
  domain?: string;
  ws_url?: string;
  bot_id?: string;
  app_id?: string;
  client_id?: string;
  target_chat_id?: string;
  target_chat_type?: string;
  message_thread_id?: number;
  proxy_url?: string;
  weixin_user_id?: string;
};

export type RemoteChannelSecretsInput = {
  bot_token?: string;
  secret?: string;
  app_secret?: string;
  client_secret?: string;
  webhook_url?: string;
  webhook_secret?: string;
};

export type RemoteChannel = {
  id: string;
  workspace_id: string;
  name: string;
  platform: RemoteChannelPlatform;
  role: RemoteChannelRole;
  transport: RemoteChannelTransport;
  enabled: boolean;
  project_id: string;
  target_card_id?: string | null;
  conversation_card_id?: string | null;
  push_filter: RemoteChannelPushFilter;
  mirror_web_messages: boolean;
  group_policy: RemoteChannelGroupPolicy;
  allow_from: string[];
  config: RemoteChannelConfig;
  has_secrets: boolean;
  secret_hints: Record<string, string>;
  runtime_status: RemoteChannelRuntimeStatus;
  last_error?: string;
  last_heartbeat_at?: string;
  last_inbound_at?: string;
  last_outbound_at?: string;
  created_at: string;
  updated_at: string;
  // 未送达通知：waiting 表示还在等待重试（例如主动推送额度冷却中），
  // undelivered 表示已停止重试的最终未送达。界面据此如实展示，不把失败当成功。
  undelivered_notices: RemoteChannelUndeliveredNotice[];
};

export type RemoteChannelNoticeStatus = "waiting" | "undelivered";

export type RemoteChannelNoticeReason =
  | "quota_exhausted"
  | "platform_throttled"
  | "delivery_failed";

export type RemoteChannelUndeliveredNotice = {
  id: string;
  status: RemoteChannelNoticeStatus;
  reason: RemoteChannelNoticeReason;
  label: string;
  item_count: number;
  important: boolean;
  attempts: number;
  next_retry_at?: string;
  first_failed_at: string;
  last_failed_at: string;
};

export type RemoteChannelInput = {
  name: string;
  platform: RemoteChannelPlatform;
  role: RemoteChannelRole;
  transport: RemoteChannelTransport;
  enabled?: boolean;
  project_id: string;
  target_card_id?: string | null;
  push_filter?: RemoteChannelPushFilter;
  mirror_web_messages?: boolean;
  group_policy?: RemoteChannelGroupPolicy;
  allow_from?: string[];
  config: RemoteChannelConfig;
  secrets?: RemoteChannelSecretsInput;
  clear_secrets?: boolean;
};

export type WeixinLoginSession = {
  session_id: string;
  channel_id?: string;
  qrcode_id: string;
  qrcode_content: string;
  status: "wait" | "scanned" | "confirmed" | "expired" | "error";
  base_url: string;
  bot_id?: string;
  weixin_user_id?: string;
  message?: string;
  expires_at: string;
  created_at: string;
  updated_at: string;
};

export type QRConnectSession = {
  session_id: string;
  platform: RemoteChannelPlatform;
  channel_id?: string;
  project_id?: string;
  role?: RemoteChannelRole;
  name?: string;
  domain?: string;
  base_url?: string;
  qrcode_content: string;
  status: "wait" | "scanned" | "confirmed" | "expired" | "error" | "cancelled";
  interval_ms: number;
  message?: string;
  bot_id?: string;
  app_id?: string;
  client_id?: string;
  open_id?: string;
  weixin_user_id?: string;
  committed?: boolean;
  expires_at: string;
  created_at: string;
  updated_at: string;
};

// 首页「概要」：程序核实的当前事实 + AI 受控编排（只在事实指纹一致时生效）。
export type OverviewState =
  | "ready"
  | "outdated"
  | "generating"
  | "failed"
  | "no_model";
export type OverviewItemCategory = "alert" | "approval" | "review" | "message" | "activity";
export type OverviewItemStatus =
  | "critical"
  | "warning"
  | "pending"
  | "review"
  | "new_reply";
export type OverviewItemUrgency = "critical" | "high" | "normal" | "low";
/** 受控组件 ID：由后端注册表定义，前端只认识这些组件；未知值不渲染。 */
export type OverviewComponentID =
  | "summary"
  | "stat_strip"
  | "attention_list"
  | "checkin_board"
  | "running_list"
  | "routine_list"
  | "text_block"
  | "bullet_list"
  | "timeline"
  | "metric_card"
  | "progress_card";
export type OverviewEmphasis = "hero" | "primary" | "secondary" | "compact";
/** 受控摆放枚举：跨整行/半栏、高矮档位；窄屏半栏自动降为整行。 */
export type OverviewWidth = "full" | "half";
export type OverviewHeight = "short" | "normal" | "tall";
export type OverviewMetricTone = "critical" | "warning" | "info" | "neutral" | "ok";
/** 后端算出的单数字卡值：模型只能选键，数值永远来自后端。 */
export type OverviewMetric = { key: string; value: number; tone: OverviewMetricTone | string };
/** 后端算出的进度/计时卡：ratio 带百分比，elapsed 是已持续时长。 */
export type OverviewProgress = {
  key: string;
  kind: "ratio" | "elapsed" | string;
  percent?: number;
  value: string;
  total?: string;
};
export type OverviewActionID = "open_card" | "open_message";
/** 后端按当前数据实时解析出的状态：关闭巡检不返回旧 health，已确认归为 acknowledged。 */
export type OverviewResolvedStatus =
  | "critical"
  | "warning"
  | "acknowledged"
  | "pending"
  | "review"
  | "new_reply"
  | "running"
  | "queued"
  | "healthy"
  | "disabled"
  | "unknown"
  | "note";
export type OverviewSectionItem = {
  key: string;
  kind: "attention" | "checkin" | "running" | "routine";
  category?: OverviewItemCategory;
  status: OverviewResolvedStatus | string;
  urgency?: OverviewItemUrgency | string;
  title: string;
  detail?: string;
  card_id?: string;
  card_kind?: CardKind;
  message_event_id?: string;
  updated_at?: string;
  execution_status?: string;
  execution_started_at?: string;
  /** 执行停在等待人工放行的工具调用上：这是「卡在等你」的阶段，不是正在推进。 */
  waits_for_approval?: boolean;
  checkin_at?: string;
  checkin_disabled?: boolean;
  ai_refined?: boolean;
  actions: OverviewActionID[];
};
export type OverviewSection = {
  component: OverviewComponentID;
  emphasis: OverviewEmphasis;
  width?: OverviewWidth | string;
  height?: OverviewHeight | string;
  title: string;
  hint?: string;
  /** 自由文本块正文（受限 Markdown，后端已校验，前端仍按白名单渲染）。 */
  body?: string;
  /** 要点列表（受限 Markdown 行内片段）。 */
  bullets?: string[];
  metric?: OverviewMetric;
  progress?: OverviewProgress;
  ai_sourced: boolean;
  items: OverviewSectionItem[];
};
export type OverviewCounts = {
  critical: number;
  warning: number;
  pending_approvals: number;
  review: number;
  new_replies: number;
  running: number;
  checkin_total: number;
  checkin_alerts: number;
  routine_healthy: number;
  attention_total: number;
};
/** 最近一次概要生成尝试的结果：成功会清空 error_code，失败会写入具体错误码。 */
export type OverviewRefreshAttempt = {
  status: "success" | "failed";
  error_code?: string;
  finished_at: string;
};

/** 手动刷新的服务端事实：in_flight 来自生成租约，last_attempt 用于失败反馈。 */
export type OverviewRefresh = {
  in_flight: boolean;
  started_at?: string;
  last_attempt?: OverviewRefreshAttempt;
};

/** 判断里的一条证据：标题、状态与归属卡片都由后端从当前真实条目解析。 */
export type OverviewEvidence = {
  key: string;
  title: string;
  kind: "attention" | "checkin" | "running" | "routine" | string;
  category?: OverviewItemCategory | string;
  status: OverviewResolvedStatus | string;
  card_id?: string;
  card_kind?: CardKind;
  message_event_id?: string;
  waits_for_approval?: boolean;
};
/** 判断条目：优先处理项 / 已有负责人处理的急事 / 值得关注的变化。 */
export type OverviewAssessmentEntry = {
  title: string;
  why?: string;
  impact?: string;
  next_step?: string;
  owner?: string;
  evidence: OverviewEvidence[];
};
/** 跨卡局势判断：先回答要不要用户出手、先处理什么，再说明整体局势。 */
export type OverviewAssessment = {
  verdict: "action_needed" | "watch" | "all_clear" | "insufficient_info" | string;
  headline: string;
  priorities?: OverviewAssessmentEntry[];
  handling?: OverviewAssessmentEntry[];
  watch?: OverviewAssessmentEntry[];
  limits?: string;
};
/**
 * 完整事项目录里的一条：后端按真实身份（key）去重后下发，与正文展示无关。
 * 首页的分类计数、分组、关键词检索都按它算，避免被判断引用过的事项在侧栏里消失。
 */
export type ProjectOverviewCatalogItem = {
  key: string;
  kind?: OverviewSectionItem["kind"] | string;
  category?: OverviewItemCategory | string;
  status: OverviewResolvedStatus | string;
  urgency?: OverviewItemUrgency | string;
  title?: string;
  next_step?: string;
  ai_refined?: boolean;
  card_id?: string;
  card_kind?: CardKind;
  message_event_id?: string;
  waits_for_approval?: boolean;
  execution_status?: string;
  execution_started_at?: string;
  checkin_at?: string;
  checkin_disabled?: boolean;
};
export type ProjectOverviewItem = {
  key: string;
  category: OverviewItemCategory;
  status: OverviewItemStatus;
  urgency: OverviewItemUrgency;
  title: string;
  next_step: string;
  ai_refined: boolean;
  card_id: string;
  card_kind: CardKind;
  message_event_id?: string;
};
export type ProjectOverview = {
  project_id: string;
  state: OverviewState;
  error_code?: string;
  summary: string;
  summary_source: "ai" | "program";
  generated_at?: string;
  facts_as_of?: string;
  refreshing: boolean;
  /**
   * 手动刷新的可核实事实。注意 refreshing 只表示「按规则应该生成一次」，
   * 不能当作真实在途；页面忙态必须看 refresh.in_flight。
   */
  refresh?: OverviewRefresh;
  layout: {
    version: number;
    source: "ai" | "program";
    intro?: string;
    sections: OverviewSection[];
    /**
     * 宽屏右栏的辅助区块：未选中事项时显示，选中后让位给详情；为空时右栏整列收起。
     * 与 sections 共用同一套受控组件与条目校验，宽度由前端栅格固定（不来自模型）。
     */
    aside?: OverviewSection[];
  };
  counts: OverviewCounts;
  items: ProjectOverviewItem[];
  /**
   * 完整可检索事项目录：正文允许按判断覆盖去重展示，但真实存在的事项不能因此消失。
   * 旧接口没有这个字段时，前端退回按正文条目计数（口径与升级前一致）。
   */
  catalog?: ProjectOverviewCatalogItem[];
  /** 旧快照或程序回退时没有判断字段，前端退回旧的摘要展示。 */
  assessment?: OverviewAssessment;
  routine: {
    healthy_ongoings: Array<{ card_id: string; title: string }>;
    notes: Array<{
      card_id: string;
      card_kind: CardKind;
      title: string;
      note: string;
    }>;
  };
};

export type WebSearchSettings = {
  workspace_id: string;
  enabled: boolean;
  provider_order: string[];
  configured: Record<string, boolean>;
  active_providers: string[];
  supported_providers: string[];
};
export type WebSearchSettingsInput = Pick<WebSearchSettings, "workspace_id" | "enabled" | "provider_order"> & {
  api_keys: Record<string, string>;
  clear_api_keys: string[];
};
export type WebSearchTestResult = { ok: boolean; status: string };
