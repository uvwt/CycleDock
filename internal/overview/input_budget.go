package overview

import "encoding/json"

// MaxModelInputBytes 是概要模型输入 JSON 的字节上界。
//
// 为什么需要它：输入体积直接决定单次生成的耗时与超时风险。生产默认项目实测到过 62KB
// 输入（24 张卡 + 18 条上下文消息接近条数上限时的合成测量约 31KB，真实项目更高），
// 配合高思考档与长请求超时，一次请求很容易跑满整个生成预算。
//
// 这个上界不是安全限制（不校验、不放宽任何结构校验），只决定「先给模型哪些事实」：
// 它是 BuildModelInput 之后的一道确定性裁剪，输出仍是同一个 ModelInput 类型，
// 解析与校验逻辑完全不变。
//
// 32KB → 35KB（2026-12-22）。体积依据（可实测复核）：跨卡判断契约（每条的 card_state、
// 消息的 created_at、assessment_verdicts 枚举与判断上限表）让同一份生产规模合成输入
// （66 条目 / 8 条上下文消息，agent 包 overhead scale 夹具）从 32624 字节涨到约 34662
// 字节，在旧 32KB 上界下会开始裁条目（裁掉 7 条）。条目是模型唯一可引用的键，也是判断
// 证据的来源，被裁掉就等于「覆盖全部事实」失效，所以上界按契约增量同步抬高，保持与
// 调整前一样的增量余量（本次实测未裁剪时余量约 1.1KB）。幅面仍远低于驱动该上界的
// 62KB 生产观测值，单次输入体积增幅约 9%。
const MaxModelInputBytes = 35 * 1024

// 裁剪保底：宁可保留核心事实，也不把输入裁成无内容的空壳。
const (
	// minContextMessages 是上下文消息的保底条数：最早的消息先丢，保留最近的对话片段。
	minContextMessages = 8
	// minModelItems 是事实/运行态条目的保底条数：条目是概要唯一可引用的键，
	// 裁到 0 会让模型无内容可排，所以只裁到保底为止。
	minModelItems = 6
)

// InputTrimStats 记录一次裁剪实际丢了什么，用于日志归因；它不含任何内容正文。
type InputTrimStats struct {
	// Applied 表示是否真的发生了裁剪。
	Applied         bool
	DroppedMessages int
	DroppedCheckins int
	DroppedRoutine  int
	DroppedItems    int
	DroppedPrevious int
	BytesBefore     int
	BytesAfter      int
	StillOverBudget bool
}

// CapModelInput 把模型输入裁剪到不超过 maxBytes 字节（按 json 序列化长度计），
// 并返回裁剪统计。裁剪顺序按「丢了也不影响正确性」的优先级：
//
//  1. 上一次版式参考（previous_aside/previous_sections/previous_intro/previous_summary）——
//     只是版式连续性提示，丢了最多让版式换一种；
//  2. 上下文消息里最旧的部分（保底保留最近 minContextMessages 条）；
//  3. 巡检与例行尾部（它们是条目状态的重复叙述，条目本身仍在）；
//  4. 条目尾部（保底保留 minModelItems 条，条目是模型唯一可引用的键）。
//
// 组件规格、限制表、指标键、进度键永不裁剪：它们是校验语义的一部分。
func CapModelInput(input ModelInput, maxBytes int) (ModelInput, InputTrimStats) {
	stats := InputTrimStats{}
	before := inputBytes(input)
	stats.BytesBefore = before
	if maxBytes <= 0 || before <= maxBytes {
		stats.BytesAfter = before
		return input, stats
	}
	stats.Applied = true
	size := before
	// 每一步之后重新测量，保证任何一步都不会白做，也不会一次裁过头。
	measure := func() bool {
		size = inputBytes(input)
		stats.BytesAfter = size
		return size <= maxBytes
	}
	if len(input.PreviousAside) > 0 {
		stats.DroppedPrevious += len(input.PreviousAside)
		input.PreviousAside = nil
		if measure() {
			return input, stats
		}
	}
	if len(input.PreviousSections) > 0 {
		stats.DroppedPrevious += len(input.PreviousSections)
		input.PreviousSections = nil
		if measure() {
			return input, stats
		}
	}
	if input.PreviousIntro != "" {
		stats.DroppedPrevious++
		input.PreviousIntro = ""
		if measure() {
			return input, stats
		}
	}
	if input.PreviousSummary != "" {
		stats.DroppedPrevious++
		input.PreviousSummary = ""
		if measure() {
			return input, stats
		}
	}
	// 上下文消息按「最近活跃优先」排列：卡片按最新消息序号倒序、卡内消息也按序号倒序，
	// 因此从尾部丢掉的正是最久未活跃的卡片消息，保留最近的对话片段。
	for len(input.ContextMessages) > minContextMessages {
		input.ContextMessages = input.ContextMessages[:len(input.ContextMessages)-1]
		stats.DroppedMessages++
		if measure() {
			return input, stats
		}
	}
	for len(input.Routine) > 0 {
		input.Routine = input.Routine[:len(input.Routine)-1]
		stats.DroppedRoutine++
		if measure() {
			return input, stats
		}
	}
	for len(input.Checkins) > 0 {
		input.Checkins = input.Checkins[:len(input.Checkins)-1]
		stats.DroppedCheckins++
		if measure() {
			return input, stats
		}
	}
	for len(input.Items) > minModelItems {
		input.Items = input.Items[:len(input.Items)-1]
		stats.DroppedItems++
		if measure() {
			return input, stats
		}
	}
	stats.StillOverBudget = inputBytes(input) > maxBytes
	stats.BytesAfter = inputBytes(input)
	return input, stats
}

// inputBytes 返回输入的序列化字节数；序列化失败时按 0 处理，
// 真正的序列化错误仍由调用方原来的 marshal 路径报告。
func inputBytes(input ModelInput) int {
	payload, err := json.Marshal(input)
	if err != nil {
		return 0
	}
	return len(payload)
}
