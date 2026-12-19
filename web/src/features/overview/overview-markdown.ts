/**
 * 首页工作台受限 Markdown 的白名单解析器（纯函数，输出受控 AST）。
 *
 * 约定：
 *  - 只解析标题（# / ## / ###）、有序/无序列表、段落；
 *  - 行内只解析 **加粗**、`行内代码`、[文字](/站内相对链接)；
 *  - 其它一切字符都按纯文本输出，渲染层只用 React 文本节点，绝不使用 innerHTML；
 *  - 站内链接只接受后端同样的路径白名单（/chat|plans|cards/<project>/<card>[?event=<uuid>]），
 *    不合法/外部/协议相对链接降级为纯文字；
 *  - 未闭合的 ** 或 ` 原样作为文本，输出块数/字符数有上限。
 */

export type MarkdownInline =
  | { type: "text"; text: string }
  | { type: "bold"; spans: MarkdownInline[] }
  | { type: "code"; text: string }
  | { type: "link"; href: string; label: string };

export type MarkdownBlock =
  | { type: "heading"; level: 1 | 2 | 3; spans: MarkdownInline[] }
  | { type: "paragraph"; spans: MarkdownInline[] }
  | { type: "list"; ordered: boolean; items: MarkdownInline[][] };

const UUID_PATTERN = "[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}";
// 路径段：真实 ID 是 UUID（后端只放行 UUID），这里同时容忍测试夹具里的短 ID，
// 但路径前缀、站内绝对路径与 event 锚点格式仍然严格白名单。
const ID_SEGMENT = "[A-Za-z0-9_-]{1,64}";
const SITE_HREF = new RegExp(
  `^/(chat|plans|cards)/${ID_SEGMENT}/${ID_SEGMENT}(\\?event=${UUID_PATTERN})?$`,
);

/** 与后端 catalog.go 的文本上限对应，避免超长输入拖垮渲染。 */
export const MARKDOWN_MAX_CHARS = 400;
export const MARKDOWN_MAX_BLOCKS = 24;
export const MARKDOWN_MAX_INLINE_ITEMS = 80;

export function isAllowedSiteHref(href: string): boolean {
  if (!href || href.length > 240) return false;
  if (href.includes("//") || href.includes("..") || /[\s\\]/.test(href)) return false;
  return SITE_HREF.test(href);
}

function clampText(text: string): string {
  const trimmed = text.replace(/\r\n?/g, "\n");
  if (trimmed.length <= MARKDOWN_MAX_CHARS) return trimmed;
  return `${trimmed.slice(0, MARKDOWN_MAX_CHARS)}…`;
}

/** 从 text[start] 处尝试读出一个 [label](target)；括号按深度配对，读不出返回 null。 */
function readLinkAt(
  text: string,
  start: number,
): { label: string; href: string; end: number } | null {
  if (text[start] !== "[") return null;
  const labelEnd = text.indexOf("]", start + 1);
  if (labelEnd < 0 || labelEnd - start - 1 < 1 || labelEnd - start - 1 > 120) return null;
  const label = text.slice(start + 1, labelEnd);
  if (label.includes("\n") || label.includes("[")) return null;
  if (text[labelEnd + 1] !== "(") return null;
  let depth = 0;
  for (let i = labelEnd + 1; i < text.length && i - labelEnd <= 242; i += 1) {
    const ch = text[i];
    if (ch === "\n" || ch === " " || ch === "\t") return null;
    if (ch === "(") depth += 1;
    else if (ch === ")") {
      depth -= 1;
      if (depth === 0) {
        const href = text.slice(labelEnd + 2, i);
        if (!href) return null;
        return { label, href, end: i + 1 };
      }
    }
  }
  return null;
}

/** 行内解析：加粗 / 行内代码 / 站内链接；其余按文本输出。 */
export function parseMarkdownInline(source: string): MarkdownInline[] {
  const text = clampText(source);
  const spans: MarkdownInline[] = [];
  let buffer = "";
  const flush = () => {
    if (buffer) {
      spans.push({ type: "text", text: buffer });
      buffer = "";
    }
  };
  let index = 0;
  while (index < text.length) {
    // 站内链接 [label](/path)：手动配对括号（目标里可能带括号，如 javascript:alert(1)），
    // 不合法/外部/越权链接一律整段降级成纯文字标签，绝不生成 <a>。
    const link = readLinkAt(text, index);
    if (link) {
      if (isAllowedSiteHref(link.href)) {
        flush();
        spans.push({ type: "link", href: link.href, label: link.label });
      } else {
        buffer += link.label;
      }
      index = link.end;
      continue;
    }
    // 加粗 **text**（未闭合按普通文本处理）
    if (text.startsWith("**", index)) {
      const closing = text.indexOf("**", index + 2);
      if (closing > index + 2) {
        const inner = text.slice(index + 2, closing);
        flush();
        spans.push({ type: "bold", spans: parseMarkdownInline(inner) });
        index = closing + 2;
        continue;
      }
    }
    // 行内代码 `code`
    if (text[index] === "`") {
      const closing = text.indexOf("`", index + 1);
      if (closing > index + 1) {
        const inner = text.slice(index + 1, closing);
        flush();
        spans.push({ type: "code", text: inner });
        index = closing + 1;
        continue;
      }
    }
    buffer += text[index];
    index += 1;
  }
  flush();
  if (spans.length > MARKDOWN_MAX_INLINE_ITEMS) {
    return spans.slice(0, MARKDOWN_MAX_INLINE_ITEMS);
  }
  return spans;
}

/** 块级解析：标题 / 列表 / 段落。无法识别的行按段落文本处理。 */
export function parseMarkdown(source: string): MarkdownBlock[] {
  const text = clampText(source || "");
  if (!text.trim()) return [];
  const blocks: MarkdownBlock[] = [];
  let paragraph: string[] = [];
  let list: { ordered: boolean; items: string[] } | null = null;

  const flushParagraph = () => {
    if (paragraph.length === 0) return;
    blocks.push({ type: "paragraph", spans: parseMarkdownInline(paragraph.join(" ")) });
    paragraph = [];
  };
  const flushList = () => {
    if (!list) return;
    blocks.push({
      type: "list",
      ordered: list.ordered,
      items: list.items.map((item) => parseMarkdownInline(item)),
    });
    list = null;
  };

  for (const rawLine of text.split("\n")) {
    const line = rawLine.trim();
    if (!line) {
      flushParagraph();
      flushList();
      continue;
    }
    const heading = /^(#{1,3})\s+(.*)$/.exec(line);
    if (heading) {
      flushParagraph();
      flushList();
      blocks.push({
        type: "heading",
        level: heading[1].length as 1 | 2 | 3,
        spans: parseMarkdownInline(heading[2]),
      });
      continue;
    }
    const unordered = /^[-*•]\s+(.*)$/.exec(line);
    const ordered = /^\d{1,2}[.)]\s+(.*)$/.exec(line);
    if (unordered || ordered) {
      flushParagraph();
      const isOrdered = Boolean(ordered);
      if (!list || list.ordered !== isOrdered) {
        flushList();
        list = { ordered: isOrdered, items: [] };
      }
      list.items.push((unordered ? unordered[1] : ordered![1]).trim());
      continue;
    }
    flushList();
    paragraph.push(line);
  }
  flushParagraph();
  flushList();
  if (blocks.length > MARKDOWN_MAX_BLOCKS) return blocks.slice(0, MARKDOWN_MAX_BLOCKS);
  return blocks;
}
