package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/store"
)

// defaultOverviewRefreshEvery 是首页概要后台扫描的默认节奏；事实指纹没变时不调用模型。
const defaultOverviewRefreshEvery = 60 * time.Second

const overviewGenerationTimeout = 30 * time.Second

// 概要生成失败的错误码，落到快照表用于前端区分失败原因与退避。
const (
	overviewErrorModel   = "model_error"
	overviewErrorInvalid = "invalid_output"
	overviewErrorTimeout = "timeout"
)

type overviewGenerationError struct {
	code string
	err  error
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
			if err := d.refreshProjectOverview(ctx, workspaceID, project.ID, settings); err != nil && ctx.Err() == nil {
				d.logger.Warn("Refresh project overview failed",
					"workspace_id", workspaceID, "project_id", project.ID, "error", publicRunError(err))
			}
		}
	}
}

// refreshProjectOverview 在项目级互斥锁内检查事实指纹并按需生成概要，
// 保证同一项目的并发刷新只有一个实例/请求真正调用模型。
func (d *Dispatcher) refreshProjectOverview(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
	settings store.AgentSettings,
) error {
	return d.store.WithProjectOverviewLock(ctx, workspaceID, projectID, func(ctx context.Context, session store.OverviewSession) error {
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
			if saveErr := session.SaveFailure(ctx, fingerprint, code); saveErr != nil {
				d.logger.Error("Save overview failure state failed",
					"workspace_id", workspaceID, "project_id", projectID, "error", saveErr)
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
			return fmt.Errorf("save overview snapshot: %w", err)
		}
		return nil
	})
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
	ctx, cancel := context.WithTimeout(ctx, overviewGenerationTimeout)
	defer cancel()

	input := overview.BuildModelInput(source, facts, previous, time.Now())
	payload, err := json.Marshal(input)
	if err != nil {
		return overview.Stored{}, &overviewGenerationError{code: overviewErrorInvalid, err: fmt.Errorf("marshal overview input: %w", err)}
	}
	llm, err := newADKRouteModel(d.runner.model, d.runner.modelAuth, d.store, workspaceID, settings.Routes)
	if err != nil {
		return overview.Stored{}, &overviewGenerationError{code: overviewErrorModel, err: err}
	}
	request := &model.LLMRequest{
		Config: &genai.GenerateContentConfig{
			ResponseMIMEType:   "application/json",
			ResponseJsonSchema: overview.OverviewOutputSchema(),
			SystemInstruction:  genai.NewContentFromText(overview.OverviewSystemPrompt, genai.RoleUser),
		},
		Contents: []*genai.Content{genai.NewContentFromText(string(payload), genai.RoleUser)},
	}
	var text string
	for response, err := range llm.GenerateContent(ctx, request, false) {
		if err != nil {
			code := overviewErrorModel
			if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
				code = overviewErrorTimeout
			}
			return overview.Stored{}, &overviewGenerationError{code: code, err: err}
		}
		if response != nil && response.Content != nil {
			text += textFromADKContent(response.Content)
		}
	}
	stored, err := overview.ParseModelOutput(text, source, facts)
	if err != nil {
		return overview.Stored{}, &overviewGenerationError{code: overviewErrorInvalid, err: err}
	}
	return stored, nil
}
