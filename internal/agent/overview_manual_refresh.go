package agent

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/store"
)

// RequestManualOverviewRefresh 立即为当前项目请求一次新的概要生成，并在启动后马上返回。
// 单次生成预算可达 130 秒，HTTP 请求不能挂在这里等模型，所以生成放到独立 goroutine 里跑。
//
// 返回值表示这次调用是否真的启动了生成：false 表示同一项目已经有生成在途
// （可能是另一个标签页，也可能是后台自动刷新），这时直接让路——既不排队也不重复调模型。
func (d *Dispatcher) RequestManualOverviewRefresh(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
) (bool, error) {
	if _, err := d.store.GetProject(ctx, workspaceID, projectID); err != nil {
		return false, err
	}
	settings, err := d.store.GetAgentSettings(ctx, workspaceID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return false, overview.ErrModelUnavailable
		}
		return false, err
	}
	if !overview.ModelReady(settings) {
		return false, overview.ErrModelUnavailable
	}
	claimed, err := d.store.ClaimProjectOverviewAttempt(ctx, workspaceID, projectID, overview.AttemptLease)
	if err != nil {
		return false, err
	}
	if !claimed {
		return false, nil
	}
	// 生成必须在响应结束后继续跑，所以脱离请求上下文：浏览器断开不该把已受理的刷新掐断。
	go d.runManualOverviewRefresh(context.WithoutCancel(ctx), workspaceID, projectID, settings)
	return true, nil
}

// runManualOverviewRefresh 在已经抢到的租约内生成一次概要。
// 生成、校验与落库和自动刷新走完全同一条路径，唯一的区别是不再看事实指纹与失败退避：
// 用户主动点了刷新，就是要重新生成一次，哪怕事实没变、哪怕还在自动退避窗口里。
func (d *Dispatcher) runManualOverviewRefresh(ctx context.Context, workspaceID, projectID uuid.UUID, settings store.AgentSettings) {
	// 落库成功/失败都会清空租约；这里兜住读取事实失败之类提前退出的路径。
	defer func() {
		if err := d.store.ReleaseProjectOverviewAttempt(ctx, workspaceID, projectID); err != nil {
			d.logger.Error("Release overview attempt lease failed",
				"workspace_id", workspaceID, "project_id", projectID, "error", err)
		}
	}()
	err := d.store.WithProjectOverviewLock(ctx, workspaceID, projectID, func(ctx context.Context, session store.OverviewSession) error {
		source, err := session.LoadSource(ctx)
		if err != nil {
			return err
		}
		snapshot, err := session.GetSnapshot(ctx)
		if err != nil {
			return err
		}
		_, err = d.generateProjectOverview(ctx, workspaceID, projectID, settings, session, source, snapshot, overview.FingerprintSource(source))
		return err
	})
	if err == nil || ctx.Err() != nil {
		return
	}
	// 手动刷新是用户动作：每次失败都要明确告警；归因只带结构化字段，不带原始错误文本或模型输出。
	args := []any{
		"workspace_id", workspaceID,
		"project_id", projectID,
		"error", publicRunError(err),
		"error_code", overviewErrorCode(err),
	}
	args = append(args, overviewFailureDiagnosticsOf(err).logArgs()...)
	d.logger.Warn("Manual overview refresh failed", args...)
}
