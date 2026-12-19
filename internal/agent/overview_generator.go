package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/uvwt/CycleDock/internal/agentconfig"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/store"
)

// defaultOverviewRefreshEvery 是首页概要后台扫描的默认节奏；事实指纹没变时不调用模型。
const defaultOverviewRefreshEvery = 60 * time.Second

// overviewGenerationTimeout 是单次概要生成的硬预算。它不能比内置模型单请求上限更短：
// 概要生成与内置 Agent 共用同一条模型路由，路由自身的请求上限是 agentconfig.DefaultModelRequestTimeout，
// 外层预算比它更短时，本来能在 30 秒以上正常完成的结构化生成会被一律判成超时。
const overviewGenerationTimeout = agentconfig.DefaultModelRequestTimeout + 10*time.Second

// 概要生成失败的错误码，落到快照表用于前端区分失败原因与退避。
const (
	overviewErrorModel   = "model_error"
	overviewErrorInvalid = "invalid_output"
	overviewErrorTimeout = "timeout"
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
)

// overviewFailureDiagnostics 是一次失败的可归因快照：只记录阶段、原因、耗时、
// 输入输出规模与所用路由/模型。它绝不包含完整 prompt、附件正文、密钥、Token 或 Cookie。
type overviewFailureDiagnostics struct {
	Stage         string
	Reason        string
	DurationMS    int
	BudgetMS      int
	InputBytes    int
	InputItems    int
	InputCheckins int
	InputRoutine  int
	InputMessages int
	OutputBytes   int
	OutputHead    string
	FinishReason  string
	Routes        string
	RawError      string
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
		"input_bytes", d.InputBytes,
		"input_items", d.InputItems,
		"input_checkins", d.InputCheckins,
		"input_routine", d.InputRoutine,
		"input_messages", d.InputMessages,
		"output_bytes", d.OutputBytes,
	}
	if d.OutputHead != "" {
		args = append(args, "output_head", d.OutputHead)
	}
	if d.FinishReason != "" {
		args = append(args, "finish_reason", d.FinishReason)
	}
	if d.Routes != "" {
		args = append(args, "routes", d.Routes)
	}
	if d.RawError != "" {
		args = append(args, "raw_error", d.RawError)
	}
	return args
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

// 诊断文本会在进日志前脱敏并截断：即使上游把凭据或请求头写进错误正文，也不会落盘。
var overviewDiagnosticRedactors = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{pattern: regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]{8,}`), replacement: "Bearer [redacted]"},
	{pattern: regexp.MustCompile(`sk-[A-Za-z0-9_-]{8,}`), replacement: "sk-[redacted]"},
	{
		// 值必须像一段凭据（≥12 位且不含方括号），这样已经替换出来的 [redacted]
		// 和 "Bearer" 这类单词不会被再吞一遍，日志里不会堆成一串占位符。
		pattern:     regexp.MustCompile(`(?i)((?:api[_-]?key|access[_-]?token|refresh[_-]?token|authorization|cookie|set-cookie)\s*[=:]\s*)([A-Za-z0-9._~+/=%-]{12,})`),
		replacement: "${1}[redacted]",
	},
	{pattern: regexp.MustCompile(`(?i)("?(?:api[_-]?key|token|secret|password)"?\s*:\s*")[^"]{4,}`), replacement: "${1}[redacted]"},
}

// overviewDiagnosticText 归一化、脱敏并截断一段诊断文本，供日志使用。
func overviewDiagnosticText(text string, limit int) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	for _, redactor := range overviewDiagnosticRedactors {
		trimmed = redactor.pattern.ReplaceAllString(trimmed, redactor.replacement)
	}
	trimmed = strings.Join(strings.Fields(trimmed), " ")
	runes := []rune(trimmed)
	if limit > 0 && len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return string(runes)
}

// overviewRouteFailureChain 把多路由失败链摊平成可归因的一行：路由序号、模型、provider 与各自原始错误。
func overviewRouteFailureChain(err error) string {
	var multiRouteErr *MultiRouteError
	if !errors.As(err, &multiRouteErr) || len(multiRouteErr.Entries) == 0 {
		return ""
	}
	parts := make([]string, 0, len(multiRouteErr.Entries))
	for _, entry := range multiRouteErr.Entries {
		name := strings.TrimSpace(entry.Model)
		if name == "" {
			name = entry.RouteID.String()
		}
		parts = append(parts, fmt.Sprintf("route#%d %s (%s): %s",
			entry.RouteIndex, name, entry.Provider, overviewDiagnosticText(errorText(entry.Err), 220)))
	}
	return strings.Join(parts, " | ")
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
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
			if err == nil || ctx.Err() != nil {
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
		facts := overview.BuildFacts(source)
		stored, err := d.generateOverviewSummary(ctx, workspaceID, settings, source, facts, overview.PreviousStored(snapshot))
		if err != nil {
			code := overviewErrorCode(err)
			count, saveErr := session.SaveFailure(ctx, fingerprint, code)
			if saveErr != nil {
				d.logger.Error("Save overview failure state failed",
					"workspace_id", workspaceID, "project_id", projectID, "error", saveErr)
			} else {
				failures = count
			}
			return err
		}
		layout := overview.StoredLayout{
			Version: overview.LayoutVersion,
			// 记录本次使用的版式主题，回看时能解释某天首页为什么换了排布。
			Theme:    overview.LayoutThemeForDay(projectID, time.Now()).ID,
			Intro:    stored.Intro,
			Sections: stored.Sections,
			Aside:    stored.Aside,
		}
		if err := session.SaveResult(ctx, fingerprint, stored.Summary, stored.Items, stored.RoutineNotes, layout); err != nil {
			// 落库失败与模型无关：单独标记 storage_error，日志里带原始错误便于区分数据库问题和模型问题。
			return &overviewGenerationError{
				code: overviewErrorStorage,
				err:  fmt.Errorf("save overview snapshot: %w", err),
				diag: &overviewFailureDiagnostics{
					Stage:    overviewStageStore,
					Reason:   overviewReasonSaveSnapshot,
					RawError: overviewDiagnosticText(errorText(err), 600),
				},
			}
		}
		return nil
	})
	return failures, err
}

// overviewGenerationBudget 返回单次概要生成的预算；测试可注入更短的预算。
func (d *Dispatcher) overviewGenerationBudget() time.Duration {
	if d != nil && d.overviewTimeout > 0 {
		return d.overviewTimeout
	}
	return overviewGenerationTimeout
}

// generateOverviewSummary 使用与内置 Agent 相同的路由配置与 failover，但只做一次无工具的结构化调用。
func (d *Dispatcher) generateOverviewSummary(
	ctx context.Context,
	workspaceID uuid.UUID,
	settings store.AgentSettings,
	source store.ProjectOverviewSource,
	facts []overview.Fact,
	previous overview.Stored,
) (overview.Stored, error) {
	budget := d.overviewGenerationBudget()
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	started := time.Now()
	// 诊断随失败一起返回：失败时把阶段、原因、耗时、输入输出规模与路由摊进日志，替换掉过去
	// 「只有一句公开摘要、原始 err 被丢弃」的不可归因状态。
	diag := &overviewFailureDiagnostics{BudgetMS: int(budget / time.Millisecond)}

	input := overview.BuildModelInput(source, facts, previous, time.Now())
	diag.InputItems = len(input.Items)
	diag.InputCheckins = len(input.Checkins)
	diag.InputRoutine = len(input.Routine)
	diag.InputMessages = len(input.ContextMessages)
	payload, err := json.Marshal(input)
	if err != nil {
		diag.Stage = overviewStageInput
		diag.Reason = overviewReasonMarshalInput
		diag.RawError = overviewDiagnosticText(errorText(err), 600)
		return overview.Stored{}, &overviewGenerationError{
			code: overviewErrorInvalid,
			err:  fmt.Errorf("marshal overview input: %w", err),
			diag: diag.stop(started),
		}
	}
	diag.InputBytes = len(payload)
	llm, err := newADKRouteModel(d.runner.model, d.runner.modelAuth, d.store, workspaceID, settings.Routes)
	if err != nil {
		diag.Stage = overviewStageRoute
		diag.Reason = overviewReasonNoRoute
		diag.RawError = overviewDiagnosticText(errorText(err), 600)
		return overview.Stored{}, &overviewGenerationError{code: overviewErrorModel, err: err, diag: diag.stop(started)}
	}
	request := &model.LLMRequest{
		Config: &genai.GenerateContentConfig{
			ResponseMIMEType:   "application/json",
			ResponseJsonSchema: overview.OverviewOutputSchema(),
			SystemInstruction:  genai.NewContentFromText(overview.OverviewSystemPrompt, genai.RoleUser),
		},
		Contents: []*genai.Content{genai.NewContentFromText(string(payload), genai.RoleUser)},
	}
	var text strings.Builder
	var finishReason string
	for response, err := range llm.GenerateContent(ctx, request, false) {
		if err != nil {
			code := overviewErrorModel
			diag.Stage = overviewStageRequest
			diag.Reason = overviewReasonProviderError
			// 请求级超时也算超时：既包括外层预算到期，也包括单条路由自己的请求上限先到。
			switch {
			case isTimeoutRunError(err):
				code = overviewErrorTimeout
				diag.Reason = overviewReasonDeadline
			case errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled:
				diag.Reason = overviewReasonCancelled
			case errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF):
				diag.Reason = overviewReasonStreamCut
			case isNetworkRunError(err):
				diag.Reason = overviewReasonConnection
			}
			// 多路由失败链里每条路由的模型、provider 与原始错误都要落到日志，才能定位是哪个上游出的问题。
			diag.Routes = overviewRouteFailureChain(err)
			diag.RawError = overviewDiagnosticText(errorText(err), 600)
			return overview.Stored{}, &overviewGenerationError{code: code, err: err, diag: diag.stop(started)}
		}
		if response == nil {
			continue
		}
		if reason, ok := response.CustomMetadata[modelFinishReasonKey].(string); ok && strings.TrimSpace(reason) != "" {
			finalReason := strings.TrimSpace(reason)
			finishReason = finalReason
		}
		if response.Content != nil {
			text.WriteString(textFromADKContent(response.Content))
		}
	}
	raw := text.String()
	diag.OutputBytes = len(raw)
	diag.FinishReason = finishReason
	stored, parseErr := overview.ParseModelOutput(raw, source, facts)
	if parseErr != nil {
		diag.Stage = overviewStageParse
		diag.OutputHead = overviewDiagnosticText(raw, 160)
		diag.RawError = overviewDiagnosticText(errorText(parseErr), 600)
		switch {
		// 上游给了 length / max_tokens 说明正文被输出上限截断：这不是「模型写了不合规内容」，
		// 单独记录原因，避免把它和真正的不合规输出混为一谈。
		case finishReason == "length" || finishReason == "max_tokens":
			diag.Reason = overviewReasonTruncated
		case strings.TrimSpace(raw) == "":
			diag.Reason = overviewReasonEmptyOutput
		case strings.Contains(parseErr.Error(), "invalid overview JSON"),
			strings.Contains(parseErr.Error(), "unexpected trailing overview content"):
			diag.Reason = overviewReasonInvalidJSON
		default:
			diag.Reason = overviewReasonInvalidLayout
		}
		return overview.Stored{}, &overviewGenerationError{
			code: overviewErrorInvalid,
			err:  parseErr,
			diag: diag.stop(started),
		}
	}
	return stored, nil
}
