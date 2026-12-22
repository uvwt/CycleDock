package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelauth"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/store"
)

// defaultOverviewRefreshEvery 是首页概要后台扫描的默认节奏；事实指纹没变时不调用模型。
const defaultOverviewRefreshEvery = 60 * time.Second

// overviewRouteTimeout 是单条模型路由在概要生成里的请求上限。
//
// 历史：曾沿用「回复」策略（单路由 120s + 同路由重试 2 次，合计 240s > 130s 预算），
// 第一条路由一挂起就把预算吃光，failover 一次都轮不到，表现为 duration_ms 正好等于
// 预算、output_bytes=0。改成 45s 后 failover 拿得到时间了，但 2026-12-20 又暴露出
// 相反的问题：45s 上限比首选路由的真实耗时还短，每条路由都必然被切断。
//
// 取值依据（实测，2026-12-20）：默认项目首选路由 deepseek-v4.1-flash(high) 在
// 与线上同规模的结构化输入（66 条 / 8 条上下文消息 / 约 32.6 KiB）下，给出的时间是
// 建连 376ms → 响应头 90.05s → 首字节 90.085s → 完成 90.086s，即「首个字节之前就要
// 90 秒」。而概要请求是非流式的：在完成之前看不到任何字节，所以不能用「有没有输出」
// 判断路由是否还活着，只能给足单条路由完成所需的时间。其余路由在 45s 内同样超时，
// 说明上限整体偏短而不是某条路由异常。
//
// 因此把单路由上限抬到 100s：覆盖 90.05s 的实测首字节并留约 10s 余量，避免一条挂起的
// 路由吃掉整份预算。注意这里没有外部天花板：回复链路的 DefaultModelRequestTimeout
// (120s) 只约束回复请求，概要生成不走它，单路由上限可以独立取值。
// 输入体积已由 overview.MaxModelInputBytes 限制。
const overviewRouteTimeout = 100 * time.Second

// overviewGenerationTimeout 是单次概要生成的总预算。
// 它必须大于「单路由超时 × 至少两条候选路由」，否则 failover 拿不到时间；
// 单请求上限（回复级的 120s）在这里不再决定预算大小。
// 取 2×100s + 40s = 240s：两次整段路由尝试之后仍留得下第三条路由的传输与落库余量。
const overviewGenerationTimeout = 2*overviewRouteTimeout + 40*time.Second

// 概要生成失败的错误码，落到快照表用于前端区分失败原因与退避。
const (
	overviewErrorModel   = "model_error"
	overviewErrorInvalid = "invalid_output"
	overviewErrorTimeout = "timeout"
	// overviewErrorInput 表示连模型输入都没能构造/序列化出来。它和「模型返回不合规输出」
	// 是两类完全不同的故障，混用同一个 invalid_output 会在快照里永远分不开。
	overviewErrorInput = "input_error"
	// overviewErrorStorage 表示模型已经成功返回、只是快照落库失败。
	// 它与模型失败性质不同，单独标记，避免把数据库问题误记成模型不可用。
	overviewErrorStorage = "storage_error"
)

// 失败阶段与原因只用于内部日志归因：不写库、不进公开错误摘要、不进前端。
const (
	overviewStageInput   = "input"
	overviewStageRoute   = "route"
	overviewStageRequest = "request"
	overviewStageParse   = "parse"
	overviewStageStore   = "store"

	overviewReasonMarshalInput  = "marshal_input"
	overviewReasonNoRoute       = "no_enabled_route"
	overviewReasonDeadline      = "deadline_exceeded"
	overviewReasonCancelled     = "cancelled"
	overviewReasonProviderError = "provider_error"
	overviewReasonStreamCut     = "stream_cut"
	overviewReasonConnection    = "connection_failed"
	overviewReasonEmptyOutput   = "empty_output"
	overviewReasonTruncated     = "truncated_output"
	overviewReasonInvalidJSON   = "invalid_json"
	overviewReasonInvalidLayout = "invalid_layout"
	overviewReasonSaveSnapshot  = "save_snapshot"
	// overviewReasonRecoveredOutput 是唯一一个「成功」原因：兼容降级救回了一份输出。
	// 它只出现在成功路径的 Info 日志里，用于观测该降级的命中率。
	overviewReasonRecoveredOutput = "output_recovered"
)

// overviewFailureDiagnostics 是一次失败的可归因快照：只记录阶段、原因枚举、耗时、
// 输入输出规模、所用路由/模型，以及解析失败的具体枚举。
// 它绝不包含原始异常文本、模型输出片段、完整 prompt、附件正文、密钥、Token 或 Cookie。
type overviewFailureDiagnostics struct {
	Stage          string
	Reason         string
	ErrorKind      string
	HTTPStatus     int
	ProviderReason string
	ProviderParam  string
	TimeoutSurface string
	ParseKind      string
	// ParseDetail 是 layout_field 底下的安全细分枚举，只在布局字段被拒时有值。
	ParseDetail string
	DurationMS  int
	BudgetMS    int
	// RouteBudgetMS 是单条路由这一次的上限：超时归因要能看出是「单路由上限切了」
	// 还是「总预算耗尽了」，也要能在调参后用日志核对新上限是否生效。
	RouteBudgetMS  int
	InputBytes     int
	InputTrim      string
	InputItems     int
	InputCheckins  int
	InputRoutine   int
	InputMessages  int
	OutputBytes    int
	FinishReason   string
	ParseRecovered bool
	// TrimmedItems 是 items 改写清单超过上限被截断的条数（仅降级成功路径有值）。
	TrimmedItems int
	// ParseRetry 记录一次「严格校验被拒后有界重试」的结果：只写闭集枚举
	// （触发原因 + 重试结局），不含模型正文。空串表示没有触发重试。
	ParseRetry string
	// retry_* 是「触发重试的那一次拒绝」的证据快照：重试若成功，上面的 ParseKind/ParseLimit/
	// ParseRepair/DroppedSections 会被第二次解析覆盖，只看那组字段就无法解释「第一次为什么
	// 被拒、当时裁剪掉了多少」。这里同样是闭集枚举与我们自己的计数，不含模型正文或 id。
	RetryKind      string
	RetryLimit     string
	RetryLimitComp string
	RetryRepair    string
	RetryDropped   int
	RetryResidual  string
	// ParseLimit 是 layout_limit 这次拒绝具体触发的是哪个上限（section_total / aside_total /
	// component_repeat）；ParseRepair 记录这次做过哪种确定性修复（例如 layout_trim），
	// DroppedSections 是裁剪掉的区块数，ParseResidual 是「修复后仍被拒」的残留原因枚举。
	// 全部是闭集枚举或我们自己的计数，不含模型正文、模型给出的 id 或请求内容。
	ParseLimit string
	// ParseLimitComponent 只在 component_repeat 时有值：哪个组件重复超限（受控目录里的组件 ID）。
	ParseLimitComponent string
	ParseRepair         string
	DroppedSections     int
	ParseResidual       string
	Routes              string
	// Transport 是本次生成里每次实际请求尝试的传输形态摘要（脱敏：只有路由序号、
	// 形态枚举与块数/首块耗时这类数字，不含正文、凭证或思考内容）。
	// 它要能分开四种情况：没拿到响应、上游拒收、JSON 回退（不支持流式）、SSE 零块或有块。
	Transport string
}

// logArgs 把诊断摊成 slog 的键值对；nil 诊断返回空，调用方可以无条件拼接。
func (d *overviewFailureDiagnostics) logArgs() []any {
	if d == nil {
		return nil
	}
	args := []any{
		"stage", d.Stage,
		"reason", d.Reason,
		"duration_ms", d.DurationMS,
		"budget_ms", d.BudgetMS,
		"route_budget_ms", d.RouteBudgetMS,
		"input_bytes", d.InputBytes,
		"input_items", d.InputItems,
		"input_checkins", d.InputCheckins,
		"input_routine", d.InputRoutine,
		"input_messages", d.InputMessages,
		"output_bytes", d.OutputBytes,
	}
	if d.ErrorKind != "" {
		args = append(args, "error_kind", d.ErrorKind)
	}
	if d.HTTPStatus > 0 {
		args = append(args, "http_status", d.HTTPStatus)
	}
	if d.ProviderReason != "" {
		args = append(args, "provider_reason", d.ProviderReason)
	}
	if d.ProviderParam != "" {
		args = append(args, "provider_param", d.ProviderParam)
	}
	if d.Transport != "" {
		args = append(args, "transport_attempts", d.Transport)
	}
	if d.TimeoutSurface != "" {
		args = append(args, "timeout_surface", d.TimeoutSurface)
	}
	if d.InputTrim != "" {
		args = append(args, "input_trim", d.InputTrim)
	}
	if d.ParseKind != "" {
		args = append(args, "parse_kind", d.ParseKind)
	}
	if d.ParseDetail != "" {
		args = append(args, "parse_detail", d.ParseDetail)
	}
	if d.FinishReason != "" {
		args = append(args, "finish_reason", d.FinishReason)
	}
	if d.ParseRecovered {
		args = append(args, "parse_recovered", true)
	}
	if d.TrimmedItems > 0 {
		args = append(args, "trimmed_items", d.TrimmedItems)
	}
	if d.ParseRetry != "" {
		args = append(args, "parse_retry", d.ParseRetry)
	}
	if d.ParseLimit != "" {
		args = append(args, "parse_limit", d.ParseLimit)
	}
	if d.ParseLimitComponent != "" {
		args = append(args, "parse_limit_component", d.ParseLimitComponent)
	}
	if d.ParseRepair != "" {
		args = append(args, "parse_repair", d.ParseRepair)
	}
	if d.DroppedSections > 0 {
		args = append(args, "dropped_sections", d.DroppedSections)
	}
	if d.ParseResidual != "" {
		args = append(args, "parse_residual", d.ParseResidual)
	}
	if d.RetryKind != "" {
		args = append(args, "retry_parse_kind", d.RetryKind)
	}
	if d.RetryLimit != "" {
		args = append(args, "retry_limit", d.RetryLimit)
	}
	if d.RetryLimitComp != "" {
		args = append(args, "retry_limit_component", d.RetryLimitComp)
	}
	if d.RetryRepair != "" {
		args = append(args, "retry_repair", d.RetryRepair)
	}
	if d.RetryDropped > 0 {
		args = append(args, "retry_dropped_sections", d.RetryDropped)
	}
	if d.RetryResidual != "" {
		args = append(args, "retry_residual", d.RetryResidual)
	}
	if d.Routes != "" {
		args = append(args, "routes", d.Routes)
	}
	return args
}

// recordParseRepair 记录一次确定性裁剪的尝试结果：Repair 是修复类型、DroppedSections 是
// 裁剪掉的区块数、ResidualKind 是「裁剪后仍被拒」的残留原因。三者都是闭集枚举或我们自己的
// 计数，不含模型正文，也不改变任何成功/失败判定；没有尝试过修复时全部为空/零。
func (d *overviewFailureDiagnostics) recordParseRepair(recovery overview.ParseRecovery) {
	if d == nil {
		return
	}
	d.ParseRepair = recovery.Repair
	d.DroppedSections = recovery.DroppedSections
	d.ParseResidual = recovery.ResidualKind
	// 降级成功同样要能指认是哪条上限：否则线上只看到 layout_trim + dropped_sections=N，
	// 还是分不清超的是总块数、右栏还是某个组件重复。
	d.ParseLimit = recovery.Limit
	d.ParseLimitComponent = recovery.LimitComponent
}

// stop 记录从生成开始到失败为止的耗时；失败路径必须在返回错误前调用它。
func (d *overviewFailureDiagnostics) stop(started time.Time) *overviewFailureDiagnostics {
	if d == nil {
		return nil
	}
	d.DurationMS = int(time.Since(started).Milliseconds())
	if d.DurationMS < 0 {
		d.DurationMS = 0
	}
	return d
}

type overviewGenerationError struct {
	code string
	err  error
	diag *overviewFailureDiagnostics
}

func (e *overviewGenerationError) Error() string { return e.err.Error() }
func (e *overviewGenerationError) Unwrap() error { return e.err }

func overviewErrorCode(err error) string {
	var genErr *overviewGenerationError
	if errors.As(err, &genErr) {
		return genErr.code
	}
	return overviewErrorModel
}

// overviewFailureDiagnosticsOf 取出失败附带的诊断；没有诊断时返回 nil。
func overviewFailureDiagnosticsOf(err error) *overviewFailureDiagnostics {
	var genErr *overviewGenerationError
	if errors.As(err, &genErr) {
		return genErr.diag
	}
	return nil
}

// 诊断只写安全枚举与指标，绝不写原始异常文本：上游异常里可能整段回显模型输出、
// 请求正文或凭据，落盘后无法回收。需要区分具体失败点时，用下面的闭集枚举表达。
const (
	overviewKindUnknown     = "unknown"
	overviewKindTimeout     = "timeout"
	overviewKindCancelled   = "cancelled"
	overviewKindStreamCut   = "stream_cut"
	overviewKindConnection  = "connection"
	overviewKindHTTPStatus  = "http_status"
	overviewKindProviderErr = "provider_error"
	overviewKindRouteWarn   = "route_unavailable"
	overviewKindStorage     = "storage"
	// overviewKindRouteCapacity 表示这条路由因上下文容量被跳过或判超限（发请求前拒绝，或上游
	// 明确报上下文过长）。它和超时、HTTP 400 拒收是不同性质，不能再混进 unknown。
	overviewKindRouteCapacity = "route_capacity"
	// overviewKindRouteCredential 表示这条路由的模型订阅凭据不可用（未连接/需重新连接/刷新失败），
	// 请求根本没发出去；生产上若出现，应去修凭据而不是重试或加预算。
	overviewKindRouteCredential = "route_credential"

	// 超时口径：error_kind=timeout 只说明「请求阶段没拿到响应」，
	// 但「单条路由到期后还有预算可切路由」与「总预算已经耗尽、failover 无从下手」
	// 是完全不同的两类问题。分开记，才能判断该改单请求上限还是该改预算分配。
	overviewTimeoutSurfaceRoute  = "route"
	overviewTimeoutSurfaceBudget = "budget"
)

// finish_reason 只落白名单枚举：这个字段来自上游，可能被塞进任意文本（甚至回显请求内容），
// 原样落日志会绕过「日志只含安全分类」的约束。陌生值一律归到 other。
const (
	overviewFinishStop          = "stop"
	overviewFinishLength        = "length"
	overviewFinishToolCalls     = "tool_calls"
	overviewFinishContentFilter = "content_filter"
	overviewFinishOther         = "other"
)

// normalizeOverviewFinishReason 把上游 finish_reason 归一成上面的闭集；空值返回空串表示不记录。
func normalizeOverviewFinishReason(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "stop", "end_turn", "stop_sequence", "completed", "eos", "finished":
		return overviewFinishStop
	// max_tokens / max_output_tokens 与 length 同义：都是被输出上限截断。
	case "length", "max_tokens", "max_output_tokens", "finish_length":
		return overviewFinishLength
	case "tool_calls", "tool_use", "function_call":
		return overviewFinishToolCalls
	case "content_filter", "safety", "blocked":
		return overviewFinishContentFilter
	}
	return overviewFinishOther
}

// overviewProviderErrorKind 把一次模型调用错误归到安全枚举，同时给出 HTTP 状态码（若有）。
func overviewProviderErrorKind(err error) (string, int) {
	if err == nil {
		return overviewKindUnknown, 0
	}
	var apiErr *modelclient.APIError
	if errors.As(err, &apiErr) {
		return overviewKindHTTPStatus, apiErr.StatusCode
	}
	switch {
	// 容量与凭据失败要单独归类：它们和「上游拒收」「超时」需要完全不同的处理，
	// 以前都掉进 unknown，生产上无法区分「grok 路由被容量跳过」与真正的未知错误。
	case errors.Is(err, ErrRouteContextCapacityExceeded), errors.Is(err, ErrRouteContextCapacityUnknown):
		return overviewKindRouteCapacity, 0
	case errors.Is(err, modelauth.ErrNotConnected), errors.Is(err, modelauth.ErrReauthRequired),
		errors.Is(err, modelauth.ErrUnavailable), errors.Is(err, modelauth.ErrCredentialRefresh):
		return overviewKindRouteCredential, 0
	case isTimeoutRunError(err):
		return overviewKindTimeout, 0
	case errors.Is(err, context.Canceled):
		return overviewKindCancelled, 0
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return overviewKindStreamCut, 0
	case isNetworkRunError(err):
		return overviewKindConnection, 0
	case errors.Is(err, modelclient.ErrMalformedResponse), errors.Is(err, modelclient.ErrEmptyResponse):
		return overviewKindProviderErr, 0
	case errors.Is(err, modelclient.ErrResponseTooLarge):
		return overviewKindProviderErr, 0
	}
	return overviewKindUnknown, 0
}

// overviewRouteFailureChain 把多路由失败链摊平成可归因的一行：路由序号、模型、provider 与失败枚举。
// 每段只含枚举，不含上游错误正文。
func overviewRouteFailureChain(err error) string {
	var multiRouteErr *MultiRouteError
	if !errors.As(err, &multiRouteErr) || len(multiRouteErr.Entries) == 0 {
		return ""
	}
	parts := make([]string, 0, len(multiRouteErr.Entries))
	for _, entry := range multiRouteErr.Entries {
		parts = append(parts, overviewRouteFailureEntry(entry))
	}
	return strings.Join(parts, " | ")
}

// overviewRouteFailureEntry 把一条路由失败摊成安全枚举。
//
// 除了失败种类与状态码，还追加上游给出的归因类别与白名单参数名：
// 「哪条路由拒收」与「拒收的原因类别」缺一不可——只看状态码无法区分
// 「这条路由不支持结构化输出」和「上下文超长」。两者都只落枚举。
func overviewRouteFailureEntry(entry RouteFailureEntry) string {
	name := strings.TrimSpace(entry.Model)
	if name == "" {
		name = entry.RouteID.String()
	}
	kind, status := overviewProviderErrorKind(entry.Err)
	part := fmt.Sprintf("route#%d %s (%s): %s", entry.RouteIndex, name, entry.Provider, kind)
	if status > 0 {
		part += fmt.Sprintf("=%d", status)
	}
	failure := modelclient.DescribeProviderFailure(entry.Err)
	if failure.Category != "" {
		part += ", provider_reason=" + string(failure.Category)
	}
	if failure.Param != "" {
		part += ", provider_param=" + failure.Param
	}
	return part
}

// runOverviewRefresh 周期性扫描所有工作区里事实有变化的项目，增量生成首页概要快照。
// 该任务不创建 Turn/Attempt、不向卡片或聊天写入任何内容，也不修改卡片状态与未读。
func (d *Dispatcher) runOverviewRefresh(ctx context.Context) {
	delay := d.overviewRefreshEvery
	// 启动后先等一轮，避免与迁移后的首轮调度抢占资源。
	timer := time.NewTimer(time.Duration(min(int64(delay), int64(15*time.Second))))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		d.refreshOverviews(ctx)
		timer.Reset(d.overviewRefreshEvery)
	}
}

func (d *Dispatcher) refreshOverviews(ctx context.Context) {
	workspaceIDs, err := d.store.ListWorkspaceIDs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			d.logger.Error("List overview workspaces failed", "error", err)
		}
		return
	}
	for _, workspaceID := range workspaceIDs {
		if ctx.Err() != nil {
			return
		}
		settings, err := d.store.GetAgentSettings(ctx, workspaceID)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			if ctx.Err() == nil {
				d.logger.Error("Load overview model settings failed", "workspace_id", workspaceID, "error", err)
			}
			continue
		}
		if !runnableAgentSettings(settings) {
			continue
		}
		projects, err := d.store.ListOverviewProjects(ctx, workspaceID)
		if err != nil {
			if ctx.Err() == nil {
				d.logger.Error("List overview projects failed", "workspace_id", workspaceID, "error", err)
			}
			continue
		}
		for _, project := range projects {
			if ctx.Err() != nil {
				return
			}
			failures, err := d.refreshProjectOverview(ctx, workspaceID, project.ID, settings)
			if err == nil {
				continue
			}
			if ctx.Err() != nil {
				// 扫描被取消（容器重启、优雅停机、上层取消）时旧实现直接 continue：
				// 失败状态可能已经写库，但这次尝试不留任何日志，于是「连续失败计数 +1
				// 却查不到对应记录」。这里补一条 Info，字段仍只用安全枚举与规模数字。
				args := []any{
					"workspace_id", workspaceID,
					"project_id", project.ID,
					"error_code", overviewErrorCode(err),
					"consecutive_failures", failures,
					"interrupted", true,
				}
				d.logger.Info("Refresh project overview interrupted",
					append(args, overviewFailureDiagnosticsOf(err).logArgs()...)...)
				continue
			}
			summary := publicRunError(err)
			// 失败日志必须自带归因：公开摘要只有一句话，原始错误、错误码、阶段、耗时、
			// 输入输出规模与所用路由/模型都放进同一行的结构化字段里。
			args := []any{
				"workspace_id", workspaceID,
				"project_id", project.ID,
				"error", summary,
				"error_code", overviewErrorCode(err),
			}
			args = append(args, overviewFailureDiagnosticsOf(err).logArgs()...)
			if failures > 1 {
				// 同一条连续失败只在第一次尝试时告警；退避期内的重复失败降级为 Info，
				// 避免一条长期失败路径每轮都刷一条 WARN。
				d.logger.Info("Refresh project overview still failing",
					append(args, "consecutive_failures", failures)...)
				continue
			}
			d.logger.Warn("Refresh project overview failed", args...)
		}
	}
}

// refreshProjectOverview 在项目级互斥锁内检查事实指纹并按需生成概要，
// 保证同一项目的并发刷新只有一个实例/请求真正调用模型。
// 返回值为本次尝试之后的连续失败次数（没有真正发起生成时为 0），供上层做退避观测与日志降噪。
func (d *Dispatcher) refreshProjectOverview(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
	settings store.AgentSettings,
) (int, error) {
	var failures int
	err := d.store.WithProjectOverviewLock(ctx, workspaceID, projectID, func(ctx context.Context, session store.OverviewSession) error {
		source, err := session.LoadSource(ctx)
		if err != nil {
			return err
		}
		snapshot, err := session.GetSnapshot(ctx)
		if err != nil {
			return err
		}
		fingerprint := overview.FingerprintSource(source)
		state := overview.Evaluate(snapshot, fingerprint, true, time.Now())
		if !state.Refreshing {
			// 无变化或仍在失败退避窗口内：不调用模型。
			return nil
		}
		// 手动刷新可能已经先抢到租约：自动扫描这时必须让路，避免同一项目并发调用模型。
		claimed, err := d.store.ClaimProjectOverviewAttempt(ctx, workspaceID, projectID, overview.AttemptLease)
		if err != nil {
			return err
		}
		if !claimed {
			return nil
		}
		failures, err = d.generateProjectOverview(ctx, workspaceID, projectID, settings, session, source, snapshot, fingerprint)
		return err
	})
	return failures, err
}

// generateProjectOverview 生成并落库一次概要：成功写新快照并清空租约，
// 失败记录一次失败尝试用于退避。手动刷新与自动刷新共用这段逻辑，
// 两者的区别只在「谁决定要不要生成、要不要看事实指纹与失败退避」。
func (d *Dispatcher) generateProjectOverview(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
	settings store.AgentSettings,
	session store.OverviewSession,
	source store.ProjectOverviewSource,
	snapshot store.ProjectOverviewSnapshot,
	fingerprint string,
) (int, error) {
	facts := overview.BuildFacts(source)
	stored, recovery, err := d.generateOverviewSummary(ctx, workspaceID, settings, source, facts, overview.PreviousStored(snapshot))
	if err != nil {
		code := overviewErrorCode(err)
		count, saveErr := session.SaveFailure(ctx, fingerprint, code)
		if saveErr != nil {
			d.logger.Error("Save overview failure state failed",
				"workspace_id", workspaceID, "project_id", projectID, "error", saveErr)
			return 0, err
		}
		return count, err
	}
	layout := overview.StoredLayout{
		Version: overview.LayoutVersion,
		// 记录本次使用的版式主题，回看时能解释某天首页为什么换了排布。
		Theme:    overview.LayoutThemeForDay(projectID, time.Now()).ID,
		Intro:    stored.Intro,
		Sections: stored.Sections,
		Aside:    stored.Aside,
		// 判断随布局快照一起落库：重读后由渲染层按当时真实条目重新解析证据。
		Assessment: stored.Assessment,
	}
	if err := session.SaveResult(ctx, fingerprint, stored.Summary, stored.Items, stored.RoutineNotes, layout); err != nil {
		// 落库失败与模型无关：单独标记 storage_error，便于区分数据库问题和模型问题。
		return 0, &overviewGenerationError{
			code: overviewErrorStorage,
			err:  fmt.Errorf("save overview snapshot: %w", err),
			diag: &overviewFailureDiagnostics{
				Stage:     overviewStageStore,
				Reason:    overviewReasonSaveSnapshot,
				ErrorKind: overviewKindStorage,
			},
		}
	}
	if recovery != nil && !recovery.ParseRecovered && recovery.Transport != "" {
		// 成功路径也要留下一次传输形态：这既是「刷新确实成功过」的直接证据，
		// 也是判断「上游在出结果之前有没有在出字节」的正样本。每个项目每次生成只一行。
		args := []any{"workspace_id", workspaceID, "project_id", projectID}
		args = append(args, recovery.logArgs()...)
		d.logger.Info("Overview generation transport observed", args...)
	}
	if recovery != nil && recovery.ParseRecovered {
		// 兼容降级救回了一次输出：这是值得观测的异常成功，记一条 Info（不含任何原始文本），
		// 普通成功不会走到这里，所以不会给正常路径增加日志。
		args := []any{"workspace_id", workspaceID, "project_id", projectID}
		args = append(args, recovery.logArgs()...)
		d.logger.Info("Refresh project overview recovered incompatible output", args...)
	}
	return 0, nil
}

// overviewGenerationBudget 返回单次概要生成的预算；测试可注入更短的预算。
func (d *Dispatcher) overviewGenerationBudget() time.Duration {
	if d != nil && d.overviewTimeout > 0 {
		return d.overviewTimeout
	}
	return overviewGenerationTimeout
}

// overviewRouteBudget 返回概要生成时单条模型路由的请求上限。
//
// 它由总预算推导，而不是固定用法：一条路由最多只许用掉一半预算，
// 这样无论预算被配置成多少，第二条候选路由都一定还有时间接上。
// 同时不超过 overviewRouteTimeout，避免单条路由在长预算下长时间挂住。
func (d *Dispatcher) overviewRouteBudget() time.Duration {
	route := d.overviewGenerationBudget() / 2
	if route > overviewRouteTimeout || route <= 0 {
		route = overviewRouteTimeout
	}
	return route
}

// generateOverviewSummary 使用与内置 Agent 相同的路由配置与 failover，但只做一次无工具的结构化调用。
// 返回值里的第二项只在「兼容降级确实救回了一份输出」时非 nil，用于在成功路径上记录该事件；
// 普通成功时必须是 nil，避免正常路径产生日志。失败细节仍随 error 携带。
func (d *Dispatcher) generateOverviewSummary(
	ctx context.Context,
	workspaceID uuid.UUID,
	settings store.AgentSettings,
	source store.ProjectOverviewSource,
	facts []overview.Fact,
	previous overview.Stored,
) (overview.Stored, *overviewFailureDiagnostics, error) {
	budget := d.overviewGenerationBudget()
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	started := time.Now()
	// 诊断随失败一起返回：失败时把阶段、原因、耗时、输入输出规模与路由摊进日志，替换掉过去
	// 「只有一句公开摘要、原始 err 被丢弃」的不可归因状态。
	diag := &overviewFailureDiagnostics{
		BudgetMS:      int(budget / time.Millisecond),
		RouteBudgetMS: int(d.overviewRouteBudget() / time.Millisecond),
	}

	input := overview.BuildModelInput(source, facts, previous, time.Now())
	// 输入体积上界：体积越大，单次结构化生成的耗时越长、越容易跑满整条预算。
	// 这里只按优先级裁剪可选内容，组件规格、限制表、指标键与校验语义一律不动。
	capped, trim := overview.CapModelInput(input, overview.MaxModelInputBytes)
	input = capped
	if trim.Applied {
		diag.InputTrim = fmt.Sprintf("before_bytes=%d,after_bytes=%d,messages=%d,checkins=%d,routine=%d,items=%d,previous=%d",
			trim.BytesBefore, trim.BytesAfter, trim.DroppedMessages, trim.DroppedCheckins,
			trim.DroppedRoutine, trim.DroppedItems, trim.DroppedPrevious)
		if trim.StillOverBudget {
			diag.InputTrim += ",still_over_budget"
		}
	}
	diag.InputItems = len(input.Items)
	diag.InputCheckins = len(input.Checkins)
	diag.InputRoutine = len(input.Routine)
	diag.InputMessages = len(input.ContextMessages)
	payload, err := json.Marshal(input)
	if err != nil {
		// 输入序列化失败与「模型输出不合规」是两类故障：前者说明我们的数据结构出了问题，
		// 后者说明模型没按约定作答。落库错误码分开，日志只在阶段与枚举里体现。
		diag.Stage = overviewStageInput
		diag.Reason = overviewReasonMarshalInput
		diag.ErrorKind = overviewKindUnknown
		return overview.Stored{}, nil, &overviewGenerationError{
			code: overviewErrorInput,
			err:  fmt.Errorf("marshal overview input: %w", err),
			diag: diag.stop(started),
		}
	}
	diag.InputBytes = len(payload)
	llm, err := newADKRouteModel(d.runner.model, d.runner.modelAuth, d.store, workspaceID, settings.Routes)
	if err != nil {
		diag.Stage = overviewStageRoute
		diag.Reason = overviewReasonNoRoute
		diag.ErrorKind = overviewKindRouteWarn
		return overview.Stored{}, nil, &overviewGenerationError{code: overviewErrorModel, err: err, diag: diag.stop(started)}
	}
	// 后台生成不能沿用「回复」策略（单路由 120s + 同路由重试 2 次）；
	// 单条路由一个远小于总预算的请求上限、且不重试，才留得下 failover 的余量。
	llm = llm.withSingleAttemptProfile(d.overviewRouteBudget())
	// 后台生成改走流式：只为能观测「上游在出结果之前有没有在出字节」。
	// 增量不转发给任何人，正文仍按聚合结果做同一套严格校验。
	llm = llm.withStreamingBackground()
	// 输出 schema 带上本轮真实条目 id 的枚举：把「只有真实 id 才可引用」和「items 改写清单
	// 只收事实/消息条目」这两条校验规则投影到模型被强约束的契约上（提示词只是建议）。
	outputSchema := overview.OverviewOutputSchemaForInput(input)
	request := overviewCompletionRequest(payload, outputSchema, overview.OverviewSystemPrompt)
	raw, finishReason, streamErr := consumeOverviewCompletion(ctx, llm, request, diag, started)
	if streamErr != nil {
		return overview.Stored{}, nil, streamErr
	}
	diag.OutputBytes = len(raw)
	diag.FinishReason = finishReason
	// 严格校验失败时只做有限的、有界的恢复，顺序固定：
	// 1) 先走既有的兼容降级（剥代码块/说明包装；items 改写清单超上限截到前 12 条）；
	//    布局超过硬上限时按确定性规则裁掉多余区块（主区截到上限、右栏截到上限、同一组件
	//    超出自身 max_sections 的重复块），再走同一套严格校验重新判定；
	// 2) 仍失败、且失败点属于闭集可纠正类（条目区块缺 item_ids、items 改写清单引用了
	//    不允许的 item_id，或布局超限裁剪后仍不合规）时，用一次带对应纠正说明的重试补回来。
	// 重试只针对这几类可确定性纠正的拒绝，不把上一版原始输出回喂模型，也不放宽任何校验；
	// 剩余预算不足一次完整生成就放弃重试，按首次拒绝记失败，绝不追加预算。
	stored, recovery, parseErr := overview.ParseModelOutputFlexible(raw, source, facts)
	diag.recordParseRepair(recovery)
	if parseErr != nil {
		if retryReason := overview.RetryReasonAfterRejection(parseErr); retryReason != "" {
			if !overviewRetryBudgetAllows(ctx) {
				diag.ParseRetry = retryReason + ",retry_skipped_budget"
			} else {
				// 先给「触发重试的那次拒绝」留一份独立证据，再让第二次解析覆盖主字段。
				diag.RetryKind = overview.ParseFailureKindOf(parseErr)
				diag.RetryLimit = overview.ParseLimitSurface(parseErr)
				diag.RetryLimitComp = overview.ParseLimitComponent(parseErr)
				diag.RetryRepair = diag.ParseRepair
				diag.RetryDropped = diag.DroppedSections
				diag.RetryResidual = diag.ParseResidual
				diag.ParseRetry = retryReason
				retriedRaw, retriedFinish, retryErr := consumeOverviewCompletion(ctx, llm, overviewRetryRequest(request, outputSchema, retryReason), diag, started)
				if retryErr != nil {
					diag.ParseRetry = retryReason + ",retry_failed"
					return overview.Stored{}, nil, retryErr
				}
				raw = retriedRaw
				finishReason = retriedFinish
				diag.OutputBytes = len(raw)
				diag.FinishReason = finishReason
				stored, recovery, parseErr = overview.ParseModelOutputFlexible(raw, source, facts)
				diag.recordParseRepair(recovery)
				if parseErr == nil {
					diag.ParseRetry = retryReason + ",retry_recovered"
				} else {
					diag.ParseRetry = retryReason + ",retry_rejected"
				}
			}
		}
	}
	if parseErr != nil {
		diag.Transport = transportObservationSummary(llm.lastTransportObservations())
		diag.Stage = overviewStageParse
		diag.ParseKind = overview.ParseFailureKindOf(parseErr)
		diag.ParseDetail = overview.ParseFailureDetail(parseErr)
		diag.ParseLimit = overview.ParseLimitSurface(parseErr)
		diag.ParseLimitComponent = overview.ParseLimitComponent(parseErr)
		switch {
		// 归一后的 length 覆盖上游的 length / max_tokens：正文被输出上限截断，
		// 不是「模型写了不合规内容」，单独记录原因，避免与真正的不合规输出混为一谈。
		case finishReason == overviewFinishLength:
			diag.Reason = overviewReasonTruncated
		case strings.TrimSpace(raw) == "":
			diag.Reason = overviewReasonEmptyOutput
		case diag.ParseKind == overview.ParseFailureJSONInvalid,
			diag.ParseKind == overview.ParseFailureTrailingContent:
			diag.Reason = overviewReasonInvalidJSON
		default:
			diag.Reason = overviewReasonInvalidLayout
		}
		return overview.Stored{}, nil, &overviewGenerationError{
			code: overviewErrorInvalid,
			err:  parseErr,
			diag: diag.stop(started),
		}
	}
	if !recovery.Recovered() {
		// 普通成功不带降级诊断，但要把传输形态带回去：否则「这次成功是流式收到了块，
		// 还是走了 JSON 回退」就永远查不到，而这两种情况对超时策略的含义完全相反。
		diag.Transport = transportObservationSummary(llm.lastTransportObservations())
		if diag.Transport == "" {
			return stored, nil, nil
		}
		return stored, diag.stop(started), nil
	}
	// 降级救回/有界截断后成功也必须留下证据，不能当普通成功：否则生产上无法观测
	// 命中了哪种降级。这里只写枚举与规模（parse_kind 是降级类型，trimmed_items 是截断条数）。
	diag.Stage = overviewStageParse
	diag.Reason = overviewReasonRecoveredOutput
	diag.ParseKind = recovery.Kind
	diag.TrimmedItems = recovery.TrimmedItems
	diag.ParseRecovered = true
	return stored, diag.stop(started), nil
}

// consumeOverviewCompletion 消费一次概要生成请求：拼接增量正文、记录归一后的 finish_reason，
// 并把请求期失败整理成带诊断的生成错误。抽出来是为了让「严格校验被拒后的一次有界重试」
// 复用同一套传输观测与失败归因，而不是把这段错误映射复制第二份。
func consumeOverviewCompletion(
	ctx context.Context,
	llm *adkRouteModel,
	request *model.LLMRequest,
	diag *overviewFailureDiagnostics,
	started time.Time,
) (string, string, *overviewGenerationError) {
	var text strings.Builder
	var finishReason string
	for response, err := range llm.GenerateContent(ctx, request, false) {
		if err != nil {
			code := overviewErrorModel
			diag.Stage = overviewStageRequest
			diag.Reason = overviewReasonProviderError
			// 失败枚举同时写入 error_kind/http_status：原始异常正文一律不落盘，
			// 但这两个枚举足以区分超时、断流、连接失败与上游状态码。
			diag.ErrorKind, diag.HTTPStatus = overviewProviderErrorKind(err)
			// 状态码之外还要有归因类别：同样是 400，"这条路由不接受这个请求形态"
			// 与"上下文超长"需要完全不同的处理。类别与参数名都只取白名单枚举。
			if failure := modelclient.DescribeProviderFailure(err); failure.Category != "" {
				diag.ProviderReason = string(failure.Category)
				diag.ProviderParam = failure.Param
			}
			switch diag.ErrorKind {
			case overviewKindTimeout:
				code = overviewErrorTimeout
				diag.Reason = overviewReasonDeadline
				// 区分两种超时口径：外层预算已经到期（路由没机会 failover），
				// 与单条路由自身到期（预算还有余量）。生产 19:07:40Z 那次是预算耗尽。
				if ctx.Err() != nil {
					diag.TimeoutSurface = overviewTimeoutSurfaceBudget
				} else {
					diag.TimeoutSurface = overviewTimeoutSurfaceRoute
				}
			case overviewKindCancelled:
				diag.Reason = overviewReasonCancelled
			case overviewKindStreamCut:
				diag.Reason = overviewReasonStreamCut
			case overviewKindConnection:
				diag.Reason = overviewReasonConnection
			}
			// 每次实际尝试的传输形态：包括切路由之前那几路，只取最后一路会把前面「收到过块」
			// 这个关键证据抹掉。失败路径与成功路径都用同一份摘要。
			diag.Transport = transportObservationSummary(llm.lastTransportObservations())
			// 多路由失败链里每条路由的模型与 provider 都要落到日志，才能定位是哪个上游出的问题。
			diag.Routes = overviewRouteFailureChain(err)
			return "", "", &overviewGenerationError{code: code, err: err, diag: diag.stop(started)}
		}
		if response == nil {
			continue
		}
		if reason, ok := response.CustomMetadata[modelFinishReasonKey].(string); ok {
			// finish_reason 来自上游，原样落日志等于把一个自由文本字段带进"只含安全分类"的日志。
			// 这里归一成闭集枚举，陌生值一律 other。
			if normalized := normalizeOverviewFinishReason(reason); normalized != "" {
				finishReason = normalized
			}
		}
		if response.Content != nil {
			text.WriteString(textFromADKContent(response.Content))
		}
	}
	return text.String(), finishReason, nil
}

// overviewRetryMinRemaining 是一次有界重试至少需要的剩余预算。
//
// 取值依据（实测）：与线上同规模的概要生成单次完成要 63～90 秒，剩余预算不足 45 秒时
// 重试几乎必然在出结果之前被预算切断，那样只会把「模型输出不合规」变成「超时」，
// 归因反而更差。这里只决定「要不要重试」，不改变任何超时口径或预算大小。
const overviewRetryMinRemaining = 45 * time.Second

// overviewRetryBudgetAllows 判断当前预算是否还容得下一次完整重试。
func overviewRetryBudgetAllows(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	if !ok {
		return true
	}
	return time.Until(deadline) >= overviewRetryMinRemaining
}

// overviewCompletionRequest 构造一次概要生成请求：正文输入 + 输出契约 + 系统提示。
// 主请求与有界重试共用同一份 schema（它带着本轮真实条目 id 的枚举），只有系统提示不同；
// 抽成函数是为了让「发给模型的契约」可以被用例直接断言，而不是埋在生成流程里。
func overviewCompletionRequest(payload []byte, outputSchema map[string]any, systemPrompt string) *model.LLMRequest {
	return &model.LLMRequest{
		Config: &genai.GenerateContentConfig{
			ResponseMIMEType:   "application/json",
			ResponseJsonSchema: outputSchema,
			SystemInstruction:  genai.NewContentFromText(systemPrompt, genai.RoleUser),
		},
		Contents: []*genai.Content{genai.NewContentFromText(string(payload), genai.RoleUser)},
	}
}

// overviewRetryRequest 构造一次有界重试的请求：正文输入、输出 schema 与主区/右栏上限
// 完全不变（schema 沿用主请求那份收窄过 item id 枚举的版本），只在系统提示后追加与
// 拒绝原因对应的那段固定纠正说明。
// 刻意不把上一版不合规输出回喂模型：那会把不合规内容再带进上下文，还可能诱导照抄。
func overviewRetryRequest(base *model.LLMRequest, outputSchema map[string]any, retryReason string) *model.LLMRequest {
	if base == nil {
		return nil
	}
	instruction := overview.OverviewRetryInstructionFor(retryReason)
	if instruction == "" {
		return nil
	}
	if outputSchema == nil {
		outputSchema = overview.OverviewOutputSchema()
	}
	request := overviewCompletionRequest(nil, outputSchema, overview.OverviewSystemPrompt+" "+instruction)
	request.Contents = nil
	if base.Contents != nil {
		request.Contents = append([]*genai.Content(nil), base.Contents...)
	}
	return request
}
