package overview

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/uvwt/CycleDock/internal/store"
)

// 线上只记 parse_kind=layout_field 时，底下十几支拒绝原因混在一起，无法定位。
// 这里逐支构造输出，锁定每个分支都带得上自己的安全细分枚举，且分类不放宽：
// 分支之间的判定顺序、拒绝行为和错误文案都保持原样。
func layoutDetailFixture(t *testing.T) (store.ProjectOverviewSource, []Fact, []string) {
	t.Helper()
	now := time.Date(2026, 12, 20, 12, 40, 0, 0, time.UTC)
	cards := make([]store.OverviewCard, 0, 12)
	for i := 0; i < 12; i++ {
		card := newCard("ongoing", "active", "合成巡检卡")
		card.Health = "critical"
		card.LastCheckinAt = now.Add(-time.Hour)
		cards = append(cards, card)
	}
	source := newSource(cards...)
	facts := BuildFacts(source)
	input := BuildModelInput(source, facts, Stored{}, now)
	ids := make([]string, 0, len(input.Items))
	for _, item := range input.Items {
		if item.Kind == "fact" {
			ids = append(ids, item.ItemID)
		}
	}
	if len(ids) < maxSectionItems+1 {
		t.Fatalf("fixture needs at least %d referenceable attention items, got %d", maxSectionItems+1, len(ids))
	}
	return source, facts, ids
}

func TestParseFailureDetailPinsEveryLayoutFieldBranch(t *testing.T) {
	source, facts, ids := layoutDetailFixture(t)
	valid := ids[0]
	staleID := idPrefixMessage + uuid.New().String()

	render := func(section map[string]any) string {
		// 每个区块都必须带受控强调级别（缺省即 layout_emphasis），这里统一补上，
		// 让各用例只命中自己要验的那个字段分支。
		if _, ok := section["emphasis"]; !ok {
			section["emphasis"] = EmphasisPrimary
		}
		return mustJSON(t, map[string]any{
			"summary": "合成概要", "items": []any{}, "routine_notes": []any{}, "sections": []any{section},
		})
	}

	cases := []struct {
		name       string
		section    map[string]any
		wantKind   string
		wantDetail string
	}{
		{
			name:       "width_enum",
			section:    map[string]any{"component": ComponentStatStrip, "title": "实时计数", "width": "wide"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailSectionWidth,
		},
		{
			name:       "height_enum",
			section:    map[string]any{"component": ComponentStatStrip, "title": "实时计数", "height": "tall"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailSectionHeight,
		},
		{
			name:       "title_empty",
			section:    map[string]any{"component": ComponentStatStrip, "title": ""},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailSectionTitle,
		},
		{
			name:       "title_unsafe_markup",
			section:    map[string]any{"component": ComponentStatStrip, "title": "实时计数 <script>x</script>"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailSectionTitle,
		},
		{
			name:       "hint_disallowed_markup",
			section:    map[string]any{"component": ComponentStatStrip, "title": "实时计数", "hint": "<script>x</script>"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailSectionHint,
		},
		{
			name:       "body_not_accepted_by_component",
			section:    map[string]any{"component": ComponentStatStrip, "title": "实时计数", "body": "正文"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailUnexpectedBody,
		},
		{
			name:       "bullets_not_accepted_by_component",
			section:    map[string]any{"component": ComponentStatStrip, "title": "实时计数", "bullets": []string{"要点"}},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailUnexpectedBullets,
		},
		{
			name:       "metric_not_accepted_by_component",
			section:    map[string]any{"component": ComponentStatStrip, "title": "实时计数", "metric": "open_cards"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailUnexpectedMetric,
		},
		{
			name:       "progress_not_accepted_by_component",
			section:    map[string]any{"component": ComponentStatStrip, "title": "实时计数", "progress": "open_cards"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailUnexpectedProgress,
		},
		{
			name:       "items_not_accepted_by_stats_component",
			section:    map[string]any{"component": ComponentStatStrip, "title": "实时计数", "item_ids": []string{valid}},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailUnexpectedItemsOrActions,
		},
		{
			name:       "text_block_requires_body",
			section:    map[string]any{"component": ComponentTextBlock, "title": "说明"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailBodyRequired,
		},
		{
			name:       "bullet_list_requires_bullets",
			section:    map[string]any{"component": ComponentBulletList, "title": "要点"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailBulletsCount,
		},
		{
			name:       "bullet_list_empty_bullet",
			section:    map[string]any{"component": ComponentBulletList, "title": "要点", "bullets": []string{"   "}},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailBulletEmpty,
		},
		{
			name:       "metric_key_unknown",
			section:    map[string]any{"component": ComponentMetricCard, "title": "指标", "metric": "not_a_metric"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailMetricKeyUnknown,
		},
		{
			name:       "progress_key_unknown",
			section:    map[string]any{"component": ComponentProgressCard, "title": "进度", "progress": "not_a_progress"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailProgressKeyUnknown,
		},
		{
			name:       "list_component_without_item_ids",
			section:    map[string]any{"component": ComponentAttentionList, "title": "先处理这些"},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailItemsMissing,
		},
		{
			name:       "list_component_items_over_max",
			section:    map[string]any{"component": ComponentAttentionList, "title": "先处理这些", "item_ids": ids[:maxSectionItems+1]},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailItemsOverMax,
		},
		{
			name:       "stale_item_reference",
			section:    map[string]any{"component": ComponentAttentionList, "title": "先处理这些", "item_ids": []string{staleID}},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailItemReference,
		},
		{
			name:       "item_referenced_twice",
			section:    map[string]any{"component": ComponentAttentionList, "title": "先处理这些", "item_ids": []string{valid, valid}},
			wantKind:   ParseFailureTextInvalid,
			wantDetail: ParseDetailItemDuplicated,
		},
		{
			name:       "action_not_in_whitelist",
			section:    map[string]any{"component": ComponentAttentionList, "title": "先处理这些", "item_ids": []string{valid}, "actions": []string{"delete_card"}},
			wantKind:   ParseFailureLayoutField,
			wantDetail: ParseDetailActionNotAllowed,
		},
	}

	allowedDetails := map[string]bool{
		ParseDetailSectionWidth: true, ParseDetailSectionHeight: true, ParseDetailSectionTitle: true,
		ParseDetailSectionHint: true, ParseDetailSectionBody: true, ParseDetailUnexpectedBody: true,
		ParseDetailUnexpectedBullets: true, ParseDetailUnexpectedMetric: true, ParseDetailUnexpectedProgress: true,
		ParseDetailUnexpectedItemsOrActions: true, ParseDetailBodyRequired: true, ParseDetailBulletsCount: true,
		ParseDetailBulletEmpty: true, ParseDetailMetricKeyUnknown: true, ParseDetailProgressKeyUnknown: true,
		ParseDetailItemsMissing: true, ParseDetailItemsOverMax: true, ParseDetailItemReference: true,
		ParseDetailItemDuplicated: true, ParseDetailActionNotAllowed: true, ParseDetailUnknown: true,
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := render(tc.section)
			_, err := ParseModelOutput(raw, source, facts)
			if err == nil {
				t.Fatalf("case %s must still be rejected", tc.name)
			}
			if got := ParseFailureKindOf(err); got != tc.wantKind {
				t.Fatalf("parse_kind=%s, want %s (err=%v)", got, tc.wantKind, err)
			}
			detail := ParseFailureDetail(err)
			if detail != tc.wantDetail {
				t.Fatalf("parse_detail=%q, want %q (err=%v)", detail, tc.wantDetail, err)
			}
			// 细分枚举只来自闭集常量，绝不把模型给的 ID、文案带进日志字段。
			if !allowedDetails[detail] || detail == staleID || len(detail) > 40 {
				t.Fatalf("parse_detail must be a closed-set enum, got %q", detail)
			}
		})
	}
}

// 兜底与边界：布局字段拒绝却拿不到细分时给 unknown；
// 与布局无关的失败（items 未知引用）没有细分枚举，不能凭空编一个。
func TestParseFailureDetailFallbacks(t *testing.T) {
	if got := ParseFailureDetail(nil); got != "" {
		t.Fatalf("nil error must have no detail, got %q", got)
	}
	if got := ParseFailureDetail(errors.New("overview section x requires body")); got != ParseDetailUnknown {
		t.Fatalf("unwrapped layout error must fall back to unknown, got %q", got)
	}
	source, facts, _ := layoutDetailFixture(t)
	staleID := idPrefixMessage + uuid.New().String()
	raw := mustJSON(t, map[string]any{
		"summary":       "合成概要",
		"items":         []any{map[string]any{"item_id": staleID, "title": "改写", "next_step": "看一下"}},
		"routine_notes": []any{},
		"sections":      []any{map[string]any{"component": ComponentStatStrip, "title": "实时计数"}},
	})
	_, err := ParseModelOutput(raw, source, facts)
	if err == nil || ParseFailureKindOf(err) != ParseFailureItemUnknown {
		t.Fatalf("expected item_unknown, got %v", err)
	}
	if detail := ParseFailureDetail(err); detail != "" {
		t.Fatalf("non-layout failure must not carry a layout detail, got %q", detail)
	}
}
