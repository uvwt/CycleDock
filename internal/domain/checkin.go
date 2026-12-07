package domain

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// CheckinCriteriaMaxLength 是一句话判定条件的长度上限；
// 该字段只承载人工写下的判断尺度，不是长文档或脚本入口。
const CheckinCriteriaMaxLength = 500

var ErrCheckinCriteriaTooLong = errors.New("check-in criteria is too long")

// ErrCheckinCriteriaLocked 表示本轮执行无权改写已存在的巡检判定条件：
// 只有用户明确提出要求时才能改，巡检自身不能顺手调整判定标准或覆盖人工修改。
var ErrCheckinCriteriaLocked = errors.New("check-in criteria can only be changed on an explicit user request")

// NormalizeCheckinCriteria 统一空值语义：空白视为未配置（返回空串），
// 其余按用户原话保留换行与标点，仅去掉首尾空白。
func NormalizeCheckinCriteria(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if utf8.RuneCountInString(value) > CheckinCriteriaMaxLength {
		return "", ErrCheckinCriteriaTooLong
	}
	return value, nil
}

// CheckinCriteriaWriteDecision 集中承载 Agent 侧写判定条件的确定性边界。
//
// 规则（与卡片描述里确认的口径一致，不依赖提示词）：
//   - 只有 Ongoing 卡才承载巡检判定条件；
//   - 定时巡检轮（schedule）一律不得新增或改写判定条件；
//   - 已经存在的条件只有用户消息轮（human）才能改，避免 Agent 覆盖人工修改；
//   - 未配置时允许当前轮按已明确口径首次拟写（创建/配置巡检的那一轮）。
//
// 返回 nil 表示允许写入；next 与 current 相同视为无变化的合法提交。
func CheckinCriteriaWriteDecision(kind CardKind, turnSource TurnSource, current, next string) error {
	if kind != CardKindOngoing {
		return fmt.Errorf("%w: check-in criteria require ongoing card", ErrInvalidTransition)
	}
	if next == current {
		return nil
	}
	if turnSource == TurnSourceSchedule {
		return fmt.Errorf("%w: scheduled check-in turns cannot write check-in criteria", ErrCheckinCriteriaLocked)
	}
	if current != "" && turnSource != TurnSourceHuman {
		return fmt.Errorf("%w: an existing check-in criteria can only be changed on a user turn", ErrCheckinCriteriaLocked)
	}
	return nil
}
