"""定时任务列表「巡检已关闭」标签的浏览器校验与截图。

用法：npm run build && node e2e/mock-server.mjs &&
     python e2e/plan-checkin-disabled-proof.py http://[::1]:4188

只打隔离 fixture（e2e/mock-server.mjs），三张对照卡由本脚本临时注入接口响应，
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
TAG = '[data-testid="checkin-disabled-tag"]'
TAG_TEXT = "巡检已关闭"

# 三张定时卡：巡检开启且有健康结果（fixture 原生）/ 巡检关闭但排程仍启用 / 巡检开启且还没有巡检记录。
ENABLED_TITLE = "每天检查服务器健康"
DISABLED_ID = "ongoing-proof-checkin-off"
DISABLED_TITLE = "每周磁盘清理"
NO_RECORD_ID = "ongoing-proof-no-record"
NO_RECORD_TITLE = "月度对账"


def overlap(a, b):
    return not (
        a["x"] + a["width"] <= b["x"]
        or b["x"] + b["width"] <= a["x"]
        or a["y"] + a["height"] <= b["y"]
        or b["y"] + b["height"] <= a["y"]
    )


def install_fixture(page):
    """把两张对照卡临时塞进定时列表的接口响应，其余数据仍由隔离 fixture 提供。"""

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
        disabled = dict(seed)
        disabled.update(
            {
                "id": DISABLED_ID,
                "title": DISABLED_TITLE,
                "description": "清理构建缓存与旧镜像",
                # 关闭前留下的健康结果：列表不能把它当现状展示
                "health": "healthy",
                "checkin_disabled": True,
            }
        )
        no_record = dict(seed)
        no_record.update(
            {
                "id": NO_RECORD_ID,
                "title": NO_RECORD_TITLE,
                "description": "核对月度开支明细",
                "health": "unknown",
                "checkin_disabled": False,
            }
        )
        json_response(route, items + [disabled, no_record])

    def schedules(route):
        items = route.fetch().json()
        seed = next(item for item in items if item["card_id"] == "ongoing-1")
        extra = [
            dict(
                seed,
                id="schedule-proof-checkin-off",
                card_id=DISABLED_ID,
                card_title=DISABLED_TITLE,
                ongoing_state="active",
                enabled=True,
            ),
            dict(
                seed,
                id="schedule-proof-no-record",
                card_id=NO_RECORD_ID,
                card_title=NO_RECORD_TITLE,
                ongoing_state="active",
                enabled=True,
            ),
        ]
        json_response(route, items + extra)

    page.route(re.compile(r"/api/v1/projects/[^/]+/cards$"), cards)
    page.route(re.compile(r"/api/v1/projects/[^/]+/schedules$"), schedules)


class PlanCheckinDisabledProof(unittest.TestCase):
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
        page.locator("main button").filter(has_text=ENABLED_TITLE).first.wait_for()
        # 关掉首页的通知授权浮层，避免挡住截图里的列表
        prompt = page.get_by_role("button", name="暂不开启")
        if prompt.count() > 0:
            prompt.first.click()
            page.wait_for_timeout(200)
        page.wait_for_timeout(400)
        return page, errors

    def plan_row(self, page, title):
        # 定时主列表的行；排掉侧边栏里的同名行（详情页的侧边栏也挂在 main 里）。
        return page.locator("main button:not(aside *)").filter(has_text=title).first

    def sidebar_row(self, page, title):
        return page.locator(f"{SIDEBAR} button").filter(has_text=title).first

    def toggle_checkin(self, page, card_id):
        """在卡片详情里切换「健康巡检」开关，等 PATCH 完成。"""
        page.goto(f"{BASE}/cards/demo-project/{card_id}")
        page.wait_for_url(f"**/plans/demo-project/{card_id}")
        page.locator('main [data-testid="card-header-title-button"]:visible').first.click()
        switch = page.get_by_label("健康巡检").first
        switch.wait_for()
        with page.expect_response(
            lambda response: response.request.method == "PATCH"
            and f"/api/v1/cards/{card_id}" in response.url
        ):
            switch.click()
        page.wait_for_timeout(300)

    def close_header(self, page):
        page.keyboard.press("Escape")
        page.wait_for_timeout(200)

    def test_desktop_list_contrasts_enabled_and_disabled(self):
        page, errors = self.open_plans(1280, 860)

        enabled = self.plan_row(page, ENABLED_TITLE)
        disabled = self.plan_row(page, DISABLED_TITLE)
        no_record = self.plan_row(page, NO_RECORD_TITLE)

        # 关闭巡检的卡：中性灰小标签 + 图标 + 文字，并且排程时间照常展示
        tag = disabled.locator(TAG)
        self.assertEqual(tag.count(), 1, "关闭巡检的卡应有且仅有一个标签")
        self.assertEqual(tag.inner_text().strip(), TAG_TEXT)
        self.assertEqual(tag.locator("svg").count(), 1, "标签应带与现有界面一致的图标")
        disabled_text = disabled.inner_text()
        self.assertIn("下次", disabled_text)
        self.assertRegex(disabled_text, r"\d{1,2}:\d{2}")
        self.assertNotIn("已暂停", disabled_text)
        self.assertNotIn("异常", disabled_text)
        self.assertNotIn("待首次巡检", disabled_text)
        # 旧健康结果不泄露：即使接口里还带着 healthy，也不显示健康徽章
        self.assertEqual(disabled.locator("[data-health-status]").count(), 0)

        # 已开启的卡保持原样：有结果表明健康徽章，无记录不误标关闭
        self.assertEqual(enabled.locator(TAG).count(), 0)
        self.assertEqual(enabled.locator('[data-health-status="healthy"]').count(), 1)
        self.assertEqual(no_record.locator(TAG).count(), 0)
        self.assertEqual(no_record.locator("[data-health-status]").count(), 0)

        # 标签不靠悬浮提示或颜色单独表意
        styles = page.evaluate(
            """el => {
                const s = getComputedStyle(el);
                return { text: el.innerText.trim(), title: el.getAttribute('title'),
                         bg: s.backgroundColor, color: s.color };
            }""",
            tag.element_handle(),
        )
        self.assertEqual(styles["text"], TAG_TEXT)
        self.assertIsNone(styles["title"])
        self.assertNotEqual(styles["bg"], styles["color"])

        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(
            path=str(OUT / "plan-checkin-disabled-desktop.png"), full_page=False
        )
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()

    def test_narrow_list_keeps_title_time_and_tag_readable(self):
        page, errors = self.open_plans(390, 844)

        disabled = self.plan_row(page, DISABLED_TITLE)
        tag = disabled.locator(TAG)
        self.assertEqual(tag.count(), 1)
        self.assertEqual(tag.inner_text().strip(), TAG_TEXT)

        title = disabled.locator("span.truncate").first
        row_box = disabled.bounding_box()
        title_box = title.bounding_box()
        tag_box = tag.bounding_box()

        # 标题仍可读（不是被挤成 0 宽），标签与标题、行内文本互不遮挡且不出屏
        self.assertIsNotNone(title_box)
        self.assertGreater(title_box["width"], 60)
        self.assertFalse(overlap(title_box, tag_box), "标签不应压住标题")
        self.assertLessEqual(tag_box["x"] + tag_box["width"], 390)
        self.assertLessEqual(
            tag_box["x"] + tag_box["width"], row_box["x"] + row_box["width"] + 1
        )
        self.assertIn("下次", disabled.inner_text())

        self.assertEqual(
            self.plan_row(page, ENABLED_TITLE).locator(TAG).count(), 0
        )
        self.assertEqual(
            self.plan_row(page, NO_RECORD_TITLE).locator(TAG).count(), 0
        )

        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(OUT / "plan-checkin-disabled-narrow.png"))
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()

    def back_to_list(self, page):
        page.goto(PLANS_URL)
        page.locator("main button:not(aside *)").filter(
            has_text=ENABLED_TITLE
        ).first.wait_for()
        page.wait_for_timeout(300)

    def test_switch_toggle_updates_list_and_hides_old_health(self):
        page, errors = self.open_plans(1280, 860)
        row = self.plan_row(page, ENABLED_TITLE)
        self.assertEqual(row.locator(TAG).count(), 0)
        self.assertEqual(row.locator('[data-health-status="healthy"]').count(), 1)

        # 关闭：侧边栏与定时列表都把这张卡改标为「巡检已关闭」，旧健康结果不再展示
        self.toggle_checkin(page, "ongoing-1")
        sidebar_row = self.sidebar_row(page, ENABLED_TITLE)
        sidebar_row.locator(TAG).first.wait_for()
        self.assertEqual(sidebar_row.locator(TAG).count(), 1)
        self.assertEqual(sidebar_row.locator("[data-health-status]").count(), 0)
        self.close_header(page)

        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(
            path=str(OUT / "plan-checkin-disabled-toggle-off-desktop.png")
        )

        self.back_to_list(page)
        row = self.plan_row(page, ENABLED_TITLE)
        self.assertEqual(row.locator(TAG).count(), 1)
        self.assertEqual(row.locator("[data-health-status]").count(), 0)

        # 恢复开启：标签移除，健康结果回来
        self.toggle_checkin(page, "ongoing-1")
        page.wait_for_function(
            """() => {
                const rows = [...document.querySelectorAll('aside[aria-label="定时任务列表"] button')];
                const target = rows.find(r => r.innerText.includes('每天检查服务器健康'));
                return Boolean(target) && target.querySelectorAll('[data-testid="checkin-disabled-tag"]').length === 0;
            }""",
        )
        self.assertEqual(
            self.sidebar_row(page, ENABLED_TITLE).locator(TAG).count(), 0
        )
        self.close_header(page)

        self.back_to_list(page)
        row = self.plan_row(page, ENABLED_TITLE)
        self.assertEqual(row.locator(TAG).count(), 0)
        self.assertEqual(row.locator('[data-health-status="healthy"]').count(), 1)

        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
