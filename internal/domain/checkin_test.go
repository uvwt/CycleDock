package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeCheckinCriteria(t *testing.T) {
	t.Run("空白视为未配置", func(t *testing.T) {
		for _, raw := range []string{"", " ", "\n\t  \r\n"} {
			got, err := NormalizeCheckinCriteria(raw)
			if err != nil {
				t.Fatalf("空白值不应报错: %q -> %v", raw, err)
			}
			if got != "" {
				t.Fatalf("空白值应归一化为空串，实际 %q", got)
			}
		}
	})

	t.Run("保留原文只去首尾空白", func(t *testing.T) {
		got, err := NormalizeCheckinCriteria("  能取到数据就算健康，没发现好价不算异常。  ")
		if err != nil {
			t.Fatalf("正常一句话不应报错: %v", err)
		}
		want := "能取到数据就算健康，没发现好价不算异常。"
		if got != want {
			t.Fatalf("期望 %q，实际 %q", want, got)
		}
	})

	t.Run("上限按字符数而不是字节数", func(t *testing.T) {
		// 500 个汉字远超 500 字节，按 rune 计数应当被接受。
		got, err := NormalizeCheckinCriteria(strings.Repeat("好", CheckinCriteriaMaxLength))
		if err != nil {
			t.Fatalf("%d 个汉字应当被接受: %v", CheckinCriteriaMaxLength, err)
		}
		if len([]rune(got)) != CheckinCriteriaMaxLength {
			t.Fatalf("期望 %d 字符，实际 %d", CheckinCriteriaMaxLength, len([]rune(got)))
		}
	})

	t.Run("超出上限报错", func(t *testing.T) {
		_, err := NormalizeCheckinCriteria(strings.Repeat("好", CheckinCriteriaMaxLength+1))
		if !errors.Is(err, ErrCheckinCriteriaTooLong) {
			t.Fatalf("期望 ErrCheckinCriteriaTooLong，实际 %v", err)
		}
	})
}

func TestCheckinCriteriaWriteDecision(t *testing.T) {
	const saved = "能取到信息就算健康，没发现好价不算异常。"

	cases := []struct {
		name    string
		kind    CardKind
		source  TurnSource
		current string
		next    string
		wantErr error
	}{
		{
			name:    "非 Ongoing 卡不允许写判定条件",
			kind:    CardKindTodo,
			source:  TurnSourceHuman,
			current: "",
			next:    saved,
			wantErr: ErrInvalidTransition,
		},
		{
			name:    "未配置时普通轮允许首次拟写",
			kind:    CardKindOngoing,
			source:  TurnSourceSystem,
			current: "",
			next:    saved,
		},
		{
			name:    "未配置时用户轮允许首次拟写",
			kind:    CardKindOngoing,
			source:  TurnSourceHuman,
			current: "",
			next:    saved,
		},
		{
			name:    "定时巡检轮即使空白也不允许首次拟写",
			kind:    CardKindOngoing,
			source:  TurnSourceSchedule,
			current: "",
			next:    saved,
			wantErr: ErrCheckinCriteriaLocked,
		},
		{
			name:    "已配置时定时轮不允许改写",
			kind:    CardKindOngoing,
			source:  TurnSourceSchedule,
			current: saved,
			next:    "换成别的一句话。",
			wantErr: ErrCheckinCriteriaLocked,
		},
		{
			name:    "已配置时普通执行轮不允许改写",
			kind:    CardKindOngoing,
			source:  TurnSourceSystem,
			current: saved,
			next:    "换成别的一句话。",
			wantErr: ErrCheckinCriteriaLocked,
		},
		{
			name:    "已配置时用户轮允许修改",
			kind:    CardKindOngoing,
			source:  TurnSourceHuman,
			current: saved,
			next:    "换成别的一句话。",
		},
		{
			name:    "已配置时用户轮允许清除",
			kind:    CardKindOngoing,
			source:  TurnSourceHuman,
			current: saved,
			next:    "",
		},
		{
			name:    "重复提交同一条件在定时轮也不算改写",
			kind:    CardKindOngoing,
			source:  TurnSourceSchedule,
			current: saved,
			next:    saved,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckinCriteriaWriteDecision(tc.kind, tc.source, tc.current, tc.next)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("期望放行，实际返回错误: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("期望 %v，实际 %v", tc.wantErr, err)
			}
		})
	}
}
