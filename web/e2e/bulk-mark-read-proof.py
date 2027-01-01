"""「待验收一键已读」的浏览器校验与同版对比图。

用法：
    /tmp/pwenv/bin/python e2e/bulk-mark-read-proof.py http://127.0.0.1:5174 <password>

脚本通过真实后端接口建演示项目和 10 张待办卡，把演示任务 1–4 推进到「待验收」，
并设置未读：待验收的演示任务 1/2/3 未读、待办的演示任务 5/6 未读，其余已读。
随后钩住快速切换面板逐项校验：

- 焦点 Tab 没有「一键已读」，也没有批量验收按钮
- 待验收 Tab 显示「一键已读 (3)」，搜索过滤后数量随之变成 1
- 点击后一次请求带走 3 张待验收卡，该组未读归零、入口消失
- 待办 Tab 的 2 张未读仍在，其他 Tab 不被误改
- 刷新后待验收 Tab 不再出现入口与未读圆点

桌面 1280 与窄屏 390 各输出一张 2×2 对比图到 web/browser-proof/。
"""
import base64
import json
import sys
import tempfile
import time
import unittest
import urllib.request
from http.cookies import SimpleCookie
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:5174"
PASSWORD = sys.argv[2] if len(sys.argv) > 2 else "cycledock-local-proof-2026"
del sys.argv[1:3]

API = BASE + "/api/v1"
OUT = Path(__file__).resolve().parent.parent / "browser-proof"
PROJECT_NAME = "一键已读范围验证"

REVIEW_TITLES = ["演示任务 1", "演示任务 2", "演示任务 3", "演示任务 4"]
TODO_TITLES = ["演示任务 5", "演示任务 6", "演示任务 7", "演示任务 8", "演示任务 9", "演示任务 10"]
REVIEW_UNREAD_TITLES = ["演示任务 1", "演示任务 2", "演示任务 3"]
TODO_UNREAD_TITLES = ["演示任务 5", "演示任务 6"]

# 列表行未读圆点是「有新回复」的独立 span，面板摘要里的未读计数形态是「N 未读」。
UNREAD_DOT = 'span[aria-label="有新回复"]'
BATCH_READ_BUTTON = '[role="dialog"] button[aria-label^="一键已读待验收的"]'
BATCH_ACCEPT_TEXT = "批量验收"


class Session:
    """真实后端会话：登录一次，后续用 Cookie 头调用接口。"""

    def __init__(self):
        self.cookie = ""

    def login(self):
        request = urllib.request.Request(
            API + "/auth/login",
            data=json.dumps({"password": PASSWORD}).encode(),
            headers={"content-type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(request) as response:
            jar = SimpleCookie()
            for header in response.headers.get_all("Set-Cookie") or []:
                jar.load(header)
            self.cookie = "; ".join(f"{key}={morsel.value}" for key, morsel in jar.items())
        if not self.cookie:
            raise RuntimeError("登录没有拿到会话 Cookie")

    def call(self, method, path, payload=None):
        data = None if payload is None else json.dumps(payload).encode()
        request = urllib.request.Request(
            API + path,
            data=data,
            headers={"content-type": "application/json", "cookie": self.cookie},
            method=method,
        )
        with urllib.request.urlopen(request) as response:
            body = response.read().decode()
        return json.loads(body) if body else None


class BulkMarkReadProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.session = Session()
        cls.session.login()
        cls.project_id = cls.seed_project()
        cls.tmp = Path(tempfile.mkdtemp(prefix="bulk-mark-read-"))
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    @classmethod
    def seed_project(cls):
        """建一个独立演示项目：4 张待验收 + 6 张待办，共 5 张未读。"""
        project = cls.session.call(
            "POST",
            "/projects",
            {"name": f"{PROJECT_NAME} {int(time.time())}", "description": "待验收一键已读的浏览器验证"},
        )
        project_id = project["id"]
        for title in REVIEW_TITLES + TODO_TITLES:
            cls.session.call(
                "POST",
                f"/projects/{project_id}/todos",
                {
                    "title": title,
                    "description": "待验收一键已读的演示卡片",
                    "auto_start": False,
                    "builtin_agent_enabled": False,
                },
            )
        return project_id

    def cards_by_title(self):
        cards = self.session.call("GET", f"/projects/{self.project_id}/cards")
        return {card["title"]: card for card in cards}

    def reset_state(self):
        """复位生命周期与读状态，保证每个视口起点一致。"""
        cards = self.cards_by_title()
        for title in REVIEW_TITLES:
            self.session.call("POST", f"/cards/{cards[title]['id']}/move", {"state": "review"})
        for title in TODO_TITLES:
            self.session.call("POST", f"/cards/{cards[title]['id']}/move", {"state": "todo"})
        for title, card in self.cards_by_title().items():
            action = "unread" if title in REVIEW_UNREAD_TITLES + TODO_UNREAD_TITLES else "read"
            self.session.call("POST", f"/cards/{card['id']}/{action}", {})
        cards = self.cards_by_title()
        review = sorted(t for t, c in cards.items() if c.get("todo_state") == "review")
        unread = sorted(t for t, c in cards.items() if c.get("unread"))
        self.assertEqual(review, sorted(REVIEW_TITLES), "复位后的待验收分组应与预期一致")
        self.assertEqual(
            unread,
            sorted(REVIEW_UNREAD_TITLES + TODO_UNREAD_TITLES),
            "复位后的未读集合应与预期一致",
        )

    def open_panel(self, width, height):
        page = self.browser.new_page(viewport={"width": width, "height": height})
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.context.add_cookies(
            [
                {
                    "name": item.split("=", 1)[0].strip(),
                    "value": item.split("=", 1)[1].strip(),
                    "url": BASE,
                    "httpOnly": True,
                }
                for item in self.session.cookie.split(";")
            ]
        )
        page.goto(f"{BASE}/board/{self.project_id}")
        page.wait_for_timeout(600)
        page.keyboard.press("Control+K")
        search = page.locator('input[aria-label="搜索卡片标题或描述..."]').first
        search.wait_for(state="visible")
        page.wait_for_timeout(500)
        return page, errors

    def dialog(self, page):
        return page.locator('[role="dialog"]').first

    def active_tab(self, page):
        return (
            page.locator('button[data-switcher-tab][data-state="active"]')
            .first.get_attribute("data-switcher-tab")
        )

    def click_tab(self, page, tab):
        page.locator(f'button[data-switcher-tab="{tab}"]').first.click()
        page.wait_for_timeout(450)

    def assert_no_batch_read(self, page, reason):
        self.assertEqual(
            page.locator(BATCH_READ_BUTTON).count(), 0, f"{reason}：不应出现一键已读入口"
        )
        self.assertNotIn("一键已读", self.dialog(page).inner_text(), f"{reason}：面板不含一键已读文案")

    def capture_panel(self, page, name):
        path = self.tmp / f"{name}.png"
        self.dialog(page).screenshot(path=str(path))
        return path

    def unread_pill_lines(self, page):
        """行内未读徽标的文字（「未读」/「新消息」）；面板摘要的「N 未读」是单独一行，不会混进来。"""
        lines = [line.strip() for line in self.dialog(page).inner_text().splitlines()]
        return [line for line in lines if line in ("未读", "新消息")]

    def compose(self, panels, out_path, columns, image_width, sheet_width):
        figures = []
        for caption, path in panels:
            encoded = base64.b64encode(Path(path).read_bytes()).decode()
            figures.append(
                '<figure style="margin:0;background:#fff;border:1px solid #cbd5e1;'
                'border-radius:14px;padding:12px 12px 14px;">'
                '<figcaption style="font:600 15px/1.6 \'Noto Sans CJK SC\',\'Noto Sans SC\',sans-serif;'
                f'color:#0f172a;margin-bottom:8px;">{caption}</figcaption>'
                f'<img style="display:block;width:{image_width}px;border:1px solid #e2e8f0;'
                f'border-radius:10px;" src="data:image/png;base64,{encoded}"></figure>'
            )
        html = (
            '<html><body style="margin:0;background:#eef2f7;padding:18px;">'
            f'<div style="display:grid;grid-template-columns:repeat({columns}, max-content);'
            'gap:16px;align-items:start;">' + "".join(figures) + "</div></body></html>"
        )
        sheet = self.browser.new_page(viewport={"width": sheet_width, "height": 900})
        sheet.set_content(html)
        sheet.wait_for_timeout(400)
        sheet.screenshot(path=str(out_path), full_page=True)
        sheet.close()

    def run_flow(self, width, height, suffix):
        self.reset_state()
        page, errors = self.open_panel(width, height)

        # 1. 默认落在焦点 Tab：没有一键已读，也没有批量验收。
        self.assertEqual(self.active_tab(page), "focus", "打开面板应默认停在焦点 Tab")
        self.assert_no_batch_read(page, "焦点 Tab")
        self.assertNotIn(BATCH_ACCEPT_TEXT, self.dialog(page).inner_text(), "焦点 Tab 不应有批量验收")
        focus_shot = self.capture_panel(page, f"focus-{suffix}")

        # 2. 待验收 Tab：入口显示待验收范围内的未读数 3。
        self.click_tab(page, "review")
        self.assertEqual(self.active_tab(page), "review")
        button = page.locator('[role="dialog"] button[aria-label="一键已读待验收的 3 张未读卡片"]')
        button.first.wait_for(state="visible")
        self.assertIn("一键已读 (3)", button.first.inner_text())
        self.assertIn(BATCH_ACCEPT_TEXT, self.dialog(page).inner_text(), "待验收 Tab 应保留批量验收按钮")
        self.assertEqual(
            self.dialog(page).locator(UNREAD_DOT).count(),
            len(REVIEW_UNREAD_TITLES),
            "待验收列表应显示 3 个未读圆点",
        )
        self.assertEqual(
            len(self.unread_pill_lines(page)),
            len(REVIEW_UNREAD_TITLES),
            "待验收列表应显示 3 个行内未读徽标",
        )
        before_shot = self.capture_panel(page, f"review-before-{suffix}")

        # 搜索过滤后计数跟着收窄到 1，清空后回到 3。
        search = page.locator('input[aria-label="搜索卡片标题或描述..."]').first
        search.fill("演示任务 1")
        page.wait_for_timeout(450)
        filtered = page.locator('[role="dialog"] button[aria-label="一键已读待验收的 1 张未读卡片"]')
        filtered.first.wait_for(state="visible")
        self.assertIn("一键已读 (1)", filtered.first.inner_text())
        search.fill("")
        page.wait_for_timeout(450)
        button.first.wait_for(state="visible")

        # 3. 点击：一次请求带走 3 张待验收未读卡，该组未读归零。
        expected_ids = {self.cards_by_title()[title]["id"] for title in REVIEW_UNREAD_TITLES}
        with page.expect_request(
            lambda request: request.method == "POST"
            and request.url.endswith(f"/api/v1/projects/{self.project_id}/cards/read")
        ) as captured:
            button.first.click()
        payload = json.loads(captured.value.post_data or "{}")
        self.assertEqual(
            sorted(payload.get("card_ids", [])),
            sorted(expected_ids),
            "一次请求应恰好携带待验收分组里的 3 张未读卡",
        )
        page.wait_for_timeout(1200)

        self.assert_no_batch_read(page, "点击后的待验收 Tab")
        self.assertIn(BATCH_ACCEPT_TEXT, self.dialog(page).inner_text(), "批量验收按钮应仍在")
        self.assertEqual(self.dialog(page).locator(UNREAD_DOT).count(), 0, "待验收列表不应残留未读圆点")
        self.assertNotIn("新消息", self.dialog(page).inner_text(), "待验收列表不应残留新消息徽标")
        self.assertEqual(self.unread_pill_lines(page), [], "待验收列表不应残留行内未读徽标")
        after_shot = self.capture_panel(page, f"review-after-{suffix}")

        # 4. 待办 Tab：2 张未读仍在，说明没有误改其他分组。
        self.click_tab(page, "todo")
        self.assertEqual(self.active_tab(page), "todo")
        self.assert_no_batch_read(page, "待办 Tab")
        self.assertEqual(
            self.dialog(page).locator(UNREAD_DOT).count(), len(TODO_UNREAD_TITLES), "待办分组的 2 张未读应保持不变"
        )
        self.assertEqual(
            len(self.unread_pill_lines(page)),
            len(TODO_UNREAD_TITLES),
            "待办分组的行内未读徽标应保持不变",
        )
        todo_shot = self.capture_panel(page, f"todo-after-{suffix}")

        # 5. 接口层核对：只有待验收那 3 张变为已读，生命周期与置顶未变。
        cards = self.cards_by_title()
        self.assertEqual(
            sorted(title for title, card in cards.items() if card.get("unread")),
            sorted(TODO_UNREAD_TITLES),
            "批量已读后只应剩下待办的 2 张未读",
        )
        self.assertEqual(
            sorted(title for title, card in cards.items() if card.get("marked_unread")),
            sorted(TODO_UNREAD_TITLES),
            "批量已读应清掉待验收的手动未读，只留下待办的 2 张",
        )
        for card in cards.values():
            self.assertIsNone(card.get("pinned_at"), "批量已读不应改变置顶状态")
        self.assertEqual(
            sorted(title for title, card in cards.items() if card.get("todo_state") == "review"),
            sorted(REVIEW_TITLES),
            "批量已读不应改变待验收状态",
        )

        # 6. 刷新后重开：待验收不再有入口和残影，错误日志为空。
        page.keyboard.press("Escape")
        page.reload()
        page.wait_for_timeout(700)
        page.keyboard.press("Control+K")
        page.locator('input[aria-label="搜索卡片标题或描述..."]').first.wait_for(state="visible")
        page.wait_for_timeout(450)
        self.click_tab(page, "review")
        self.assert_no_batch_read(page, "刷新后的待验收 Tab")
        self.assertEqual(self.dialog(page).locator(UNREAD_DOT).count(), 0, "刷新后待验收列表不应出现未读残影")
        self.assertEqual(errors, [], "浏览器 JavaScript 报错")
        page.close()

        columns = 2
        image_width = width - 32 if width < 600 else 576
        panels = [
            ("① 焦点 Tab：没有「一键已读」，也没有批量验收", focus_shot),
            ("② 待验收 Tab：显示「一键已读 (3)」，列表 3 张未读", before_shot),
            ("③ 点击后：一次请求清掉 3 张，待验收未读归零、入口消失", after_shot),
            ("④ 待办 Tab：2 张未读原样保留，未被误改", todo_shot),
        ]
        out_path = OUT / f"bulk-mark-read-scope-{suffix}.png"
        OUT.mkdir(parents=True, exist_ok=True)
        sheet_width = columns * (image_width + 26) + 16 + 36
        self.compose(panels, out_path, columns, image_width, sheet_width)

    def test_desktop(self):
        self.run_flow(1280, 860, "desktop")

    def test_narrow(self):
        self.run_flow(390, 844, "narrow")


if __name__ == "__main__":
    unittest.main(argv=[sys.argv[0], "-v"])
