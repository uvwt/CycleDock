"""开工方向气泡与 60 秒静默汇报改动后的会话界面浏览器校验与截图。

用法：npm run build && node e2e/mock-server.mjs && \
     uv run --with playwright python e2e/progress-direction-proof.py http://127.0.0.1:4188

只打隔离 fixture（e2e/mock-server.mjs）：本脚本在 Playwright 路由层临时改写
todo-b 的会话详情/时间线响应，展示「方向 → 等待中 → 进度 → 完成」四个状态，
不改公用 fixture、不触碰任何真实卡片或生产配置。
前端已去掉等待状态文案与等待秒数：等待期间气泡始终是原来的三点加载态。
"""

import json
import re
import sys
import unittest
import urllib.parse
import urllib.request
from datetime import datetime, timedelta, timezone
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:4188"
if len(sys.argv) > 1:
    sys.argv.pop(1)

OUT = Path(__file__).resolve().parent.parent / "browser-proof"
CARD_URL = BASE + "/cards/demo-project/todo-b"
CARD_API = "/api/v1/cards/todo-b"

HUMAN_TEXT = "请检查 RN 服务器最近的错误日志，确认有没有异常。"
DIRECTION_TEXT = "我先核对日志范围和机器状态，确认后再回报结论。"
PROGRESS_TEXT = "已确认最近 24 小时没有新的错误，正在核对容器退出原因。"
FINAL_TEXT = "检查完成：错误日志没有新增报错，容器也没有异常退出。"
# 被删掉的等待状态/阶段文案与计时，任何一个出现都算回归。
REMOVED_WAIT_COPY = [
    "等待模型响应",
    "正在执行工具",
    "已等待",
    "等待执行",
]

NOW = datetime.now(timezone.utc)
START = NOW - timedelta(seconds=12)


def iso(value):
    return value.strftime("%Y-%m-%dT%H:%M:%SZ")


def message_event(event_id, sequence, content, end_turn):
    return {
        "id": event_id,
        "sequence": sequence,
        "type": "message",
        "attempt_id": "attempt-running",
        "actor_kind": "cycle_agent",
        "actor_name": "Cycle",
        "content": content,
        "message": {"type": "text", "content": content, "end_turn": end_turn},
        "created_at": iso(NOW),
    }


def build_timeline(state):
    rows = [
        {
            "id": "event-3",
            "sequence": 1,
            "type": "comment",
            "content": HUMAN_TEXT,
            "actor_kind": "human",
            "actor_name": "测试用户",
            "created_at": iso(NOW - timedelta(seconds=13)),
        },
    ]
    if state != "question":
        rows.append(message_event("event-direction", 2, DIRECTION_TEXT, False))
    if state in ("progress", "completed"):
        rows.append(message_event("event-progress", 3, PROGRESS_TEXT, False))
    if state == "completed":
        rows.append(message_event("event-final", 4, FINAL_TEXT, True))
    return rows


def build_detail(base, state):
    detail = json.loads(json.dumps(base))
    detail["timeline"] = build_timeline(state)
    detail["pending_turns"] = []
    running_attempt = {
        "id": "attempt-running",
        "turn_id": "turn-running",
        "source_event_id": "event-3",
        "attempt_number": 1,
        "reason": "initial",
        "status": "running",
        "created_at": iso(START),
        "started_at": iso(START),
    }
    if state == "completed":
        detail["current_attempt"] = None
        detail["card"]["current_attempt_status"] = None
        detail["attempt_history"] = [
            {
                "id": "attempt-running",
                "turn_id": "turn-running",
                "source_event_id": "event-3",
                "attempt_number": 1,
                "reason": "initial",
                "status": "completed",
                "created_at": iso(START),
                "started_at": iso(START),
                "finished_at": iso(NOW),
            }
        ]
    else:
        detail["current_attempt"] = running_attempt
        detail["card"]["current_attempt_status"] = "running"
        detail["attempt_history"] = []
    return detail


class ProgressDirectionProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.base_detail = json.loads(
            urllib.request.urlopen(BASE + CARD_API, timeout=10).read()
        )
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    def open_state(self, state, width, height):
        detail = build_detail(self.base_detail, state)
        page = self.browser.new_page(viewport={"width": width, "height": height})
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))

        def handle(route):
            parsed = urllib.parse.urlparse(route.request.url)
            if parsed.path == CARD_API:
                route.fulfill(
                    status=200,
                    content_type="application/json",
                    body=json.dumps(detail, ensure_ascii=False),
                )
                return
            if parsed.path == CARD_API + "/timeline":
                route.fulfill(
                    status=200,
                    content_type="application/json",
                    body=json.dumps(
                        {
                            "timeline": detail["timeline"],
                            "has_more_before": False,
                            "oldest_sequence": 1,
                        },
                        ensure_ascii=False,
                    ),
                )
                return
            route.continue_()

        page.route("**/api/v1/cards/todo-b**", handle)
        page.goto(CARD_URL)
        page.get_by_text(HUMAN_TEXT).first.wait_for()
        return page, errors

    def assert_no_wait_copy(self, page):
        text = page.locator("body").inner_text()
        for copy in REMOVED_WAIT_COPY:
            self.assertNotIn(copy, text, f"不应再出现等待状态文案: {copy}")
        self.assertEqual(
            page.locator("[data-waiting-state], [data-waiting-seconds]").count(),
            0,
            "不应再渲染等待状态节点",
        )

    def assert_loading_dots(self, page, expected):
        self.assertEqual(
            page.locator(".chat-loading-dot").count(),
            expected,
            "等待中气泡应保持原来的三点加载态",
        )

    def screenshot(self, page, state, viewport):
        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(OUT / f"progress-direction-{state}-{viewport}.png"))

    def test_desktop_and_narrow_states(self):
        for width, height, viewport in ((1280, 860, "desktop"), (390, 844, "narrow")):
            with self.subTest(viewport=viewport):
                # 1. 开工方向气泡：首个可见回复就是方向说明，后面是三点加载态。
                page, errors = self.open_state("direction", width, height)
                page.get_by_text(DIRECTION_TEXT).first.wait_for()
                self.assert_loading_dots(page, 3)
                self.assert_no_wait_copy(page)
                self.screenshot(page, "direction", viewport)
                self.assertEqual(errors, [], "direction JS errors")
                page.close()

                # 2. 等待中：一直没有可见回复，界面只是三点加载，没有阶段文字和等待秒数。
                page, errors = self.open_state("waiting", width, height)
                page.get_by_text(DIRECTION_TEXT).first.wait_for()
                page.wait_for_timeout(1200)
                self.assert_loading_dots(page, 3)
                self.assert_no_wait_copy(page)
                self.screenshot(page, "waiting", viewport)
                self.assertEqual(errors, [], "waiting JS errors")
                page.close()

                # 3. 进度汇报：方向气泡之后出现进度气泡，仍在执行时保持三点加载。
                page, errors = self.open_state("progress", width, height)
                page.get_by_text(PROGRESS_TEXT).first.wait_for()
                self.assert_loading_dots(page, 3)
                self.assert_no_wait_copy(page)
                self.screenshot(page, "progress", viewport)
                self.assertEqual(errors, [], "progress JS errors")
                page.close()

                # 4. 完成：最终结论可见，加载态消失，全程没有阶段文案。
                page, errors = self.open_state("completed", width, height)
                page.get_by_text(FINAL_TEXT).first.wait_for()
                self.assert_loading_dots(page, 0)
                self.assert_no_wait_copy(page)
                self.screenshot(page, "completed", viewport)
                self.assertEqual(errors, [], "completed JS errors")
                page.close()


if __name__ == "__main__":
    unittest.main(argv=[sys.argv[0], "-v"])
