"""来源标签旁「查看卡片」入口的浏览器校验与截图。

用法：npm run build && node e2e/mock-server.mjs &&
     uv run --with playwright python e2e/turn-origin-card-link-proof.py http://127.0.0.1:4188

只打隔离 fixture（e2e/mock-server.mjs）：在 Playwright 路由层把 todo-1 的详情响应改写成
截图里的两种相邻消息——上一轮「后续跟进待人工确认」（正文只有说明）、当前轮「子任务回调」
（正文已经有一张子卡大卡片）。不改公用 fixture，也不触碰真实卡片或生产配置。
"""

import json
import sys
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:4188"
CARD_URL = BASE + "/cards/demo-project/todo-1"
DETAIL_PATH = "/api/v1/cards/todo-1"
TRACE_PATH = "/api/v1/cards/todo-1/attempts/attempt-running/trace"
OUT = Path(__file__).resolve().parent.parent / "browser-proof"
OUT.mkdir(exist_ok=True)

# 子任务回调：指向另一个项目里的待办卡，正文里已经渲染了同一张子卡的大卡片。
REVIEW = {
    "source": "system",
    "kind": "review",
    "card_id": "todo-b",
    "card_title": "准备发布清单",
    "content": "子任务终态回调：准备发布清单（todo-b）已进入 Review。\ncard_id=todo-b\nkind=todo\noutcome=review",
    "created_at": "2026-12-19T06:00:00Z",
}
REVIEW_BODY = (
    "**子任务已进入 Review**\n\n"
    "准备清单已核对，改动、备份和回滚步骤都补上了。\n\n"
    "[准备发布清单](/cards/demo-project-b/todo-b)"
)
# 后续跟进待人工确认：只有说明，正文没有任何卡片。
NOTICE = {
    "source": "system",
    "kind": "notice",
    "card_id": "ongoing-1",
    "card_title": "每天检查服务器健康",
    "filtered": True,
    "content": "[后续跟进待人工确认] 每天检查服务器健康（card_id=ongoing-1）\nfollowup_id=followup-demo\nround=1",
    "created_at": "2026-12-19T06:05:00Z",
}
NOTICE_BODY = "巡检卡停在需要你确认的一步：今天是否继续按昨晚的补充项执行。"
# 时间线就绪锚点：改写后的待人工确认正文，不受回调正文改动影响。
ANCHOR = "巡检卡停在需要你确认的一步"


def rewrite_detail(payload):
    for event in payload.get("timeline", []):
        if event.get("id") == "event-10":
            event["content"] = NOTICE_BODY
        if event.get("id") == "event-5":
            event["content"] = REVIEW_BODY
    current = payload.get("current_attempt")
    if current and current.get("id") == "attempt-running":
        current["origin"] = REVIEW
    for attempt in payload.get("attempt_history", []):
        if attempt.get("id") == "attempt-completed":
            attempt["origin"] = NOTICE
    return payload


def trace_payload():
    return {
        "origin": REVIEW,
        "attempt_id": "attempt-running",
        "turn_id": "turn-running",
        "status": "running",
        "started_at": "2026-12-19T05:52:00Z",
        "model_calls": [],
        "model_call_count": 0,
        "compaction_count": 0,
        "total_input_tokens": 0,
        "total_output_tokens": 0,
    }


def path_of(url):
    return "/" + url.split("://", 1)[1].split("/", 1)[1].split("?", 1)[0]


def open_page(browser, width, height):
    page = browser.new_page(viewport={"width": width, "height": height})
    errors = []
    page.on("pageerror", lambda error: errors.append(str(error)))

    def handle(route):
        path = path_of(route.request.url)
        if path == DETAIL_PATH:
            original = route.fetch()
            payload = rewrite_detail(original.json())
            route.fulfill(status=200, content_type="application/json", body=json.dumps(payload, ensure_ascii=False))
            return
        if path == TRACE_PATH:
            route.fulfill(status=200, content_type="application/json", body=json.dumps(trace_payload(), ensure_ascii=False))
            return
        if path == TRACE_PATH + "/events":
            route.fulfill(status=200, content_type="application/json", body=json.dumps({"events": []}))
            return
        route.continue_()

    page.route("**/api/v1/cards/todo-1**", handle)
    page.goto(CARD_URL)
    page.get_by_text(ANCHOR).first.wait_for()
    page.wait_for_timeout(600)
    return page, errors


def entries(page):
    return page.locator("[data-turn-origin-card]")


def body_text(page):
    return page.locator("body").inner_text()


def check_entries(page, failures, label):
    found = entries(page)
    targets = [found.nth(i).get_attribute("data-turn-origin-card") for i in range(found.count())]
    if sorted(targets) != ["ongoing-1", "todo-b"]:
        failures.append(f"{label} 入口目标不对：{targets}")
    labels = [found.nth(i).inner_text() for i in range(found.count())]
    if any("查看卡片" not in text for text in labels):
        failures.append(f"{label} 入口文案不是「查看卡片」：{labels}")
    # 两个入口分别紧跟在各自的来源标签后面。
    review_row = page.locator("[data-turn-origin='review']").first
    notice_row = page.locator("[data-turn-origin='notice']").first
    if review_row.locator("[data-turn-origin-card='todo-b']").count() != 1:
        failures.append(f"{label} 子任务回调旁没有 todo-b 入口")
    if notice_row.locator("[data-turn-origin-card='ongoing-1']").count() != 1:
        failures.append(f"{label} 待人工确认旁没有 ongoing-1 入口")
    if "子任务回调" not in review_row.inner_text():
        failures.append(f"{label} 子任务回调标签丢了")
    if "后续跟进待人工确认" not in notice_row.inner_text():
        failures.append(f"{label} 待人工确认标签丢了")
    # 正文里本来就有的那张大卡片保持原样，入口不会再插第二张。
    body_cards = page.locator("[class*='group/card']").count()
    if body_cards != 1:
        failures.append(f"{label} 正文大卡片数量不是 1：{body_cards}")
    # 收起状态（没有展开链路追踪）就能用入口，且不把触发原文摊在气泡里。
    if "触发原文" in body_text(page):
        failures.append(f"{label} 收起状态就露出了触发原文")


def click_entry(page, card_id, title, failures, label):
    page.locator(f"[data-turn-origin-card='{card_id}']").click()
    page.wait_for_timeout(500)
    if f"/cards/{card_id}" not in page.url and not page.url.endswith(card_id):
        failures.append(f"{label} 点开后没跳到 {card_id}：{page.url}")
    # 窄屏把目标卡标题收进折叠区域，按页面文本判定到位，避免依赖具体可见性实现。
    try:
        page.wait_for_function(
            "([needle]) => document.body.innerText.includes(needle)",
            arg=title,
            timeout=8000,
        )
    except Exception:
        failures.append(f"{label} 目标卡标题 {title!r} 没出现：{page.url}")


def open_main_chat(page):
    page.goto(CARD_URL)
    page.get_by_text(ANCHOR).first.wait_for()
    page.wait_for_timeout(400)


def main():
    failures = []
    with sync_playwright() as engine:
        browser = engine.chromium.launch(headless=True)
        for size, width, height in (("desktop", 1280, 900), ("narrow", 390, 844)):
            page, errors = open_page(browser, width, height)
            check_entries(page, failures, size)
            # 把两个入口挪到视野中间，截图要能直接看清来源标签与小入口的相对位置。
            page.locator("[data-turn-origin-card='todo-b']").evaluate(
                "el => el.scrollIntoView({block: 'center'})"
            )
            page.wait_for_timeout(300)
            page.screenshot(path=str(OUT / f"turn-origin-card-link-{size}.png"))

            # 第一个入口（子任务回调）跳到另一个项目里的子卡，而不是停在主聊天。
            click_entry(page, "todo-b", "准备发布清单", failures, f"{size}/review")
            page.screenshot(path=str(OUT / f"turn-origin-card-link-{size}-target.png"))
            if page.locator("[role='dialog']").count() > 0:
                failures.append(f"{size}/review 点入口时弹出了验收/确认对话框")

            # 回到主聊天并刷新：入口来自结构化来源，刷新历史后仍在。
            open_main_chat(page)
            page.reload()
            page.get_by_text(ANCHOR).first.wait_for()
            page.wait_for_timeout(400)
            check_entries(page, failures, f"{size}/reload")
            page.locator("[data-turn-origin-card='ongoing-1']").evaluate(
                "el => el.scrollIntoView({block: 'center'})"
            )
            page.wait_for_timeout(300)
            page.screenshot(path=str(OUT / f"turn-origin-card-link-{size}-reload.png"))
            if "触发原文" in body_text(page):
                failures.append(f"{size}/reload 刷新后顺带把原文展开了")

            # 第二个入口（待人工确认）只跳它自己的目标卡。
            click_entry(page, "ongoing-1", "每天检查服务器健康", failures, f"{size}/notice")

            # 原文展开仍然独立可用：链路追踪里能看到触发原文与关联任务。
            open_main_chat(page)
            page.locator("button").filter(has_text="›").last.click()
            page.wait_for_timeout(1200)
            panel_text = body_text(page)
            if "本轮触发" not in panel_text or "触发原文" not in panel_text:
                failures.append(f"{size}/trace 链路追踪没有触发原文")
            page.screenshot(path=str(OUT / f"turn-origin-card-link-{size}-trace.png"))
            page.locator("a[href*='/cards/']").filter(has_text="准备发布清单").last.click()
            page.wait_for_timeout(500)
            if "todo-b" not in page.url:
                failures.append(f"{size}/trace 关联任务链接跳错：{page.url}")

            if errors:
                failures.append(f"{size} 页面错误：{errors[:2]}")
            page.close()
        browser.close()
    if failures:
        for failure in failures:
            print("FAIL:", failure)
        return 1
    print("OK: 相邻两种消息各自跳到自己的子卡，刷新后仍在，原文展开与入口互不干扰")
    return 0


if __name__ == "__main__":
    sys.exit(main())
