package websearch

import (
	"context"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

// SettingsFromStore 把工作区存储适配为 SettingsLoader：
// 只按传入的可信 workspace_id 读取该工作区的联网搜索配置，不回落任何全站或环境变量凭据。
func SettingsFromStore(dataStore *store.Store) SettingsLoader {
	return func(ctx context.Context, workspaceID uuid.UUID) (Settings, error) {
		config, err := dataStore.LoadWebSearchConfig(ctx, workspaceID)
		if err != nil {
			return Settings{}, err
		}
		return Settings{Enabled: config.Enabled, Order: config.Order, Keys: config.Keys}, nil
	}
}
