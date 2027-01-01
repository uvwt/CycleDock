package httpapi

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/uvwt/CycleDock/internal/attachments"
	"github.com/uvwt/CycleDock/internal/auth"
	"github.com/uvwt/CycleDock/internal/channels"
	"github.com/uvwt/CycleDock/internal/modelauth"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/nexusdock"
	"github.com/uvwt/CycleDock/internal/oauth"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/websearch"
)

type Config struct {
	SecureCookie        bool
	WebDir              string
	PublicURL           string
	Logger              *slog.Logger
	OAuth               *oauth.Service
	MCP                 http.Handler
	MCPMetadata         http.Handler
	ModelAuth           *modelauth.Service
	ModelClient         *modelclient.Client
	NexusDock           *nexusdock.Service
	Attachments         *attachments.Service
	Live                *realtime.Hub
	Push                pushSender
	ChannelManager      *channels.Manager
	WebSearch           *websearch.Service
	DisableBuiltInAgent bool
	// OverviewRefresh 是显式手动刷新 AI 概要的执行方（通常是内置 Agent 的 dispatcher）。
	// 只由 POST 使用；GET、打开页面与轮询不经过它，因此绝不会因此调用模型。
	OverviewRefresh OverviewRefresher
}

type API struct {
	pool                *sqldb.DB
	store               *store.Store
	auth                *auth.Service
	oauth               *oauth.Service
	modelAuth           *modelauth.Service
	model               *modelclient.Client
	nexusDock           *nexusdock.Service
	attachments         *attachments.Service
	live                *realtime.Hub
	push                pushSender
	channelManager      *channels.Manager
	webSearch           *websearch.Service
	overviewRefresh     OverviewRefresher
	updatesCache        *cardUpdatesCache
	handler             http.Handler
	fallbackWeixinAuth  *channels.WeixinLoginStore
	fallbackQRAuth      *channels.QRConnectStore
	publicBaseURL       string
	secureCookie        bool
	disableBuiltInAgent bool
	logger              *slog.Logger
	// 通知去重账本与外部通道/Web Push 互斥租约；零值使用生产默认值（测试可覆盖以缩短等待）。
	pushExternalGrace       time.Duration
	pushClaimLease          time.Duration
	notificationLedgerTTL   time.Duration
	lastNotificationPruneAt atomic.Int64
}

// New 构建 HTTP API 实例，使 SSE 卡片快照与后台 Web Push 投递共享同一工作区快照缓存与并发合并器。
func New(pool *sqldb.DB, dataStore *store.Store, authService *auth.Service, config Config) *API {
	logger := config.Logger
	if logger == nil {
		logger = slog.Default()
	}
	model := config.ModelClient
	if model == nil {
		model = modelclient.New()
	}
	api := &API{
		pool: pool, store: dataStore, auth: authService,
		oauth: config.OAuth, modelAuth: config.ModelAuth, model: model, nexusDock: config.NexusDock,
		attachments:         config.Attachments,
		channelManager:      config.ChannelManager,
		webSearch:           config.WebSearch,
		overviewRefresh:     config.OverviewRefresh,
		updatesCache:        newCardUpdatesCache(),
		publicBaseURL:       strings.TrimRight(strings.TrimSpace(config.PublicURL), "/"),
		secureCookie:        config.SecureCookie,
		disableBuiltInAgent: config.DisableBuiltInAgent,
		logger:              logger, live: config.Live, push: config.Push,
	}

	router := chi.NewRouter()
	router.Use(middleware.Recoverer)
	router.Use(api.securityHeaders)
	router.Use(compressExceptStreams())
	router.Get("/healthz", api.health)
	router.Get("/readyz", api.ready)
	router.Get("/auth/nexusdock/start", api.oidcLoginStart)
	router.Get("/auth/nexusdock/callback", api.oidcLoginCallback)
	router.With(api.requireHuman).Get("/auth/nexusdock-device/callback", api.nexusDockDeviceCallback)
	router.Get("/auth/model/chatgpt/callback", api.modelChatGPTCallback)
	if config.OAuth != nil {
		router.Get("/docs/ai-connect", api.aiConnectGuide)
		router.Get("/docs/ai-connect/", api.aiConnectGuide)
		router.Get("/skills/cycledock/SKILL.md", api.cycleDockSkillSource)
		router.Get("/skills/cycledock.zip", api.cycleDockSkillZIP)
		router.Get("/.well-known/oauth-authorization-server", api.oauthAuthorizationServerMetadata)
		router.Post("/oauth/register", api.oauthRegisterClient)
		router.Get("/oauth/authorize", api.oauthAuthorizeForm)
		router.Post("/oauth/authorize", api.oauthAuthorizeSubmit)
		router.Post("/oauth/token", api.oauthToken)
	}
	if config.MCPMetadata != nil {
		router.Handle("/.well-known/oauth-protected-resource", config.MCPMetadata)
		router.Handle("/.well-known/oauth-protected-resource/mcp", config.MCPMetadata)
	}
	if config.MCP != nil {
		router.Handle("/mcp", config.MCP)
	}

	// 公开 Webhook 接收端点：走原始字节验签与工作区隔离，不走人类 Cookie 认证或跨站 JSON 写检查。
	router.Post("/api/v1/triggers/{triggerID}/webhook", api.receiveTriggerWebhook)

	router.Route("/api/v1", func(r chi.Router) {
		r.Use(requireJSONWrites)
		r.Get("/auth/methods", api.loginMethods)
		r.Post("/auth/login", api.login)
		r.Post("/auth/logout", api.logout)
		r.Group(func(r chi.Router) {
			r.Use(api.requireHuman)
			r.Get("/me", api.me)
			api.mountHumanRoutes(r)
		})
	})

	if config.WebDir != "" {
		router.Handle("/*", spaHandler(config.WebDir))
	}
	api.handler = router
	return api
}

func (api *API) Handler() http.Handler {
	return api.handler
}

func NewRouter(pool *sqldb.DB, dataStore *store.Store, authService *auth.Service, config Config) http.Handler {
	return New(pool, dataStore, authService, config).Handler()
}

func (api *API) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (api *API) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := api.pool.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable", "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (api *API) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		// 允许前端加载 Agent 通过 reply_message.images 发送的 HTTPS 外链图片；
		// 配合 Referrer-Policy: no-referrer 与 img 标签的 referrerPolicy="no-referrer" 避免来源泄漏。
		w.Header().Set(
			"Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'",
		)
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if strings.HasPrefix(r.URL.Path, "/api/") ||
			strings.HasPrefix(r.URL.Path, "/auth/") ||
			strings.HasPrefix(r.URL.Path, "/oauth/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// compressExceptStreams 对 JSON API 与前端静态资源启用 Gzip 压缩；
// 跳过 SSE 与 MCP 长连接流，避免压缩缓冲区阻塞逐帧 Flush。
func compressExceptStreams() func(http.Handler) http.Handler {
	compressor := middleware.NewCompressor(5)
	compressHandler := compressor.Handler
	return func(next http.Handler) http.Handler {
		compressed := compressHandler(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/mcp") ||
				strings.HasSuffix(r.URL.Path, "/stream") ||
				strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
				next.ServeHTTP(w, r)
				return
			}
			compressed.ServeHTTP(w, r)
		})
	}
}

func spaHandler(root string) http.Handler {
	fileServer := http.FileServer(http.Dir(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		if clean == "." {
			clean = "index.html"
		}
		if !strings.HasPrefix(clean, "..") {
			if info, err := os.Stat(filepath.Join(root, clean)); err == nil && !info.IsDir() {
				slashPath := filepath.ToSlash(clean)
				switch {
				case strings.HasPrefix(slashPath, "assets/"):
					// Vite 构建产物文件名带内容哈希，允许浏览器永久强缓存，刷新零重验。
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				case slashPath == "index.html" || slashPath == "notifications-sw.js" || slashPath == "manifest.webmanifest":
					w.Header().Set("Cache-Control", "no-cache")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		index, err := os.Open(filepath.Join(root, "index.html"))
		if err != nil {
			if errorsIsNotExist(err) {
				http.NotFound(w, r)
				return
			}
			http.Error(w, "web assets unavailable", http.StatusInternalServerError)
			return
		}
		defer index.Close()
		info, err := index.Stat()
		if err != nil {
			http.Error(w, "web assets unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "index.html", info.ModTime(), index)
	})
}

func errorsIsNotExist(err error) bool {
	return err != nil && (os.IsNotExist(err) || err == fs.ErrNotExist)
}
