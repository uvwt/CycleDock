package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store/db"
)

// 联网搜索服务商固定为这三家；优先级由工作区配置的 provider_order 决定。
const (
	WebSearchProviderTavily    = "tavily"
	WebSearchProviderExa       = "exa"
	WebSearchProviderFirecrawl = "firecrawl"
)

var defaultWebSearchOrder = []string{WebSearchProviderTavily, WebSearchProviderExa, WebSearchProviderFirecrawl}

const maxWebSearchKeyBytes = 8192

// WebSearchSettings 是工作区级联网搜索配置的读模型：只暴露服务商是否已配置密钥，
// 不包含任何明文或密文。
type WebSearchSettings struct {
	Exists        bool
	Enabled       bool
	ProviderOrder []string
	Configured    map[string]bool
}

// WebSearchInput 是一次工作区联网搜索配置保存：Enabled、优先级顺序，
// 以及按服务商设置/更换或清除密钥。密钥值只在服务端内存与密文中流转。
type WebSearchInput struct {
	Enabled       bool
	ProviderOrder []string
	APIKeys       map[string]string
	ClearAPIKeys  []string
}

// WebSearchRuntimeConfig 是运行时按可信工作区归属解析出的配置，含解密后的密钥，
// 只在服务端进程内使用，不得返回前端、写入日志或会话记录。
type WebSearchRuntimeConfig struct {
	Enabled bool
	Order   []string
	Keys    map[string]string
}

// DefaultWebSearchProviderOrder 返回默认服务商优先级顺序的副本。
func DefaultWebSearchProviderOrder() []string {
	return append([]string(nil), defaultWebSearchOrder...)
}

// IsWebSearchProvider 判断名称是否为受支持的联网搜索服务商。
func IsWebSearchProvider(name string) bool {
	switch name {
	case WebSearchProviderTavily, WebSearchProviderExa, WebSearchProviderFirecrawl:
		return true
	default:
		return false
	}
}

func normalizeWebSearchProvider(name string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if !IsWebSearchProvider(normalized) {
		return "", fmt.Errorf("%w: unsupported web search provider %q (supported: tavily, exa, firecrawl)", domain.ErrConflict, name)
	}
	return normalized, nil
}

// normalizeWebSearchOrder 校验服务商顺序：必须是受支持服务商的非空子集，不允许重复。
func normalizeWebSearchOrder(order []string) ([]string, error) {
	if len(order) == 0 {
		return nil, fmt.Errorf("%w: provider_order must contain at least one provider", domain.ErrConflict)
	}
	result := make([]string, 0, len(order))
	seen := make(map[string]bool, len(order))
	for _, raw := range order {
		name, err := normalizeWebSearchProvider(raw)
		if err != nil {
			return nil, err
		}
		if seen[name] {
			return nil, fmt.Errorf("%w: provider_order contains duplicate provider %q", domain.ErrConflict, name)
		}
		seen[name] = true
		result = append(result, name)
	}
	return result, nil
}

func parseStoredWebSearchOrder(raw string) []string {
	parts := strings.Split(raw, ",")
	order := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		name := strings.ToLower(strings.TrimSpace(part))
		if !IsWebSearchProvider(name) || seen[name] {
			continue
		}
		seen[name] = true
		order = append(order, name)
	}
	if len(order) == 0 {
		return DefaultWebSearchProviderOrder()
	}
	return order
}

func webSearchRowCiphertext(row db.WorkspaceWebSearchSetting, provider string) []byte {
	switch provider {
	case WebSearchProviderTavily:
		return row.TavilyKeyCiphertext
	case WebSearchProviderExa:
		return row.ExaKeyCiphertext
	case WebSearchProviderFirecrawl:
		return row.FirecrawlKeyCiphertext
	default:
		return nil
	}
}

func webSearchSettingsFromRow(row db.WorkspaceWebSearchSetting) WebSearchSettings {
	configured := make(map[string]bool, len(defaultWebSearchOrder))
	for _, provider := range defaultWebSearchOrder {
		configured[provider] = len(webSearchRowCiphertext(row, provider)) > 0
	}
	return WebSearchSettings{
		Exists:        true,
		Enabled:       row.Enabled,
		ProviderOrder: parseStoredWebSearchOrder(row.ProviderOrder),
		Configured:    configured,
	}
}

// GetWebSearchSettings 读取工作区联网搜索配置；尚未保存过时返回默认顺序且未配置任何密钥。
func (s *Store) GetWebSearchSettings(ctx context.Context, workspaceID uuid.UUID) (WebSearchSettings, error) {
	row, err := s.queries.GetWorkspaceWebSearchSettings(ctx, workspaceID)
	if errors.Is(err, sqldb.ErrNoRows) {
		return WebSearchSettings{
			Exists:        false,
			Enabled:       true,
			ProviderOrder: DefaultWebSearchProviderOrder(),
			Configured:    map[string]bool{},
		}, nil
	}
	if err != nil {
		return WebSearchSettings{}, err
	}
	return webSearchSettingsFromRow(row), nil
}

// SaveWebSearchSettings 保存工作区联网搜索配置。
// 未出现在 APIKeys/ClearAPIKeys 中的服务商保持原密文；ClearAPIKeys 清空对应密文；
// APIKeys 中的非空值加密替换。密钥明文与长度不会进入错误消息。
func (s *Store) SaveWebSearchSettings(ctx context.Context, workspaceID uuid.UUID, input WebSearchInput) (WebSearchSettings, error) {
	order, err := normalizeWebSearchOrder(input.ProviderOrder)
	if err != nil {
		return WebSearchSettings{}, err
	}

	keys := make(map[string]string, len(input.APIKeys))
	for provider, raw := range input.APIKeys {
		name, err := normalizeWebSearchProvider(provider)
		if err != nil {
			return WebSearchSettings{}, err
		}
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if len(value) > maxWebSearchKeyBytes || strings.ContainsAny(value, "\r\n") {
			return WebSearchSettings{}, fmt.Errorf("%w: invalid %s API key", domain.ErrConflict, name)
		}
		if _, exists := keys[name]; exists {
			return WebSearchSettings{}, fmt.Errorf("%w: duplicate API key for %s", domain.ErrConflict, name)
		}
		keys[name] = value
	}
	clears := make(map[string]bool, len(input.ClearAPIKeys))
	for _, provider := range input.ClearAPIKeys {
		name, err := normalizeWebSearchProvider(provider)
		if err != nil {
			return WebSearchSettings{}, err
		}
		if _, both := keys[name]; both {
			return WebSearchSettings{}, fmt.Errorf("%w: cannot set and clear %s API key together", domain.ErrConflict, name)
		}
		clears[name] = true
	}

	next := make(map[string][]byte, len(keys))
	for provider, value := range keys {
		ciphertext, encErr := s.encryptWebSearchKey(workspaceID.String(), provider, value)
		if encErr != nil {
			return WebSearchSettings{}, encErr
		}
		next[provider] = ciphertext
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return WebSearchSettings{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.queries.WithTx(tx)
	if err := q.EnsureWorkspaceWebSearchSettings(ctx, db.EnsureWorkspaceWebSearchSettingsParams{
		WorkspaceID: workspaceID, Enabled: input.Enabled, ProviderOrder: strings.Join(order, ","),
	}); err != nil {
		return WebSearchSettings{}, err
	}
	// 只写本次明确替换或清除的密钥列，避免用旧快照覆盖并发操作刚保存的其他密钥。
	touched := make(map[string]bool)
	for provider := range clears {
		if touched[provider] {
			continue
		}
		touched[provider] = true
		if err := q.SetWorkspaceWebSearchKey(ctx, db.SetWorkspaceWebSearchKeyParams{WorkspaceID: workspaceID, Provider: provider, Ciphertext: nil}); err != nil {
			return WebSearchSettings{}, err
		}
	}
	for provider, ciphertext := range next {
		if err := q.SetWorkspaceWebSearchKey(ctx, db.SetWorkspaceWebSearchKeyParams{WorkspaceID: workspaceID, Provider: provider, Ciphertext: ciphertext}); err != nil {
			return WebSearchSettings{}, err
		}
	}
	saved, err := q.GetWorkspaceWebSearchSettings(ctx, workspaceID)
	if err != nil {
		return WebSearchSettings{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return WebSearchSettings{}, err
	}
	return webSearchSettingsFromRow(saved), nil
}

// WebSearchKey 解密工作区某个服务商的联网搜索密钥，仅供服务端连通性测试使用。
// 未配置该服务商时返回 domain.ErrNotFound。
func (s *Store) WebSearchKey(ctx context.Context, workspaceID uuid.UUID, provider string) (string, error) {
	name, err := normalizeWebSearchProvider(provider)
	if err != nil {
		return "", err
	}
	row, err := s.queries.GetWorkspaceWebSearchSettings(ctx, workspaceID)
	if errors.Is(err, sqldb.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	ciphertext := webSearchRowCiphertext(row, name)
	if len(ciphertext) == 0 {
		return "", domain.ErrNotFound
	}
	return s.decryptWebSearchKey(workspaceID.String(), name, ciphertext)
}

// LoadWebSearchConfig 按工作区加载运行时联网搜索配置并解密已配置的服务商密钥。
// 只按传入的可信 workspace_id 查询，绝不读取其他工作区或进程环境中的凭据。
func (s *Store) LoadWebSearchConfig(ctx context.Context, workspaceID uuid.UUID) (WebSearchRuntimeConfig, error) {
	row, err := s.queries.GetWorkspaceWebSearchSettings(ctx, workspaceID)
	if errors.Is(err, sqldb.ErrNoRows) {
		return WebSearchRuntimeConfig{
			Enabled: true,
			Order:   DefaultWebSearchProviderOrder(),
			Keys:    map[string]string{},
		}, nil
	}
	if err != nil {
		return WebSearchRuntimeConfig{}, err
	}
	order := parseStoredWebSearchOrder(row.ProviderOrder)
	keys := make(map[string]string, len(defaultWebSearchOrder))
	for _, provider := range order {
		ciphertext := webSearchRowCiphertext(row, provider)
		if len(ciphertext) == 0 {
			continue
		}
		value, decryptErr := s.decryptWebSearchKey(workspaceID.String(), provider, ciphertext)
		if decryptErr != nil {
			return WebSearchRuntimeConfig{}, fmt.Errorf("decrypt workspace web search credential for %s: %w", provider, decryptErr)
		}
		keys[provider] = value
	}
	return WebSearchRuntimeConfig{
		Enabled: row.Enabled,
		Order:   order,
		Keys:    keys,
	}, nil
}
