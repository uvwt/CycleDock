"""「本轮触发」联动改动后的会话界面浏览器校验与截图。

用法：npm run build && node e2e/mock-server.mjs && \
     uv run --with playwright python e2e/turn-origin-proof.py http://[IP]:4188

只打隔离 fixture（e2e/mock-server.mjs）：本脚本在 Playwright 路由层临时改写
todo-1 当前轮次的 trace 概览，展示「跟催类系统触发」「事件类触发」与「确无信息」三种
origin，不改公用 fixture、不触碰任何真实卡片或生产配置。
"""

import json
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://[IP]:4188"
CARD = "todo-1"
CARD_URL = BASE + "/cards/demo-project/" + CARD
TRACE_PATH = f"/api/v1/cards/{CARD}/attempts/attempt-running/trace"
OUT = Path(__file__).resolve().parent.parent / "browser-proof"
OUT.mkdir(exist_ok=True)

NOW = datetime.now(timezone.utc)


def iso(value):
    return value.strftime("%Y-%m-%dT%H:%M:%SZ")


def overview(origin):
    return {
        "origin": origin,
        "attempt_id": "attempt-running",
        "turn_id": "turn-running",
        "status": "running",
        "started_at": iso(NOW - timedelta(minutes=8)),
        "model_calls": [],
        "model_call_count": 0,
        "compaction_count": 0,
        "total_input_tokens": 0,
        "total_output_tokens": 0,
    }


# 跟催类系统触发：target 就是本卡，类别与关联子卡来自跟催内容，原文已裁剪内部规则。
FOLLOWUP = {
    "source": "system",
    "created_at": iso(NOW - timedelta(seconds=40)),
    "kind": "followup",
    "card_id": "todo-b",
    "card_title": "核对 RN 日志并记录结论",
    "filtered": True,
    "content": "子卡「核对 RN 日志并记录结论」已进入 Review：exec_command 取回最近 24 小时日志，"
    "没有新增报错，请核对结论后决定是否合入。",
}

# 事件类触发：只有重算出来的人类可读摘要，没有原文。
WAKEUP = {
    "source": "trigger",
    "created_at": iso(NOW - timedelta(minutes=3)),
    "kind": "wakeup",
    "summary": True,
    "content": "延时自唤醒：复查 PR #176 的 CI 结果（等待 github:uvwt/CycleDock:pr:176:ci_completed，超时 60 分钟）",
}

# 确无有效信息：只剩来源与时间，整块不应渲染。
EMPTY = {
    "source": "system",
    "created_at": iso(NOW),
    "content": None,
}

EXPECTED = {
    "followup": ["系统触发 · 后续跟进核查", "关联任务", "核对 RN 日志并记录结论", "触发原文（已过滤）"],
    "wakeup": ["事件触发 · 延时自唤醒", "触发摘要", "PR #176"],
}


def open_panel(browser, origin, width, height):
    page = browser.new_page(viewport={"width": width, "height": height})
    errors = []
    page.on("pageerror", lambda error: errors.append(str(error)))

    def handle(route):
        path = "/" + route.request.url.split("://", 1)[1].split("/", 1)[1].split("?", 1)[0]
        if path == TRACE_PATH:
            route.fulfill(
                status=200,
                content_type="application/json",
                body=json.dumps(overview(origin), ensure_ascii=False),
            )
            return
        if path == TRACE_PATH + "/events":
            route.fulfill(status=200, content_type="application/json", body=json.dumps({"events": []}))
            return
        route.continue_()

    page.route("**/api/v1/cards/todo-1/**", handle)
    page.goto(CARD_URL)
    page.get_by_text("已经找到日志目录，正在分析错误频次。").first.wait_for()
    # 气泡顶部的执行时长胶囊是链路追踪入口。
    page.locator("button").filter(has_text="›").last.click()
    page.wait_for_timeout(1200)
    return page, errors


def main():
    failures = []
    with sync_playwright() as engine:
        browser = engine.chromium.launch(headless=True)
        for case, origin in (("followup", FOLLOWUP), ("wakeup", WAKEUP)):
            for size, width, height in (("desktop", 1280, 900), ("narrow", 390, 844)):
                page, errors = open_panel(browser, origin, width, height)
                text = page.locator("body").inner_text()
                block = text.split("本轮触发", 1)[1] if "本轮触发" in text else ""
                for needle in EXPECTED[case]:
                    if needle not in block:
                        failures.append(f"{case}/{size} 缺少 {needle!r}")
                if not block:
                    failures.append(f"{case}/{size} 未渲染「本轮触发」")
                if errors:
                    failures.append(f"{case}/{size} 页面错误 {errors[:2]}")
                shot = OUT / f"turn-origin-{case}-{size}.png"
                page.screenshot(path=str(shot))
                print(f"[{case}/{size}] {shot.name}")
                page.close()
        page, errors = open_panel(browser, EMPTY, 1280, 900)
        text = page.locator("body").inner_text()
        if "本轮触发" in text:
            failures.append("empty/desktop 仍然渲染了「本轮触发」空壳")
        page.screenshot(path=str(OUT / "turn-origin-empty-desktop.png"))
        print("[empty/desktop] turn-origin-empty-desktop.png")
        page.close()
        browser.close()
    if failures:
        for failure in failures:
            print("FAIL:", failure)
        return 1
    print("OK: 跟催类、事件类都有内容，无信息的系统触发不渲染空壳")
    return 0


if __name__ == "__main__":
    sys.exit(main())
