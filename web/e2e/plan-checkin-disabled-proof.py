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

# 运行中优先级的四张对照卡：运行中+需留意 / 运行结束仍需留意 / 运行结束恢复健康 / 关闭巡检仍在运行。
RUNNING_BADGE = '[data-testid="plan-running-badge"]'
RUNNING_TEXT = "正在执行"
FIXTURE_CARD_ID = "ongoing-1"
RUN_WARN_ID = "ongoing-proof-run-warn"
RUN_WARN_TITLE = "磁盘空间巡检"
DONE_WARN_ID = "ongoing-proof-done-warn"
DONE_WARN_TITLE = "证书到期巡检"
DONE_OK_ID = "ongoing-proof-done-ok"
DONE_OK_TITLE = "备份恢复演练"
OFF_RUN_ID = "ongoing-proof-off-run"
OFF_RUN_TITLE = "日志归档"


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


def install_running_fixture(page):
    """追加四张运行中优先级的对照卡，其余数据仍由隔离 fixture 提供。"""

    def json_response(route, payload):
        response = route.fetch()
        headers = dict(response.headers)
        headers["content-type"] = "application/json; charset=utf-8"
        route.fulfill(
            status=response.status, headers=headers, body=json.dumps(payload)
        )

    cases = [
        # 运行中 + 上次巡检需留意：运行标识必须主显
        (
            RUN_WARN_ID,
            RUN_WARN_TITLE,
            "检查各节点剩余磁盘",
            {"health": "warning", "checkin_disabled": False,
             "current_attempt_status": "running"},
        ),
        # 运行结束，最新巡检仍是需留意：恢复完整警告徽章
        (
            DONE_WARN_ID,
            DONE_WARN_TITLE,
            "核对即将过期的证书",
            {"health": "warning", "checkin_disabled": False,
             "current_attempt_status": "completed"},
        ),
        # 运行结束且最新巡检恢复健康：显示正常，不再提示需留意
        (
            DONE_OK_ID,
            DONE_OK_TITLE,
            "验证最近一次备份可恢复",
            {"health": "healthy", "checkin_disabled": False,
             "current_attempt_status": "completed"},
        ),
        # 关闭巡检仍能看到运行标识与关闭提示；关闭前的旧健康结果不泄露
        (
            OFF_RUN_ID,
            OFF_RUN_TITLE,
            "归档历史日志",
            {"health": "critical", "checkin_disabled": True,
             "current_attempt_status": "running"},
        ),
    ]

    def cards(route):
        items = route.fetch().json()
        seed = next(item for item in items if item["id"] == "ongoing-1")
        extra = []
        for card_id, title, description, overrides in cases:
            card = dict(seed)
            card.update({"id": card_id, "title": title, "description": description})
            card.update(overrides)
            extra.append(card)
        json_response(route, items + extra)

    def schedules(route):
        items = route.fetch().json()
        seed = next(item for item in items if item["card_id"] == "ongoing-1")
        extra = [
            dict(
                seed,
                id=f"schedule-{card_id}",
                card_id=card_id,
                card_title=title,
                ongoing_state="active",
                enabled=True,
            )
            for card_id, title, _description, _overrides in cases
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

    def open_plans(self, width, height, install=install_fixture):
        page = self.browser.new_page(viewport={"width": width, "height": height})
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        install(page)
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


    def style_of(self, locator, prop):
        return locator.evaluate(
            "(el, prop) => getComputedStyle(el)[prop]", prop
        )

    def assert_running_is_primary(self, page, row, label):
        """运行标识是绿点、排在「需留意」左侧；「需留意」恢复成完整琥珀药丸。"""
        badge = row.locator(RUNNING_BADGE)
        self.assertEqual(badge.count(), 1, f"{label}：应有运行标识")

        # 运行标识不再占文字位置：只剩一个绿点，说明落在 aria-label / title 里
        self.assertEqual(
            badge.inner_text().strip(), "", f"{label}：运行标识应只剩圆点"
        )
        self.assertIn(RUNNING_TEXT, badge.get_attribute("aria-label") or "")
        dot_box = badge.bounding_box()
        self.assertLessEqual(
            max(dot_box["width"], dot_box["height"]),
            12,
            f"{label}：运行标识应是小圆点",
        )
        # 运行标识收敛为行首状态点：外层承载说明，内层彩色圆点是真正的实心点。
        dot = badge.locator("span").last
        dot_radius = float(
            self.style_of(dot, "borderTopLeftRadius").replace("px", "")
        )
        self.assertGreaterEqual(dot_radius, 1000, f"{label}：运行标识应为圆点")
        dot_bg = self.style_of(dot, "backgroundColor")
        dot_channels = [int(value) for value in re.findall(r"\d+", dot_bg)][:3]
        self.assertEqual(len(dot_channels), 3, f"{label}：运行标识应有实心底色")
        self.assertGreater(dot_channels[1], dot_channels[0], f"{label}：运行标识应是绿点")
        self.assertGreater(dot_channels[1], dot_channels[2], f"{label}：运行标识应是绿点")

        # 「需留意」不再降级：仍是带底色和描边的琥珀药丸
        warning = row.locator('[data-health-status="warning"]')
        self.assertEqual(warning.count(), 1, f"{label}：警告不能被清除")
        self.assertIn("需留意", warning.inner_text())
        warn_class = warning.get_attribute("class") or ""
        self.assertIn("rounded-full", warn_class, f"{label}：「需留意」应该是药丸")
        warn_bg = self.style_of(warning, "backgroundColor")
        self.assertNotRegex(
            warn_bg,
            r"^(transparent|rgba\(0, 0, 0, 0\))$",
            f"{label}：「需留意」必须保留药丸底色",
        )
        warn_border = float(
            self.style_of(warning, "borderTopWidth").replace("px", "") or 0
        )
        self.assertGreater(warn_border, 0, f"{label}：「需留意」必须保留药丸描边")
        self.assertNotEqual(dot_bg, warn_bg, f"{label}：绿点与琥珀药丸需一眼可分")

        # 主次顺序：绿点在左，「需留意」在它后面
        self.assertLess(
            dot_box["x"],
            warning.bounding_box()["x"],
            f"{label}：绿点应排在「需留意」之前",
        )
        return warn_bg

    def test_desktop_running_indicator_beats_last_checkin_warning(self):
        page, errors = self.open_plans(1280, 860, install=install_running_fixture)

        run_warn = self.plan_row(page, RUN_WARN_TITLE)
        run_warn.wait_for()
        running_warn_bg = self.assert_running_is_primary(page, run_warn, "定时列表")

        # 运行结束仍是需留意：运行标识消失，完整警告徽章回来
        done_warn = self.plan_row(page, DONE_WARN_TITLE)
        self.assertEqual(done_warn.locator(RUNNING_BADGE).count(), 0)
        warn = done_warn.locator('[data-health-status="warning"]')
        self.assertEqual(warn.count(), 1)
        self.assertNotRegex(
            self.style_of(warn, "backgroundColor"),
            r"^(transparent|rgba\(0, 0, 0, 0\))$",
            "运行结束后警告应恢复完整徽章",
        )
        # 执行中与非执行中的「需留意」必须是同一个琥珀药丸
        self.assertEqual(
            self.style_of(warn, "backgroundColor"),
            running_warn_bg,
            "执行中不该把「需留意」降级成别的样式",
        )

        # 运行结束恢复健康：显示正常，不再提示需留意
        done_ok = self.plan_row(page, DONE_OK_TITLE)
        self.assertEqual(done_ok.locator(RUNNING_BADGE).count(), 0)
        self.assertEqual(done_ok.locator('[data-health-status="healthy"]').count(), 1)
        self.assertNotIn("需留意", done_ok.inner_text())

        # 关闭巡检仍在运行：运行标识与「巡检已关闭」都在，旧健康结果不泄露
        off_run = self.plan_row(page, OFF_RUN_TITLE)
        self.assertEqual(off_run.locator(RUNNING_BADGE).count(), 1)
        self.assertEqual(off_run.locator(TAG).count(), 1)
        self.assertEqual(off_run.locator("[data-health-status]").count(), 0)

        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(
            path=str(OUT / "plan-running-priority-desktop.png"), full_page=False
        )

        # 同版侧边栏对照：侧边栏只在卡片详情页出现，注入的对照卡只在列表响应里，
        # 所以借 fixture 自带的卡片详情页打开同一份列表。
        page.goto(f"{BASE}/cards/demo-project/{FIXTURE_CARD_ID}")
        page.wait_for_url(f"**/plans/demo-project/{FIXTURE_CARD_ID}")
        sidebar_run_warn = self.sidebar_row(page, RUN_WARN_TITLE)
        sidebar_run_warn.wait_for()
        self.assert_running_is_primary(page, sidebar_run_warn, "侧边栏")
        self.assertEqual(
            self.sidebar_row(page, DONE_WARN_TITLE).locator(RUNNING_BADGE).count(), 0
        )
        self.assertEqual(
            self.sidebar_row(page, DONE_WARN_TITLE)
            .locator('[data-health-status="warning"]')
            .count(),
            1,
        )
        off_sidebar = self.sidebar_row(page, OFF_RUN_TITLE)
        self.assertEqual(off_sidebar.locator(RUNNING_BADGE).count(), 1)
        self.assertEqual(off_sidebar.locator(TAG).count(), 1)
        self.assertEqual(off_sidebar.locator("[data-health-status]").count(), 0)
        page.screenshot(
            path=str(OUT / "plan-running-priority-sidebar-desktop.png")
        )

        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()

    def test_narrow_running_and_secondary_warning_stay_readable(self):
        page, errors = self.open_plans(390, 844, install=install_running_fixture)

        run_warn = self.plan_row(page, RUN_WARN_TITLE)
        run_warn.wait_for()
        self.assert_running_is_primary(page, run_warn, "窄屏定时列表")

        # 窄屏下运行标识、次要警告与标题互不遮挡，也不出屏
        row_box = run_warn.bounding_box()
        title_box = run_warn.locator("span.truncate").first.bounding_box()
        badge_box = run_warn.locator(RUNNING_BADGE).bounding_box()
        warning_box = run_warn.locator('[data-health-status="warning"]').bounding_box()
        self.assertGreater(title_box["width"], 60, "窄屏标题仍要可读")
        self.assertFalse(overlap(title_box, badge_box), "运行标识不应压住标题")
        self.assertFalse(overlap(title_box, warning_box), "警告提示不应压住标题")
        self.assertFalse(overlap(badge_box, warning_box), "两个标识不应互相压住")
        for box in (badge_box, warning_box):
            self.assertLessEqual(box["x"] + box["width"], 390)
            self.assertLessEqual(
                box["x"] + box["width"], row_box["x"] + row_box["width"] + 1
            )

        # 关闭巡检仍在运行的卡片在窄屏同样同时可见
        off_run = self.plan_row(page, OFF_RUN_TITLE)
        self.assertEqual(off_run.locator(RUNNING_BADGE).count(), 1)
        tag = off_run.locator(TAG)
        self.assertEqual(tag.count(), 1)
        self.assertFalse(overlap(badge_box, tag.bounding_box()))

        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(OUT / "plan-running-priority-narrow.png"))
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()


    def _open_mobile_switcher(self, page):
        trigger = page.get_by_role(
            "button", name=re.compile(r"快速切换卡片")
        )
        trigger.first.click()
        dialog = page.locator("[role=dialog]")
        dialog.wait_for()
        page.wait_for_timeout(300)
        return dialog

    def _switcher_row(self, dialog, title):
        return dialog.locator("[data-switcher-card-row]").filter(has_text=title).first

    def test_mobile_switcher_list_keeps_running_primary_and_checkin_state(self):
        page, errors = self.open_plans(390, 844, install=install_running_fixture)
        dialog = self._open_mobile_switcher(page)

        # 焦点 Tab 首屏：运行中是绿点，「需留意」照其他卡一样是琥珀药丸
        run_warn = self._switcher_row(dialog, RUN_WARN_TITLE)
        self.assertEqual(run_warn.locator(RUNNING_BADGE).count(), 1)
        self.assertEqual(
            run_warn.locator(RUNNING_BADGE).inner_text().strip(),
            "",
            "快速切换器里的运行标识同样只剩圆点",
        )
        # 行首绿点是唯一可见标识，悬停/读屏说明仍要能读到「正在执行」
        self.assertIn(
            RUNNING_TEXT,
            run_warn.locator(RUNNING_BADGE).get_attribute("aria-label") or "",
        )
        self.assertIn(
            RUNNING_TEXT,
            run_warn.locator(RUNNING_BADGE).get_attribute("title") or "",
        )
        warning = run_warn.locator('[data-health-status="warning"]')
        self.assertEqual(warning.count(), 1)
        self.assertIn("需留意", warning.inner_text())
        self.assertLess(
            run_warn.locator(RUNNING_BADGE).bounding_box()["x"],
            warning.bounding_box()["x"],
        )
        switcher_warn_bg = self.style_of(warning, "backgroundColor")
        self.assertNotRegex(
            switcher_warn_bg,
            r"^(transparent|rgba\(0, 0, 0, 0\))$",
            "窄屏快速切换器里「需留意」也必须保留药丸底色",
        )

        # 关闭巡检仍在运行：运行标识 + 「巡检已关闭」，旧巡检结果（注入的是 critical）不再出现
        off_run = self._switcher_row(dialog, OFF_RUN_TITLE)
        self.assertEqual(off_run.locator(RUNNING_BADGE).count(), 1)
        self.assertEqual(off_run.locator(TAG).count(), 1)
        self.assertNotIn("异常", off_run.inner_text())
        self.assertNotIn("需留意", off_run.inner_text())
        self.assertLess(
            off_run.locator(RUNNING_BADGE).bounding_box()["x"],
            off_run.locator(TAG).bounding_box()["x"],
        )

        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(
            path=str(OUT / "plan-running-priority-mobile-switcher-focus.png")
        )

        # 切到「定时任务」Tab：分组里每张对照卡都按最新结果展示
        dialog.get_by_role("button", name=re.compile(r"^定时任务")).first.click()
        page.wait_for_timeout(300)

        tab_run_warn = self._switcher_row(dialog, RUN_WARN_TITLE)
        self.assertEqual(tab_run_warn.locator(RUNNING_BADGE).count(), 1)
        self.assertIn(
            RUNNING_TEXT,
            tab_run_warn.locator(RUNNING_BADGE).get_attribute("aria-label") or "",
        )
        self.assertEqual(
            tab_run_warn.locator('[data-health-status="warning"]').count(), 1
        )

        done_warn = self._switcher_row(dialog, DONE_WARN_TITLE)
        self.assertEqual(done_warn.locator(RUNNING_BADGE).count(), 0)
        self.assertIn("需留意", done_warn.inner_text())
        self.assertNotIn("正在执行", done_warn.inner_text())
        # 非执行中的「需留意」与执行中是同一个琥珀药丸
        self.assertEqual(
            self.style_of(
                done_warn.locator('[data-health-status="warning"]'),
                "backgroundColor",
            ),
            switcher_warn_bg,
            "执行与非执行状态的「需留意」必须是同一个药丸",
        )

        done_ok = self._switcher_row(dialog, DONE_OK_TITLE)
        self.assertEqual(done_ok.locator(RUNNING_BADGE).count(), 0)
        self.assertNotIn("需留意", done_ok.inner_text())

        off_tab = self._switcher_row(dialog, OFF_RUN_TITLE)
        self.assertEqual(off_tab.locator(RUNNING_BADGE).count(), 1)
        self.assertEqual(off_tab.locator(TAG).count(), 1)
        self.assertNotIn("异常", off_tab.inner_text())

        # 窄屏下徽章不出屏、行高不塌
        for row in (tab_run_warn, off_tab):
            for box in row.locator(
                f'{RUNNING_BADGE}, {TAG}, [data-health-status="warning"]'
            ).all():
                box_value = box.bounding_box()
                self.assertLessEqual(box_value["x"] + box_value["width"], 390)

        page.screenshot(
            path=str(OUT / "plan-running-priority-mobile-switcher-ongoing.png")
        )
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()

    def _open_mobile_plan_drawer(self, page, card_id):
        """390 宽下打开定时卡详情页，再点左上角按钮弹出「定时列表」侧边栏抽屉。"""
        page.goto(f"{BASE}/plans/demo-project/{card_id}")
        page.wait_for_url(f"**/plans/demo-project/{card_id}")
        trigger = page.locator('button[aria-label="打开定时列表"]:visible').first
        trigger.wait_for()
        trigger.click()
        dialog = page.locator("[role=dialog]")
        dialog.wait_for()
        page.wait_for_timeout(400)
        sidebar = dialog.locator('aside[aria-label="定时任务列表"]').first
        sidebar.wait_for()
        return dialog, sidebar

    def test_mobile_drawer_plan_list_keeps_running_primary_and_checkin_state(self):
        """手机端侧边栏抽屉（定时列表）与桌面侧边栏同组件，口径必须一致。"""
        page, errors = self.open_plans(390, 844, install=install_running_fixture)
        # 抽屉内容来自定时列表响应（已注入对照卡）；详情页本身用 fixture 原生卡片打开。
        _dialog, sidebar = self._open_mobile_plan_drawer(page, FIXTURE_CARD_ID)

        # 运行中 + 上次巡检需留意：运行标识主显，警告降为无底色小字提示
        run_warn = sidebar.locator("button").filter(has_text=RUN_WARN_TITLE).first
        run_warn.wait_for()
        self.assert_running_is_primary(page, run_warn, "手机侧边栏抽屉")

        # 运行结束仍是需留意：恢复完整警告徽章，不再有运行标识
        done_warn = sidebar.locator("button").filter(has_text=DONE_WARN_TITLE).first
        self.assertEqual(done_warn.locator(RUNNING_BADGE).count(), 0)
        warn = done_warn.locator('[data-health-status="warning"]')
        self.assertEqual(warn.count(), 1)
        self.assertNotRegex(
            self.style_of(warn, "backgroundColor"),
            r"^(transparent|rgba\(0, 0, 0, 0\))$",
        )

        # 关闭巡检仍在运行：运行标识 + 「巡检已关闭」，旧巡检异常不再当现状提示
        off_run = sidebar.locator("button").filter(has_text=OFF_RUN_TITLE).first
        self.assertEqual(off_run.locator(RUNNING_BADGE).count(), 1)
        self.assertEqual(off_run.locator(TAG).count(), 1)
        self.assertEqual(off_run.locator("[data-health-status]").count(), 0)
        self.assertNotIn("异常", off_run.inner_text())
        self.assertNotIn("需留意", off_run.inner_text())

        # 抽屉内徽章不出屏、不互相压住
        for row in (run_warn, off_run):
            for box in row.locator(
                f'{RUNNING_BADGE}, {TAG}, [data-health-status="warning"]'
            ).all():
                box_value = box.bounding_box()
                self.assertLessEqual(box_value["x"] + box_value["width"], 390)

        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(
            path=str(OUT / "plan-running-priority-mobile-drawer.png")
        )
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
