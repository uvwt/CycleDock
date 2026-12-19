package overview

import (
	"hash/fnv"
	"time"

	"github.com/google/uuid"
)

// LayoutTheme 是一次编排的“版式主题偏好”：只作为给模型的提示，用于让首页每天换样，
// 不是白名单锁死。组件目录、枚举、条目上限、引用校验与动作白名单仍由既有校验硬性约束，
// 模型写出未知组件/越界枚举/不存在的条目仍按既有规则整体丢弃并回退程序布局。
type LayoutTheme struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Guidance string `json:"guidance"`
}

// layoutThemes 是固定的 5 种主题，按 UTC 自然日轮换；同日模型也可以自由组合。
var layoutThemes = []LayoutTheme{
	{
		ID:   "spotlight",
		Name: "Spotlight",
		Guidance: "Open with exactly one hero block built around the single most important item, " +
			"then keep at most three supporting blocks; everything routine folds into one compact list.",
	},
	{
		ID:   "split",
		Name: "Split two-column",
		Guidance: "Compose pairs of adjacent half-width blocks so wide screens show two columns per row " +
			"(two or three pairs), keeping the most urgent pair first.",
	},
	{
		ID:       "timeline",
		Name:     "Timeline briefing",
		Guidance: "Tell the day as a sequence: what just changed, what is running now, what is healthy and routine last.",
	},
	{
		ID:   "dashboard",
		Name: "Metric dashboard",
		Guidance: "Lead with stat_strip and metric_card/progress_card blocks computed from real counts, " +
			"then list only the items that explain those numbers.",
	},
	{
		ID:       "briefing",
		Name:     "Compact briefing",
		Guidance: "Prefer text_block and bullet_list briefing blocks plus one compact item list so the page reads like a short daily note.",
	},
}

// LayoutThemes 返回全部主题的副本，供模型输入说明同日可组合的备选。
func LayoutThemes() []LayoutTheme {
	themes := make([]LayoutTheme, len(layoutThemes))
	copy(themes, layoutThemes)
	return themes
}

// LayoutThemeForDay 按 UTC 自然日与项目偏移轮换主题：
// 同一项目同一天稳定（同一天内重复读取不会抖动），跨天必然换到下一个主题，
// 不同项目在同一天也会错开，避免所有首页长成同一版。
func LayoutThemeForDay(projectID uuid.UUID, now time.Time) LayoutTheme {
	if len(layoutThemes) == 0 {
		return LayoutTheme{}
	}
	dayIndex := int(now.UTC().Truncate(24*time.Hour).Unix() / 86400)
	offset := 0
	if projectID != uuid.Nil {
		hasher := fnv.New32a()
		_, _ = hasher.Write([]byte(projectID.String()))
		offset = int(hasher.Sum32())
	}
	index := (dayIndex + offset) % len(layoutThemes)
	if index < 0 {
		index += len(layoutThemes)
	}
	return layoutThemes[index]
}

// layoutPreferenceForDay 把当天的主题包装成模型输入里的偏好提示（主题 + 同日备选）。
func layoutPreferenceForDay(projectID uuid.UUID, now time.Time) LayoutPreference {
	theme := LayoutThemeForDay(projectID, now)
	return LayoutPreference{
		Theme:    theme.ID,
		Name:     theme.Name,
		Guidance: theme.Guidance,
		Themes:   LayoutThemes(),
	}
}
