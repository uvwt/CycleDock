"""定时列表「上次执行失败」标签按卡片最近一次真实执行判定的浏览器校验与截图。

用法：npm run build && node e2e/mock-server.mjs &&
     python e2e/plan-last-run-failed-label-proof.py http://[::1]:4188

只打隔离 fixture（e2e/mock-server.mjs），两张对照卡由本脚本临时注入接口响应：
- 已恢复卡：卡片 latest_attempt_status=completed，但排程行 last_attempt_status 仍是 failed
  （后端只按排程自己触发的轮次聚合出来的历史失败）→ 列表行与侧栏都不应再显示失败红字；
- 仍失败卡：卡片 latest_attempt_status=failed → 照旧显示「上次执行失败」。
不改公用 fixture、不触碰任何真实卡片或生产配置。
"""

import json
import re
import sys
import unittest
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://[::1]:4188"
if len(sys.argv) > 1:
    sys.argv.pop(1)

OUT = Path(__file__).resolve().parent.parent / "browser-proof"
PLANS_URL = BASE + "/plans/demo-project"
SIDEBAR = 'aside[aria-label="定时任务列表"]'
FAILED_LABEL = "上次执行失败"

RECOVERED_ID = "ongoing-proof-last-attempt-completed"
RECOVERED_TITLE = "失败后已恢复的巡检"
SEED_CARD_ID = "ongoing-1"
FAILED_ID = "ongoing-proof-last-attempt-failed"
FAILED_TITLE = "最近一次执行失败的巡检"


def install_fixture(page):
    """把「已恢复」与「仍失败」两张对照卡临时塞进定时列表接口响应。"""

    def json_response(route, payload):
        response = route.fetch()
        headers = dict(response.headers)
        headers["content-type"] = "application/json; charset=utf-8"
        route.fulfill(
            status=response.status, headers=headers, body=json.dumps(payload)
        )

    def cards(route):
        items = route.fetch().json()
        seed = next(item for item in items if item["id"] == "ongoing-1")
        recovered = dict(seed)
        recovered.update(
            {
                "id": RECOVERED_ID,
                "title": RECOVERED_TITLE,
                "description": "上次定时执行失败后，人工续跑已经成功",
                "health": "healthy",
                "latest_attempt_status": "completed",
            }
        )
        failed = dict(seed)
        failed.update(
            {
                "id": FAILED_ID,
                "title": FAILED_TITLE,
                "description": "最近一次真实执行就是失败",
                "health": "healthy",
                "latest_attempt_status": "failed",
            }
        )
        json_response(route, items + [recovered, failed])

    def schedules(route):
        items = route.fetch().json()
        seed = next(item for item in items if item["card_id"] == "ongoing-1")
        extra = [
            # 两张卡的排程行都带着后端旧的按排程聚合结果 failed：
            # 已恢复卡不该被它标红，仍失败卡要靠卡片自身状态继续提示。
            dict(
                seed,
                id="schedule-proof-last-attempt-completed",
                card_id=RECOVERED_ID,
                card_title=RECOVERED_TITLE,
                ongoing_state="active",
                enabled=True,
                last_attempt_status="failed",
            ),
            dict(
                seed,
                id="schedule-proof-last-attempt-failed",
                card_id=FAILED_ID,
                card_title=FAILED_TITLE,
                ongoing_state="active",
                enabled=True,
                last_attempt_status="failed",
            ),
        ]
        json_response(route, items + extra)

    page.route(re.compile(r"/api/v1/projects/[^/]+/cards$"), cards)
    page.route(re.compile(r"/api/v1/projects/[^/]+/schedules$"), schedules)


class PlanLastRunFailedLabelProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    def open_plans(self, width, height):
        page = self.browser.new_page(viewport={"width": width, "height": height})
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        install_fixture(page)
        page.goto(PLANS_URL)
        page.locator("main button").filter(has_text=RECOVERED_TITLE).first.wait_for()
        prompt = page.get_by_role("button", name="暂不开启")
        if prompt.count() > 0:
            prompt.first.click()
            page.wait_for_timeout(200)
        page.wait_for_timeout(400)
        return page, errors

    def plan_row(self, page, title):
        return page.locator("main button:not(aside *)").filter(has_text=title).first

    def sidebar_row(self, page, title):
        return page.locator(f"{SIDEBAR} button").filter(has_text=title).first

    def assert_label(self, row, expected, where):
        count = row.inner_text().count(FAILED_LABEL)
        self.assertEqual(
            count,
            1 if expected else 0,
            f"{where} 的失败提示数量不符（期望 {'显示' if expected else '不显示'}）",
        )

    def test_desktop_label_follows_latest_real_attempt(self):
        page, errors = self.open_plans(1280, 860)

        recovered = self.plan_row(page, RECOVERED_TITLE)
        failed = self.plan_row(page, FAILED_TITLE)
        recovered.wait_for()
        failed.wait_for()

        # 主列表：排程行 last_attempt_status 仍是 failed，但已恢复卡不再标红
        self.assertIn("下次", recovered.inner_text())
        self.assert_label(recovered, False, "已恢复卡的主列表行")
        self.assert_label(failed, True, "仍失败卡的主列表行")

        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(
            path=str(OUT / "plan-last-run-failed-label-desktop.png")
        )

        # 定时侧栏只在卡片详情页渲染，换页后按同一口径再验一次
        page.goto(f"{BASE}/cards/demo-project/{SEED_CARD_ID}")
        page.wait_for_timeout(1200)
        sidebar_recovered = self.sidebar_row(page, RECOVERED_TITLE)
        sidebar_failed = self.sidebar_row(page, FAILED_TITLE)
        sidebar_recovered.wait_for()
        sidebar_failed.wait_for()
        self.assert_label(sidebar_recovered, False, "已恢复卡的侧栏行")
        self.assert_label(sidebar_failed, True, "仍失败卡的侧栏行")
        page.screenshot(
            path=str(OUT / "plan-last-run-failed-label-sidebar-desktop.png")
        )

        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()

    def test_narrow_label_follows_latest_real_attempt(self):
        page, errors = self.open_plans(390, 844)

        recovered = self.plan_row(page, RECOVERED_TITLE)
        failed = self.plan_row(page, FAILED_TITLE)
        recovered.wait_for()
        failed.wait_for()

        self.assert_label(recovered, False, "窄屏已恢复卡行")
        self.assert_label(failed, True, "窄屏仍失败卡行")

        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(OUT / "plan-last-run-failed-label-narrow.png"))
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
