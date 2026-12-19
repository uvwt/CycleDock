package overview

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

// 受限 Markdown 子集的后端校验：
//   - 允许：标题（# / ## / ###）、有序/无序列表、加粗（**text**）、行内代码（`code`）、
//     站内链接（[label](/chat|plans|cards/<project>/<card>) 或带 ?event=<uuid>）。
//   - 拒绝：任何原始标签（< >）、图片（![）、外部 URL（http/https/协议相对 //）、脚本协议、
//     内联 HTML/样式属性与代码围栏。
//   - 站内链接必须能解析到当前真实存在的卡片（以及该卡片上的真实消息事件），
//     解析失败的链接按纯文本降级（只保留标签文字），不会报错也不会变成可点链接。

var (
	markdownLinkPattern   = regexp.MustCompile(`\[([^\[\]\n]{1,120})\]\(([^()\s]{1,240})\)`)
	markdownUUIDPattern   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	markdownUnsafeTokens  = []string{"<", ">", "![", "javascript:", "vbscript:", "data:", "http://", "https://", "//", "```", "&#", "onerror=", "onload=", "style=", "srcdoc="}
	markdownSitePathOrder = map[string]string{"chat": "discussion", "plans": "ongoing", "cards": "todo"}
)

// markdownResolver 用当前真实卡片/消息校验站内链接；由程序从数据库事实构建，不来自模型。
type markdownResolver struct {
	projectID string
	cards     map[string]store.OverviewCard
}

func buildMarkdownResolver(source store.ProjectOverviewSource) markdownResolver {
	resolver := markdownResolver{
		projectID: source.ProjectID.String(),
		cards:     make(map[string]store.OverviewCard, len(source.Cards)),
	}
	for _, card := range source.Cards {
		resolver.cards[card.ID.String()] = card
	}
	return resolver
}

// resolveTarget 校验并规范化站内链接目标；解析不到真实卡片/消息时返回 false。
func (r markdownResolver) resolveTarget(target string) (string, bool) {
	if target == "" || !strings.HasPrefix(target, "/") || strings.ContainsAny(target, "\\ \t\n") || strings.Contains(target, "..") {
		return "", false
	}
	path := target
	eventID := ""
	if idx := strings.IndexByte(target, '?'); idx >= 0 {
		path = target[:idx]
		query := target[idx+1:]
		if !strings.HasPrefix(query, "event=") {
			return "", false
		}
		eventID = strings.TrimPrefix(query, "event=")
		if !markdownUUIDPattern.MatchString(eventID) {
			return "", false
		}
	}
	segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(segments) != 3 {
		return "", false
	}
	expectedKind, ok := markdownSitePathOrder[segments[0]]
	if !ok {
		return "", false
	}
	if !strings.EqualFold(segments[1], r.projectID) {
		return "", false
	}
	if !markdownUUIDPattern.MatchString(segments[2]) {
		return "", false
	}
	card, ok := r.cards[strings.ToLower(segments[2])]
	if !ok || card.Kind != expectedKind {
		return "", false
	}
	canonical := "/" + segments[0] + "/" + segments[1] + "/" + strings.ToLower(segments[2])
	if eventID == "" {
		return canonical, true
	}
	if card.Kind != "discussion" {
		return "", false
	}
	eventUUID, err := uuid.Parse(eventID)
	if err != nil {
		return "", false
	}
	for _, message := range card.Messages {
		if message.EventID == eventUUID {
			return canonical + "?event=" + strings.ToLower(eventID), true
		}
	}
	return "", false
}

// sanitizeMarkdown 校验模型输出的受限 Markdown 文本；无法解析的站内链接降级为纯文字。
func sanitizeMarkdown(field, raw string, limit int, resolver markdownResolver) (string, error) {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	cleaned := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			if blank || len(cleaned) == 0 {
				continue
			}
			blank = true
			cleaned = append(cleaned, "")
			continue
		}
		blank = false
		cleaned = append(cleaned, line)
	}
	for len(cleaned) > 0 && cleaned[len(cleaned)-1] == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}
	text = strings.Join(cleaned, "\n")
	if text == "" {
		return "", nil
	}
	lower := strings.ToLower(text)
	for _, token := range markdownUnsafeTokens {
		if strings.Contains(lower, token) {
			return "", fmt.Errorf("overview %s contains disallowed markup", field)
		}
	}
	links := markdownLinkPattern.FindAllStringSubmatchIndex(text, -1)
	if len(links) > maxMarkdownLinks {
		return "", fmt.Errorf("overview %s has too many links", field)
	}
	var out strings.Builder
	last := 0
	for _, loc := range links {
		out.WriteString(text[last:loc[0]])
		label := text[loc[2]:loc[3]]
		target := text[loc[4]:loc[5]]
		if canonical, ok := resolver.resolveTarget(target); ok {
			out.WriteString("[" + label + "](" + canonical + ")")
		} else {
			// 解析不到真实卡片/消息：降级为纯文本标签，不保留链接。
			out.WriteString(label)
		}
		last = loc[1]
	}
	out.WriteString(text[last:])
	text = out.String()
	if strings.Contains(text, "](") && !markdownLinkPattern.MatchString(text) {
		return "", fmt.Errorf("overview %s contains malformed link", field)
	}
	if strings.Contains(text, "![") {
		return "", fmt.Errorf("overview %s contains disallowed image", field)
	}
	if limit > 0 && utf8.RuneCountInString(text) > limit {
		text = strings.TrimSpace(string([]rune(text)[:limit])) + "…"
	}
	return text, nil
}
