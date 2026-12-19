package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"google.golang.org/adk/v2/artifact"
	"google.golang.org/adk/v2/session"

	"github.com/uvwt/CycleDock/internal/attachments"
	"github.com/uvwt/CycleDock/internal/modelauth"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/nexusdock"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/websearch"
)

type RunnerConfig struct {
	HeartbeatInterval time.Duration
	LeaseDuration     time.Duration
	PublicBaseURL     string
	SessionService    session.Service
	ArtifactService   artifact.Service
	Attachments       *attachments.Service
	ModelAuth         *modelauth.Service
	NexusDock         *nexusdock.Service
	Live              *realtime.Hub
	WebSearch         *websearch.Service
}

type Runner struct {
	store                    *store.Store
	model                    *modelclient.Client
	sessionService           session.Service
	artifactService          artifact.Service
	attachments              *attachments.Service
	modelAuth                *modelauth.Service
	nexusDock                *nexusdock.Service
	webSearch                *websearch.Service
	live                     *realtime.Hub
	logger                   *slog.Logger
	publicBaseURL            string
	heartbeatInterval        time.Duration
	leaseDuration            time.Duration
	compactionTokenThreshold int
	compactionEventRetention int
	compactionBudgetPolicy   CompactionBudgetPolicy
	// clock 是 Runner 的时间源；生产使用 time.Now，测试注入可控时钟验证 20/60 秒边界。
	clock func() time.Time
}

func NewRunner(
	dataStore *store.Store,
	model *modelclient.Client,
	logger *slog.Logger,
	config RunnerConfig,
) *Runner {
	if model == nil {
		model = modelclient.New()
	}
	if logger == nil {
		logger = slog.Default()
	}
	if config.HeartbeatInterval <= 0 {
		config.HeartbeatInterval = 30 * time.Second
	}
	if config.LeaseDuration <= 0 {
		config.LeaseDuration = store.DefaultClaimLease
	}
	return &Runner{
		store:                    dataStore,
		model:                    model,
		logger:                   logger,
		publicBaseURL:            strings.TrimRight(strings.TrimSpace(config.PublicBaseURL), "/"),
		sessionService:           config.SessionService,
		artifactService:          config.ArtifactService,
		attachments:              config.Attachments,
		modelAuth:                config.ModelAuth,
		nexusDock:                config.NexusDock,
		webSearch:                config.WebSearch,
		live:                     config.Live,
		heartbeatInterval:        config.HeartbeatInterval,
		leaseDuration:            config.LeaseDuration,
		compactionTokenThreshold: defaultCompactionTokenThreshold,
		compactionEventRetention: defaultCompactionEventRetention,
		compactionBudgetPolicy:   DefaultCompactionBudgetPolicy(),
		clock:                    time.Now,
	}
}

func isRetryableModelRouteError(ctx context.Context, err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, modelauth.ErrUnavailable) ||
		errors.Is(err, modelauth.ErrNotConnected) ||
		errors.Is(err, modelauth.ErrReauthRequired) ||
		errors.Is(err, modelauth.ErrCredentialRefresh) ||
		errors.Is(err, modelclient.ErrMalformedResponse) ||
		errors.Is(err, modelclient.ErrEmptyResponse) ||
		errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var apiErr *modelclient.APIError
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == 401 ||
			// 402 在订阅型模型供应商中通常表示当前账号额度/计费不可用，
			// 属于 Route 自身故障；后续 Route 可能使用另一账号或供应商，应继续切换。
			apiErr.StatusCode == 402 ||
			apiErr.StatusCode == 403 ||
			apiErr.StatusCode == 404 ||
			apiErr.StatusCode == 408 ||
			apiErr.StatusCode == 429 ||
			apiErr.StatusCode >= 500 {
			return true
		}
		// 400 默认是请求参数错误，换 Route 也不会成功；但部分 OpenAI 兼容网关把
		// 账号额度、订阅共享限额、计费问题或账号停用包在 400 里（例如
		// code=subscription_sharing_usage_limit_exceeded），性质等同 402/429，
		// 属于当前 Route 自身不可用，必须继续切换备用 Route 才有机会成功。
		if modelclient.IsRouteAccountUnavailableError(err) {
			return true
		}
		// 上游/中转侧的偶发失败同样会被包装成 400（例如 code=upstream_error），
		// 与请求内容无关，换一条 Route 往往就能成功，因此按路由级可重试处理。
		return modelclient.IsRouteUpstreamTransientError(err)
	}
	var networkErr net.Error
	return errors.As(err, &networkErr)
}

// 同路由只重试短暂的请求故障；认证、额度和路由不存在等问题直接交给备用路由。
func isRetryableModelRequestError(ctx context.Context, err error) bool {
	if !isRetryableModelRouteError(ctx, err) {
		return false
	}
	var apiErr *modelclient.APIError
	if errors.As(err, &apiErr) {
		// 只有超时、限流和上游故障值得在原路由重试；400 里的额度/账号类错误
		// 换 Route 才有意义，继续在原路由重试只会反复刷同一个不可用账号。
		if apiErr.StatusCode == 408 || apiErr.StatusCode == 429 || apiErr.StatusCode >= 500 {
			return true
		}
		// 400 里的上游偶发失败与 5xx 同性质：先在原路由短退避重试一次，
		// 无备用路由时也能自愈，仍失败才交给 failover 收尾。
		return modelclient.IsRouteUpstreamTransientError(err)
	}
	var networkErr net.Error
	return errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, modelclient.ErrMalformedResponse) ||
		errors.Is(err, modelclient.ErrEmptyResponse) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.As(err, &networkErr)
}

// ErrBuiltInAgentDisabled 表示工作区已关闭内置 Cycle Agent，不再由内置 Runner 执行。
var ErrBuiltInAgentDisabled = errors.New("built-in Cycle Agent is disabled for this workspace")

// ErrCardBuiltInAgentDisabled 表示当前卡片已关闭内置 Cycle Agent，不再由内置 Runner 执行。
var ErrCardBuiltInAgentDisabled = errors.New("built-in Cycle Agent is disabled for this card")

func runnableAgentSettings(settings store.AgentSettings) bool {
	if !settings.BuiltinAgentEnabled {
		return false
	}
	for _, route := range settings.Routes {
		if route.Enabled {
			return true
		}
	}
	return false
}

func secretFromEnv(name, label string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	value, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%s environment variable %s is not set", label, name)
	}
	return value, nil
}
