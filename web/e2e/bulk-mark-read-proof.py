"""「一键已读」的浏览器校验与同版截图。

用法：
    python e2e/bulk-mark-read-proof.py http://127.0.0.1:5174 <projectID> <password>

脚本先用真实后端把演示卡片的未读状态复位（前 6 张未读、后 4 张已读），
再从真实页面打开快速切换面板，点击「一键已读(N)」并校验面板徽标、
未读数与列表接口在前后保持一致，输出桌面与窄屏各两张对比截图。
"""
import json
import re
import sys
import unittest
import urllib.request
from http.cookies import SimpleCookie
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:5174"
PROJECT_ID = sys.argv[2] if len(sys.argv) > 2 else ""
PASSWORD = sys.argv[3] if len(sys.argv) > 3 else "cycledock-local-proof-2026"
del sys.argv[1:4]

API = BASE + "/api/v1"
OUT = Path(__file__).resolve().parent.parent / "browser-proof"
UNREAD_TITLES = {f"演示任务 {index}" for index in range(1, 7)}

# 未读圆点为「有新回复」的独立 span，面板与看板共用同一渲染，用来查残影。
UNREAD_DOT = 'span[aria-label="有新回复"]'
# 摘要里的未读计数形态是「N 未读」，空状态文案里的「未读」不算计数。
UNREAD_COUNT_TEXT = re.compile(r"\d+\s*未读")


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
        cls.cards = cls.session.call("GET", f"/projects/{PROJECT_ID}/cards")
        if len(cls.cards) < len(UNREAD_TITLES) + 1:
            raise RuntimeError("演示项目卡片不足，请先执行种子脚本")
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    def reset_unread(self):
        """复位读状态：前 6 张标未读，其余标已读，保证每次运行起点一致。"""
        for card in self.cards:
            path = f"/cards/{card['id']}/unread" if card["title"] in UNREAD_TITLES else f"/cards/{card['id']}/read"
            self.session.call("POST", path, {})
        cards = self.session.call("GET", f"/projects/{PROJECT_ID}/cards")
        unread = {card["title"] for card in cards if card.get("unread")}
        self.assertEqual(unread, UNREAD_TITLES, "复位后的未读集合应与预期一致")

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
        page.goto(f"{BASE}/board/{PROJECT_ID}")
        page.wait_for_timeout(600)
        page.keyboard.press("Control+K")
        search = page.locator('input[aria-label="搜索卡片标题或描述..."]').first
        search.wait_for(state="visible")
        page.wait_for_timeout(500)
        return page, errors

    def assert_panel_state(self, page, expected_unread):
        label = f"一键已读当前列表的 {expected_unread} 张未读卡片"
        button = page.locator(f'button[aria-label="{label}"]')
        if expected_unread:
            button.first.wait_for(state="visible")
            self.assertIn(f"一键已读 ({expected_unread})", button.first.inner_text())
        else:
            self.assertEqual(page.locator('button[aria-label^="一键已读当前列表的"]').count(), 0)

    def select_tab(self, page, name):
        tab = page.get_by_role("tab", name=name)
        if tab.count():
            tab.first.click()
        else:
            page.get_by_text(name, exact=True).first.click()
        page.wait_for_timeout(400)

    def run_flow(self, width, height, suffix):
        self.reset_unread()
        page, errors = self.open_panel(width, height)
        self.select_tab(page, "焦点")
        self.assert_panel_state(page, len(UNREAD_TITLES))
        dots_before = page.locator(UNREAD_DOT).count()
        self.assertGreaterEqual(dots_before, len(UNREAD_TITLES), "列表应显示未读圆点")
        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(OUT / f"bulk-mark-read-before-{suffix}.png"))

        button = page.locator(f'button[aria-label="一键已读当前列表的 {len(UNREAD_TITLES)} 张未读卡片"]').first
        with page.expect_request(
            lambda request: request.method == "POST"
            and request.url.endswith(f"/api/v1/projects/{PROJECT_ID}/cards/read")
        ) as captured:
            button.click()
        payload = json.loads(captured.value.post_data or "{}")
        self.assertEqual(len(payload.get("card_ids", [])), len(UNREAD_TITLES), "一次请求应携带全部未读卡片")
        page.wait_for_timeout(1200)

        self.select_tab(page, "焦点")
        self.assert_panel_state(page, 0)
        self.assertEqual(page.locator(UNREAD_DOT).count(), 0, "前端不应残留未读圆点")
        dialog_text = page.locator('[role="dialog"]').inner_text()
        self.assertEqual(UNREAD_COUNT_TEXT.findall(dialog_text), [], "面板摘要不应残留未读计数")
        self.assertNotIn("一键已读", dialog_text, "全部已读后不应还显示批量入口")
        self.assertEqual(errors, [], "浏览器 JavaScript 报错")
        page.screenshot(path=str(OUT / f"bulk-mark-read-after-{suffix}.png"))

        cards = self.session.call("GET", f"/projects/{PROJECT_ID}/cards")
        self.assertEqual([card["title"] for card in cards if card.get("unread")], [], "接口层不应残留未读")

        # 刷新后重新打开面板：徽标与计数不能出现残影或假计数。
        page.keyboard.press("Escape")
        page.reload()
        page.wait_for_timeout(600)
        page.keyboard.press("Control+K")
        page.locator('input[aria-label="搜索卡片标题或描述..."]').first.wait_for(state="visible")
        page.wait_for_timeout(500)
        self.select_tab(page, "焦点")
        self.assert_panel_state(page, 0)
        self.assertEqual(page.locator(UNREAD_DOT).count(), 0, "刷新后不应出现未读残影")
        self.assertEqual(errors, [], "刷新后浏览器 JavaScript 报错")
        page.screenshot(path=str(OUT / f"bulk-mark-read-reload-{suffix}.png"))
        page.close()

    def test_desktop(self):
        self.run_flow(1280, 860, "desktop")

    def test_narrow(self):
        self.run_flow(390, 844, "narrow")


if __name__ == "__main__":
    unittest.main(argv=[sys.argv[0], "-v"])
