import { safeRandomUUID } from "../lib/utils";
import type {
  AgentSettings,
  AgentStatus,
  APICredential,
  APICredentialInput,
  AttachmentMeta,
  AuthorizedAIClient,
  CommentQuote,
  DeviceTarget,
  Card,
  CardDetail,
  NotificationPreferences,
  CardDeviceUsagePage,
  GrokStart,
  Identity,
  LoginMethods,
  OAuthConsentDecisionInput,
  OAuthConsentDecisionResult,
  OAuthConsentInfo,
  OAuthConsentParams,
  MCPConnection,
  MCPInput,
  ModelAuth,
  ModelAuthStart,
  ModelCatalogItem,
  NexusConnection,
  NexusDevices,
  NexusFleetResponse,
  Project,
  ProjectActivity,
  ProjectOverview,
  ActivityAgent,
  ProjectSchedule,
  Provider,
  Schedule,
  ScheduleInput,
  TestResult,
  TodoState,
  Workspace,
  DoneCardsPaged,
  CardTimelinePaged,
  RecentChat,
  TraceOverview,
  TraceEventsResponse,
  ToolApproval,
  CardToolWhitelist,
  DeviceToolGuard,
  ToolGuardSettings,
  WorkspaceTrigger,
  CreateTriggerInput,
  UpdateTriggerInput,
  TriggerWithSecretResponse,
  TriggerDelivery,
  CardWatcher,
  RemoteChannel,
  RemoteChannelInput,
  RemoteChannelPlatform,
  RemoteChannelRole,
  ProjectPrimaryPushMode,
  ProjectPrimaryPushRoute,
  WeixinLoginSession,
  QRConnectSession,
  AgentSettingsInput,
  WebSearchSettings,
  WebSearchSettingsInput,
  WebSearchTestResult,
} from "./types";

export class APIError extends Error {
  status: number;
  code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}
async function request<T>(
  path: string,
  method = "GET",
  body?: unknown,
  idempotency?: boolean | string,
  timeoutMS = 15_000,
): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (idempotency)
    headers["Idempotency-Key"] =
      typeof idempotency === "string" ? idempotency : safeRandomUUID();
  const signal = AbortSignal.timeout(timeoutMS);
  try {
    const response = await fetch("/api/v1" + path, {
      signal,
      method,
      credentials: "same-origin",
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (!response.ok) {
      const error = (await response.json().catch(() => null)) as {
        error?: { code?: string; message?: string };
      } | null;
      throw new APIError(
        response.status,
        error?.error?.code ?? "http_error",
        error?.error?.message ?? `HTTP ${response.status}`,
      );
    }
    if (response.status === 204) return undefined as T;
    return (await response.json()) as T;
  } catch (error) {
    if (signal.aborted) {
      throw new APIError(
        0,
        "request_timeout",
        "请求超时，请检查操作结果后重试",
      );
    }
    throw error;
  }
}
export const api = {
  loginMethods: () => request<LoginMethods>("/auth/methods"),
  login: (password: string) =>
    request<Identity>("/auth/login", "POST", { password }),
  logout: () => request<void>("/auth/logout", "POST", {}),
  getOAuthConsent: (params: OAuthConsentParams) => {
    const query = new URLSearchParams();
    for (const [key, value] of Object.entries(params)) {
      if (value) query.set(key, value);
    }
    return request<OAuthConsentInfo>(`/oauth/consent?${query.toString()}`);
  },
  submitOAuthConsent: (input: OAuthConsentDecisionInput) =>
    request<OAuthConsentDecisionResult>("/oauth/consent", "POST", input),
  pushConfig: () => request<{ public_key: string }>("/notifications/push"),
  notificationPreferences: () =>
    request<NotificationPreferences>("/notifications/preferences"),
  setNotificationPreferences: (todoCompletionNotificationsEnabled: boolean) =>
    request<NotificationPreferences>("/notifications/preferences", "PUT", {
      todo_completion_notifications_enabled: todoCompletionNotificationsEnabled,
    }),
  savePushSubscription: (value: {
    endpoint: string;
    keys: { p256dh: string; auth: string };
  }) => request<void>("/notifications/push/subscription", "PUT", value),
  deletePushSubscription: (endpoint: string) =>
    request<void>("/notifications/push/subscription", "DELETE", { endpoint }),
  pushPresence: (endpoint: string) =>
    request<void>("/notifications/push/presence", "POST", { endpoint }),
  idlePushSubscription: (endpoint: string) =>
    request<void>("/notifications/push/inactive", "POST", { endpoint }),
  ackPushCards: (
    cards: { id: string; revision: string }[],
    endpoint?: string,
  ) =>
    request<void>(
      "/notifications/push/seen",
      "POST",
      endpoint ? { endpoint, cards } : { cards },
    ),
  me: () => request<Identity>("/me"),
  workspaces: () => request<Workspace[]>("/workspaces"),
  switchWorkspace: (id: string) =>
    request<Identity>(`/workspaces/${id}/switch`, "POST", {}),
  projects: () => request<Project[]>("/projects"),
  createProject: (value: { name: string; description: string }) =>
    request<Project>("/projects", "POST", value),
  updateProject: (id: string, value: { name: string; description: string }) =>
    request<Project>(`/projects/${id}`, "PATCH", value),
  cards: (project: string, all = false) =>
    request<Card[]>(`/projects/${project}/cards${all ? "?all=true" : ""}`),
  recentChats: (project: string) =>
    request<RecentChat[]>(`/projects/${project}/recent-chats`),
  projectDoneCards: (project: string, limit = 30, offset = 0) =>
    request<DoneCardsPaged>(
      `/projects/${project}/cards/done?limit=${encodeURIComponent(String(limit))}&offset=${encodeURIComponent(String(offset))}`,
    ),
  projectOverview: (project: string) =>
    request<ProjectOverview>(`/projects/${project}/overview`),
  // 工作台「刷新」的显式写入口：只受理一次生成请求，不等待模型返回；
  // 只读的 projectOverview 永远不触发生成。
  refreshProjectOverview: (project: string) =>
    request<{ status: "started" | "in_flight" }>(
      `/projects/${project}/overview/refresh`,
      "POST",
      {},
    ),
  projectSchedules: (project: string) =>
    request<ProjectSchedule[]>(`/projects/${project}/schedules`),
  activityAgents: (project: string) =>
    request<ActivityAgent[]>(`/projects/${project}/activity/agents`),
  projectActivity: (project: string, limit = 60, sourceID = "") =>
    request<ProjectActivity[]>(
      `/projects/${project}/activity?limit=${encodeURIComponent(String(limit))}${sourceID ? `&source_id=${encodeURIComponent(sourceID)}` : ""}`,
    ),
  createDiscussion: (
    project: string,
    preferred_model_route_id?: string | null,
  ) =>
    request<Card>(
      `/projects/${project}/discussions`,
      "POST",
      preferred_model_route_id ? { preferred_model_route_id } : {},
    ),
  mainDiscussion: async (project: string) => {
    try {
      return await request<Card>(`/projects/${project}/main-discussion`);
    } catch (error) {
      if (error instanceof APIError && error.status === 404) return null;
      throw error;
    }
  },
  openMainDiscussion: (project: string) =>
    request<Card>(`/projects/${project}/main-discussion`, "POST", {}),
  createTodo: (
    project: string,
    title: string,
    description: string,
    attachmentIDsOrAutoStart?: string[] | boolean,
    autoStartArg?: boolean,
  ) => {
    const attachmentIDs = Array.isArray(attachmentIDsOrAutoStart)
      ? attachmentIDsOrAutoStart
      : undefined;
    const autoStart =
      typeof attachmentIDsOrAutoStart === "boolean"
        ? attachmentIDsOrAutoStart
        : Boolean(autoStartArg);
    return request<Card>(`/projects/${project}/todos`, "POST", {
      title,
      description,
      ...(attachmentIDs && attachmentIDs.length > 0
        ? { attachment_ids: attachmentIDs }
        : {}),
      auto_start: autoStart,
    });
  },
  startCard: (
    id: string,
    options?: {
      idempotencyKey?: string;
      device_target?: DeviceTarget | null;
      preferred_model_route_id?: string | null;
    },
  ) =>
    request<{ turn_id: string; reused: boolean }>(
      `/cards/${id}/start`,
      "POST",
      {
        ...(options?.device_target
          ? { device_target: options.device_target }
          : {}),
        ...(options?.preferred_model_route_id
          ? { preferred_model_route_id: options.preferred_model_route_id }
          : {}),
      },
      options?.idempotencyKey ?? true,
    ),
  card: (id: string, limit?: number, all = false) => {
    const params = new URLSearchParams();
    if (limit !== undefined) params.set("limit", String(limit));
    if (all) params.set("all", "true");
    const qs = params.toString();
    return request<CardDetail>(`/cards/${id}${qs ? `?${qs}` : ""}`);
  },
  cardDeviceUsage: (id: string, cursor?: string) => {
    const params = new URLSearchParams();
    if (cursor) params.set("cursor", cursor);
    return request<CardDeviceUsagePage>(`/cards/${id}/device-usage?${params}`);
  },
  cardTimelineBefore: (id: string, beforeSequence: number, limit = 50) =>
    request<CardTimelinePaged>(
      `/cards/${id}/timeline?before_sequence=${encodeURIComponent(String(beforeSequence))}&limit=${encodeURIComponent(String(limit))}`,
    ),
  markCardRead: (id: string, upToSequence?: number) => {
    const qs =
      typeof upToSequence === "number" && upToSequence > 0
        ? `?up_to_sequence=${encodeURIComponent(String(upToSequence))}`
        : "";
    return request<{
      last_read_message_sequence: number;
      unread: boolean;
      marked_unread: boolean;
    }>(`/cards/${id}/read${qs}`, "POST", {});
  },
  // 批量已读走一次请求：后端在同一语句里完成整批 upsert，返回真正发生变化的卡片数量。
  markCardsRead: (projectID: string, cardIDs: readonly string[]) =>
    request<{ updated_count: number; updated_card_ids: string[] }>(
      `/projects/${projectID}/cards/read`,
      "POST",
      { card_ids: cardIDs },
    ),
  markCardUnread: (id: string) =>
    request<{
      last_read_message_sequence: number;
      unread: boolean;
      marked_unread: boolean;
    }>(`/cards/${id}/unread`, "POST", {}),
  updateCard: (id: string, title: string, description: string) =>
    request<Card>(`/cards/${id}`, "PATCH", { title, description }),
  updateCardCheckinCriteria: (id: string, criteria: string | null) =>
    request<Card>(`/cards/${id}`, "PATCH", { checkin_criteria: criteria }),
  setCheckinDisabled: (id: string, disabled: boolean) =>
    request<Card>(`/cards/${id}`, "PATCH", { checkin_disabled: disabled }),
  pinCard: (id: string, pinned: boolean) =>
    request<Card>(`/cards/${id}/pin`, "POST", { pinned }),
  toggleCardNotifications: (id: string, muted: boolean) =>
    request<Card>(`/cards/${id}/notifications`, "POST", { muted }),
  setCardTodoNotificationMode: (
    id: string,
    mode: "default" | "on" | "off",
  ) =>
    request<Card>(`/cards/${id}/notifications`, "POST", {
      todo_notification_mode: mode,
    }),
  setCardBuiltInAgentEnabled: (id: string, enabled: boolean) =>
    request<Card>(`/cards/${id}/builtin-agent`, "PUT", { enabled }),
  moveTodo: (id: string, state: TodoState) =>
    request<Card>(`/cards/${id}/move`, "POST", { state }),
  archiveDiscussion: (id: string) =>
    request<Card>(`/cards/${id}/discussion-state`, "POST", {
      state: "archived",
    }),
  setCardModelRoute: (
    cardID: string,
    preferred_model_route_id: string | null,
  ) =>
    request<Card>(`/cards/${cardID}/model-route`, "POST", {
      preferred_model_route_id,
    }),
  /**
   * 设置卡片会话级思考强度覆盖。
   * 传空字符串表示清除覆盖、重新跟随路由默认；该覆盖只对这张卡生效。
   */
  setCardReasoningEffort: (cardID: string, reasoning_effort: string) =>
    request<{
      preferred_reasoning_effort: string;
      reasoning_levels?: string[];
      reasoning_levels_source?: "provider" | "probe" | "manual";
      route_default_reasoning_effort?: string;
    }>(`/cards/${cardID}/reasoning-effort`, "PUT", { reasoning_effort }),
  deleteCard: (id: string) => request<void>(`/cards/${id}`, "DELETE"),
  deleteDiscussion: (id: string) => request<void>(`/cards/${id}`, "DELETE"),
  ongoingState: (id: string, state: string) =>
    request<Card>(`/cards/${id}/ongoing-state`, "POST", { state }),
  acknowledgeCheckin: (id: string) =>
    request<Card>(`/cards/${id}/acknowledge-checkin`, "POST", {}),
  uploadAttachment: async (
    workspaceID: string,
    file: File,
    cardID?: string,
  ): Promise<AttachmentMeta> => {
    const form = new FormData();
    form.append("file", file, file.name || "image");
    if (cardID) form.append("card_id", cardID);
    const signal = AbortSignal.timeout(45_000);
    try {
      const response = await fetch(
        `/api/v1/workspaces/${encodeURIComponent(workspaceID)}/attachments`,
        {
          signal,
          method: "POST",
          credentials: "same-origin",
          body: form,
        },
      );
      if (!response.ok) {
        const error = (await response.json().catch(() => null)) as {
          error?: { code?: string; message?: string };
        } | null;
        throw new APIError(
          response.status,
          error?.error?.code ?? "http_error",
          error?.error?.message ?? `HTTP ${response.status}`,
        );
      }
      return (await response.json()) as AttachmentMeta;
    } catch (error) {
      if (signal.aborted) {
        throw new APIError(0, "request_timeout", "图片上传超时，请重试");
      }
      throw error;
    }
  },
  send: (
    id: string,
    content: string,
    dispatch_mode: "enqueue" | "interrupt",
    idempotencyKey?: string,
    device_target?: DeviceTarget | null,
    preferred_model_route_id?: string | null,
    attachment_ids?: string[],
    quote?: CommentQuote | null,
    // reasoning_effort 让“选完立刻发送”与界面显示一致：后端按本次携带的档位入队，
    // 空字符串表示这次发言跟随路由默认。不传则由后端按卡片已存的会话级覆盖处理。
    reasoning_effort?: string,
  ) =>
    request<{ event_id: string; turn_id: string }>(
      `/cards/${id}/comments`,
      "POST",
      {
        content,
        dispatch_mode,
        device_target: device_target ?? undefined,
        preferred_model_route_id: preferred_model_route_id ?? undefined,
        attachment_ids:
          attachment_ids && attachment_ids.length > 0
            ? attachment_ids
            : undefined,
        quote: quote ?? undefined,
        reasoning_effort,
      },
      idempotencyKey || true,
    ),
  reply: (
    id: string,
    content: string,
    attemptID: string,
    messageID?: string,
    device_target?: DeviceTarget | null,
    preferred_model_route_id?: string | null,
    attachment_ids?: string[],
    quote?: CommentQuote | null,
  ) =>
    request<{ event_id: string; turn_id: string }>(
      `/cards/${id}/reply`,
      "POST",
      {
        content,
        attempt_id: attemptID,
        message_id: messageID,
        device_target: device_target ?? undefined,
        preferred_model_route_id: preferred_model_route_id ?? undefined,
        attachment_ids:
          attachment_ids && attachment_ids.length > 0
            ? attachment_ids
            : undefined,
        quote: quote ?? undefined,
      },
      true,
    ),
  cancelAttempt: (id: string, attemptID: string) =>
    request<void>(`/cards/${id}/attempts/${attemptID}/cancel`, "POST", {}),
  resolveToolApproval: (
    cardID: string,
    approvalID: string,
    action: "approve_once" | "approve_session" | "reject",
    comment?: string,
  ) =>
    request<{ approval: ToolApproval; turn_id: string }>(
      `/cards/${cardID}/tool-approvals/${approvalID}/resolve`,
      "POST",
      { action, comment: comment || "" },
    ),
  cardToolWhitelists: (cardID: string) =>
    request<{ whitelists: CardToolWhitelist[] }>(
      `/cards/${encodeURIComponent(cardID)}/tool-whitelists`,
    ).then((res) => res.whitelists || []),
  deleteCardToolWhitelist: (cardID: string, whitelistID: string) =>
    request<{ deleted: boolean; id: string }>(
      `/cards/${encodeURIComponent(cardID)}/tool-whitelists/${encodeURIComponent(whitelistID)}`,
      "DELETE",
    ),
  clearCardToolWhitelists: (cardID: string) =>
    request<{ deleted_count: number }>(
      `/cards/${encodeURIComponent(cardID)}/tool-whitelists`,
      "DELETE",
    ),
  editComment: (id: string, eventID: string, content: string) =>
    request<{ event_id: string; turn_id: string }>(
      `/cards/${id}/comments/${eventID}`,
      "PATCH",
      { content },
    ),
  regenerateMessage: (
    id: string,
    eventID: string,
    preferredModelRouteID?: string | null,
  ) =>
    request<{ event_id?: string; turn_id: string }>(
      `/cards/${id}/messages/${eventID}/regenerate`,
      "POST",
      preferredModelRouteID
        ? { preferred_model_route_id: preferredModelRouteID }
        : { preferred_model_route_id: null },
    ),
  editTurn: (id: string, turnID: string, content: string) =>
    request<void>(`/cards/${id}/turns/${turnID}`, "PATCH", { content }),
  steerTurn: (id: string, turnID: string) =>
    request<void>(`/cards/${id}/turns/${turnID}/steer`, "POST", {}),
  cancelTurn: (id: string, turnID: string) =>
    request<void>(`/cards/${id}/turns/${turnID}/cancel`, "POST", {}),
  retryAttempt: (
    id: string,
    attemptID: string,
    preferredModelRouteID?: string | null,
  ) =>
    request<{ attempt_id: string }>(
      `/cards/${id}/attempts/${attemptID}/retry`,
      "POST",
      preferredModelRouteID !== undefined
        ? { preferred_model_route_id: preferredModelRouteID }
        : {},
    ),
  getAttemptTrace: (id: string, attemptID: string) =>
    request<TraceOverview>(`/cards/${id}/attempts/${attemptID}/trace`),
  getAttemptTraceEvents: (id: string, attemptID: string) =>
    request<TraceEventsResponse>(`/cards/${id}/attempts/${attemptID}/trace/events`),
  createSchedule: (id: string, input: ScheduleInput) =>
    request<Schedule>(`/cards/${id}/schedules`, "POST", input),
  updateSchedule: (id: string, schedule: string, input: ScheduleInput) =>
    request<Schedule>(`/cards/${id}/schedules/${schedule}`, "PUT", input),
  deleteSchedule: (id: string, schedule: string) =>
    request<void>(`/cards/${id}/schedules/${schedule}`, "DELETE"),
  agentStatus: () => request<AgentStatus>("/agent/status"),
  agentSettings: () => request<AgentSettings>("/agent/settings"),
  saveAgent: (x: AgentSettingsInput) =>
    request<AgentSettings>("/agent/settings", "PUT", x),
  setBuiltInAgentEnabled: (enabled: boolean) =>
    request<AgentSettings>("/agent/builtin-agent", "PUT", { enabled }),
  webSearch: () => request<WebSearchSettings>("/agent/web-search"),
  saveWebSearch: (value: WebSearchSettingsInput) =>
    request<WebSearchSettings>("/agent/web-search", "PUT", value),
  testWebSearch: (value: { workspace_id: string; provider: string; api_key?: string }) =>
    request<WebSearchTestResult>("/agent/web-search/test", "POST", value, undefined, 20_000),
  toolGuard: () => request<ToolGuardSettings>("/agent/tool-guard"),
  saveToolGuard: (value: ToolGuardSettings) =>
    request<ToolGuardSettings>("/agent/tool-guard", "PUT", value),
  apiCredentials: () => request<APICredential[]>("/agent/api-credentials"),
  createAPICredential: (value: APICredentialInput) =>
    request<APICredential>("/agent/api-credentials", "POST", value),
  updateAPICredential: (id: string, value: APICredentialInput) =>
    request<APICredential>(
      `/agent/api-credentials/${encodeURIComponent(id)}`,
      "PUT",
      value,
    ),
  deleteAPICredential: (id: string) =>
    request<void>(
      `/agent/api-credentials/${encodeURIComponent(id)}`,
      "DELETE",
    ),
  authStatuses: () => request<ModelAuth[]>("/agent/model-auth"),
  models: (p: "chatgpt" | "grok", credentialID?: string) =>
    request<ModelCatalogItem[]>(
      `/agent/models?provider=${p}${credentialID ? `&credential_id=${encodeURIComponent(credentialID)}` : ""}`,
    ),
  providerModels: (value: {
    api_credential_id?: string;
    provider_base_url: string;
    api_key?: string;
    api_key_env?: string;
  }) =>
    request<ModelCatalogItem[]>(
      "/agent/provider-models",
      "POST",
      value,
      undefined,
      35_000,
    ),
  authorizedAIClients: () =>
    request<AuthorizedAIClient[]>("/agent/oauth-clients"),
  chatgptStart: () =>
    request<ModelAuthStart>("/agent/model-auth/chatgpt/start", "POST", {}),
  chatgptComplete: (url: string) =>
    request<void>("/agent/model-auth/chatgpt/complete", "POST", {
      callback_url: url,
    }),
  grokStart: () =>
    request<GrokStart>("/agent/model-auth/grok/start", "POST", {}),
  grokPoll: (id: string) =>
    request<{ status: string }>("/agent/model-auth/grok/poll", "POST", {
      flow_id: id,
    }),
  modelDisconnect: (p: string, credentialID: string) =>
    request<void>(
      `/agent/model-auth/${p}/${encodeURIComponent(credentialID)}`,
      "DELETE",
    ),
  testProvider: (value: {
    provider_type: Provider;
    credential_id?: string;
    api_credential_id?: string;
    provider_base_url?: string;
    model: string;
    api_key?: string;
    api_key_env?: string;
    route_id?: string;
    reasoning_effort?: string;
  }) =>
    // 模型测试的服务端预算是 120 秒，前端留出返回测试结果的时间。
    request<TestResult>(
      "/agent/provider-test",
      "POST",
      value,
      undefined,
      125_000,
    ),
  nexus: () => request<NexusConnection>("/agent/nexusdock"),
  nexusDevices: (refresh = false) =>
    request<NexusDevices>(
      `/agent/nexusdock/devices${refresh ? "?refresh=true" : ""}`,
    ),
  nexusFleet: (refresh = false) =>
    request<NexusFleetResponse>(
      `/agent/nexusdock/fleet${refresh ? "?refresh=true" : ""}`,
    ),
  listDeviceToolGuards: () =>
    request<DeviceToolGuard[]>("/agent/device-tool-guards"),
  getDeviceToolGuard: (nodeID: string) =>
    request<DeviceToolGuard>(`/agent/device-tool-guards/${encodeURIComponent(nodeID)}`),
  saveDeviceToolGuard: (nodeID: string, value: Omit<DeviceToolGuard, "id" | "created_at" | "updated_at">) =>
    request<DeviceToolGuard>(`/agent/device-tool-guards/${encodeURIComponent(nodeID)}`, "PUT", value),
  deleteDeviceToolGuard: (nodeID: string) =>
    request<{ ok: boolean }>(`/agent/device-tool-guards/${encodeURIComponent(nodeID)}`, "DELETE"),
  nexusConnect: () =>
    request<{ authorization_url: string }>(
      "/agent/nexusdock/connect",
      "POST",
      {},
    ),
  nexusDisconnect: () => request<void>("/agent/nexusdock", "DELETE"),
  mcp: () => request<MCPConnection[]>("/agent/mcp-connections"),
  addMCP: (value: MCPInput) =>
    request<MCPConnection>("/agent/mcp-connections", "POST", value),
  updateMCP: (id: string, value: MCPInput) =>
    request<MCPConnection>(`/agent/mcp-connections/${id}`, "PUT", value),
  removeMCP: (id: string) =>
    request<void>(`/agent/mcp-connections/${id}`, "DELETE"),
  testMCP: (
    value: Pick<
      MCPInput,
      "name" | "url" | "bearer_token" | "timeout_ms" | "clear_bearer_token"
    > & {
      connection_id?: string;
    },
  ) =>
    request<TestResult>(
      "/agent/mcp-test",
      "POST",
      {
        name: value.name,
        url: value.url,
        bearer_token: value.bearer_token,
        connection_id: value.connection_id,
        clear_bearer_token: value.clear_bearer_token,
        timeout_ms: value.timeout_ms,
      },
      undefined,
      (value.timeout_ms || 30_000) + 5_000,
    ),
  triggers: () =>
    request<{ triggers: WorkspaceTrigger[] }>("/triggers").then(
      (res) => res.triggers,
    ),
  createTrigger: (input: CreateTriggerInput) =>
    request<TriggerWithSecretResponse>("/triggers", "POST", input),
  updateTrigger: (id: string, input: UpdateTriggerInput) =>
    request<{ trigger: WorkspaceTrigger }>(
      `/triggers/${encodeURIComponent(id)}`,
      "PATCH",
      input,
    ).then((res) => res.trigger),
  rotateTriggerSecret: (id: string, secret?: string) =>
    request<TriggerWithSecretResponse>(
      `/triggers/${encodeURIComponent(id)}/rotate-secret`,
      "POST",
      secret ? { secret } : {},
    ),
  deleteTrigger: (id: string) =>
    request<{ deleted: boolean }>(
      `/triggers/${encodeURIComponent(id)}`,
      "DELETE",
    ),
  triggerDeliveries: (triggerID?: string, limit = 50) => {
    const query = `?limit=${encodeURIComponent(String(limit))}`;
    const path = triggerID
      ? `/triggers/${encodeURIComponent(triggerID)}/deliveries${query}`
      : `/triggers/deliveries${query}`;
    return request<{ deliveries: TriggerDelivery[] }>(path).then(
      (res) => res.deliveries,
    );
  },
  cardWatchers: (cardID: string, armedOnly = false) =>
    request<{ watchers: CardWatcher[] }>(
      `/cards/${encodeURIComponent(cardID)}/watchers${armedOnly ? "?armed_only=true" : ""}`,
    ).then((res) => res.watchers),
  workspaceWatchers: (options?: {
    armedOnly?: boolean;
    projectID?: string;
    limit?: number;
  }) => {
    const params = new URLSearchParams();
    if (options?.armedOnly === false) params.set("armed_only", "false");
    if (options?.projectID) params.set("project_id", options.projectID);
    if (options?.limit) params.set("limit", String(options.limit));
    const qs = params.toString();
    return request<{ watchers: CardWatcher[] }>(
      `/watchers${qs ? `?${qs}` : ""}`,
    ).then((res) => res.watchers);
  },
  cancelCardWatcher: (cardID: string, watcherID: string, reason?: string) =>
    request<{ watcher: CardWatcher }>(
      `/cards/${encodeURIComponent(cardID)}/watchers/${encodeURIComponent(watcherID)}/cancel`,
      "POST",
      reason ? { reason } : {},
    ).then((res) => res.watcher),
  channels: () =>
    request<{
      channels: RemoteChannel[];
      primary_push_routes?: ProjectPrimaryPushRoute[];
    }>("/channels").then((res) => ({
      channels: res.channels ?? [],
      primary_push_routes: res.primary_push_routes ?? [],
    })),
  projectPrimaryPushRoute: (projectID: string) =>
    request<{ route: ProjectPrimaryPushRoute }>(
      `/projects/${encodeURIComponent(projectID)}/primary-push-route`,
    ).then((res) => res.route),
  updateProjectPrimaryPushRoute: (
    projectID: string,
    value: { mode: ProjectPrimaryPushMode; channel_id?: string | null },
  ) =>
    request<{ route: ProjectPrimaryPushRoute }>(
      `/projects/${encodeURIComponent(projectID)}/primary-push-route`,
      "PUT",
      value,
    ).then((res) => res.route),
  createChannel: (value: RemoteChannelInput) =>
    request<{ channel: RemoteChannel }>("/channels", "POST", value).then(
      (res) => res.channel,
    ),
  updateChannel: (id: string, value: RemoteChannelInput) =>
    request<{ channel: RemoteChannel }>(`/channels/${id}`, "PUT", value).then(
      (res) => res.channel,
    ),
  toggleChannel: (id: string, enabled: boolean) =>
    request<{ channel: RemoteChannel }>(`/channels/${id}/enabled`, "POST", {
      enabled,
    }).then((res) => res.channel),
  deleteChannel: (id: string) =>
    request<{ deleted: boolean; id: string }>(`/channels/${id}`, "DELETE"),
  testChannel: (id: string, message?: string) =>
    request<{ ok: boolean; message: string; channel?: RemoteChannel }>(
      `/channels/${id}/test`,
      "POST",
      message ? { message } : {},
      undefined,
      30_000,
    ),
  startWeixinLogin: (value: { channel_id?: string; base_url?: string }) =>
    request<{ session: WeixinLoginSession }>(
      "/channels/weixin/login/start",
      "POST",
      value,
      undefined,
      25_000,
    ).then((res) => res.session),
  pollWeixinLogin: (sessionID: string) =>
    request<{ session: WeixinLoginSession; channel?: RemoteChannel }>(
      `/channels/weixin/login/${encodeURIComponent(sessionID)}`,
      "GET",
      undefined,
      undefined,
      65_000,
    ),
  startChannelQRConnect: (value: {
    channel_id?: string;
    platform?: RemoteChannelPlatform;
    project_id?: string;
    role?: RemoteChannelRole;
    name?: string;
    domain?: string;
    base_url?: string;
  }) =>
    request<{ session: QRConnectSession }>(
      "/remote-channels/qr/start",
      "POST",
      value,
      undefined,
      25_000,
    ).then((res) => res.session),
  pollChannelQRConnect: (sessionID: string) =>
    request<{ session: QRConnectSession; channel?: RemoteChannel }>(
      `/remote-channels/qr/${encodeURIComponent(sessionID)}`,
      "GET",
      undefined,
      undefined,
      65_000,
    ),
  cancelChannelQRConnect: (sessionID: string) =>
    request<{ session: QRConnectSession }>(
      `/remote-channels/qr/${encodeURIComponent(sessionID)}/cancel`,
      "POST",
      {},
      undefined,
      15_000,
    ).then((res) => res.session),
};
