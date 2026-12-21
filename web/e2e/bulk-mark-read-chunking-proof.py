"""「一键已读」超过后端单批上限（200）的分批与部分失败校验。

用法：
    /tmp/pwenv/bin/python e2e/bulk-mark-read-chunking-proof.py http://<IP>:5174 <password>

背景：共享批量已读原先逐卡发请求，能处理任意数量；改走 POST /cards/read 单次请求后，
超过后端 200 张上限会整批失败。现在前端按去重后的 ID 快照自动分批，本脚本在真实
SQLite 后端 + Vite 前端上验证这条回归已经修好：

项目 A（待验收 205 张未读 + 待办 3 张未读）
- 待验收 Tab 显示「一键已读 (205)」
- 点击后先发 200 张一片，第二片 5 张被钩子打回 500：
  提示「已标为已读 200 张，5 张失败」，列表只剩 5 张未读、入口变成「一键已读 (5)」
- 去掉故障后重试：只发一次 5 张的请求，提示「已标为已读 (5)」，入口消失、未读归零
- 待办 3 张未读、待验收生命周期与置顶状态全程不变

项目 B（免打扰讨论 205 张未读，旧入口回归）
- 讨论 Tab 免打扰分组的「全部已读」一次带走 200 + 5 两批，提示「已标为已读 (205)」，未读归零

桌面 1280 与窄屏 390 各输出一张 2×3 对比图到 web/browser-proof/。
"""
import base64
import json
import sys
import tempfile
import time
import unittest
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from http.cookies import SimpleCookie
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://[IP]:5174"
PASSWORD = sys.argv[2] if len(sys.argv) > 2 else "cycledock-local-proof-2026"
del sys.argv[1:3]

API = BASE + "/api/v1"
OUT = Path(__file__).resolve().parent.parent / "browser-proof"
PROJECT_NAME = "一键已读分批验证"

LIMIT = 200
REVIEW_TOTAL = 205
TODO_UNREAD_TOTAL = 3
MUTED_TOTAL = 205
READ_PATH = "/cards/read"

UNREAD_DOT = 'span[aria-label="有新回复"]'
REVIEW_READ_BUTTON = '[role="dialog"] button[aria-label^="一键已读待验收的"]'
MUTED_SECTION = '[role="dialog"] section[data-switcher-discussion-group="muted"]'


def review_title(index):
    return f"待验收卡片 {index:03d}"


def todo_title(index):
    return f"普通待办 {index}"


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
        try:
            with urllib.request.urlopen(request) as response:
                body = response.read().decode()
        except urllib.error.HTTPError as error:
            raise AssertionError(f"{method} {path} -> {error.code} {error.read().decode()}") from error
        return json.loads(body) if body else None

    def call_many(self, items):
        """并发跑一批请求，缩短几百张卡片的播种时间。"""
        with ThreadPoolExecutor(max_workers=8) as pool:
            return list(pool.map(lambda item: self.call(*item), items))


class BulkMarkReadChunkingProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.session = Session()
        cls.session.login()
        cls.review_project = cls.seed_review_project()
        cls.muted_project = cls.seed_muted_project()
        cls.tmp = Path(tempfile.mkdtemp(prefix="bulk-mark-read-chunk-"))
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    @classmethod
    def seed_review_project(cls):
        """项目 A：205 张待验收卡 + 3 张普通待办卡。"""
        project = cls.session.call(
            "POST",
            "/projects",
            {"name": f"{PROJECT_NAME} A {int(time.time())}", "description": "待验收分批的浏览器验证"},
        )
        project_id = project["id"]
        cls.session.call_many(
            [
                (
                    "POST",
                    f"/projects/{project_id}/todos",
                    {
                        "title": review_title(index),
                        "description": "待验收分批验证卡片",
                        "auto_start": False,
                        "builtin_agent_enabled": False,
                    },
                )
                for index in range(1, REVIEW_TOTAL + 1)
            ]
            + [
                (
                    "POST",
                    f"/projects/{project_id}/todos",
                    {
                        "title": todo_title(index),
                        "description": "待办分组不被误改的对照卡片",
                        "auto_start": False,
                        "builtin_agent_enabled": False,
                    },
                )
                for index in range(1, TODO_UNREAD_TOTAL + 1)
            ]
        )
        cards = cls.cards_of(project_id)
        cls.session.call_many(
            [
                ("POST", f"/cards/{cards[review_title(index)]['id']}/move", {"state": "review"})
                for index in range(1, REVIEW_TOTAL + 1)
            ]
        )
        return project_id

    @classmethod
    def seed_muted_project(cls):
        """项目 B：205 张免打扰讨论（旧入口啰嗦「全部已读」走同一条分批链路）。"""
        project = cls.session.call(
            "POST",
            "/projects",
            {"name": f"{PROJECT_NAME} B {int(time.time())}", "description": "免打扰分组分批的浏览器验证"},
        )
        project_id = project["id"]
        cls.session.call_many(
            [("POST", f"/projects/{project_id}/discussions", {}) for _ in range(MUTED_TOTAL)]
        )
        cards = cls.session.call("GET", f"/projects/{project_id}/cards")
        cls.session.call_many(
            [
                ("POST", f"/cards/{card['id']}/notifications", {"muted": True})
                for card in cards
                if card.get("kind") == "discussion"
            ]
        )
        return project_id

    @classmethod
    def cards_of(cls, project_id):
        cards = cls.session.call("GET", f"/projects/{project_id}/cards")
        return {card["title"]: card for card in cards}

    def reset_review_state(self):
        """复位项目 A：205 张待验收 + 3 张待办全部未读，生命周期归位。"""
        cards = self.cards_of(self.review_project)
        self.session.call_many(
            [
                ("POST", f"/cards/{cards[todo_title(index)]['id']}/move", {"state": "todo"})
                for index in range(1, TODO_UNREAD_TOTAL + 1)
            ]
            + [("POST", f"/cards/{card['id']}/unread", {}) for card in cards.values()]
        )
        cards = self.cards_of(self.review_project)
        review_cards = [card for card in cards.values() if card.get("todo_state") == "review"]
        unread = [card for card in cards.values() if card.get("unread")]
        self.assertEqual(len(review_cards), REVIEW_TOTAL, "复位后待验收数量应为 205")
        self.assertEqual(len(unread), REVIEW_TOTAL + TODO_UNREAD_TOTAL, "复位后应全部未读")

    def reset_muted_state(self):
        cards = self.session.call("GET", f"/projects/{self.muted_project}/cards")
        discussions = [card for card in cards if card.get("kind") == "discussion"]
        self.assertEqual(len(discussions), MUTED_TOTAL, "复位前免打扰讨论数量应为 205")
        self.session.call_many(
            [("POST", f"/cards/{card['id']}/notifications", {"muted": True}) for card in discussions]
            + [("POST", f"/cards/{card['id']}/unread", {}) for card in discussions]
        )
        unread = [
            card
            for card in self.session.call("GET", f"/projects/{self.muted_project}/cards")
            if card.get("unread")
        ]
        self.assertEqual(len(unread), MUTED_TOTAL, "复位后免打扰讨论应全部未读")

    def open_panel(self, width, height, project_id, tab):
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
        page.goto(f"{BASE}/board/{project_id}")
        page.wait_for_timeout(900)
        page.keyboard.press("Control+K")
        page.locator('input[aria-label="搜索卡片标题或描述..."]').first.wait_for(state="visible")
        page.wait_for_timeout(600)
        page.locator(f'button[data-switcher-tab="{tab}"]').first.click()
        page.wait_for_timeout(700)
        return page, errors

    def dialog(self, page):
        return page.locator('[role="dialog"]').first

    def capture_page(self, page, name):
        path = self.tmp / f"{name}.png"
        page.screenshot(path=str(path))
        return path

    def read_requests(self, page, project_id):
        """记录页面上所有 POST /cards/read 的负载张数。"""
        sizes = []

        def listener(request):
            if request.method == "POST" and request.url.endswith(
                f"/api/v1/projects/{project_id}{READ_PATH}"
            ):
                payload = json.loads(request.post_data or "{}")
                sizes.append(len(payload.get("card_ids", [])))

        page.on("request", listener)
        return sizes

    def compose(self, panels, out_path, columns, image_width, sheet_width):
        figures = []
        for caption, path in panels:
            encoded = base64.b64encode(Path(path).read_bytes()).decode()
            figures.append(
                '<figure style="margin:0;background:#fff;border:1px solid #cbd5e1;'
                'border-radius:14px;padding:12px 12px 14px;">'
                "<figcaption style=\"font:600 15px/1.6 'Noto Sans CJK SC','Noto Sans SC',sans-serif;"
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
        sheet.wait_for_timeout(300)
        sheet.screenshot(path=str(out_path), full_page=True)
        sheet.close()

    def run_flow(self, width, height, suffix):
        self.reset_review_state()
        self.reset_muted_state()

        # ---------- 项目 A：205 张待验收 ----------
        page, errors = self.open_panel(width, height, self.review_project, "review")
        sizes = self.read_requests(page, self.review_project)

        before_button = page.locator(REVIEW_READ_BUTTON).first
        before_button.wait_for(state="visible")
        self.assertEqual(
            before_button.get_attribute("aria-label"),
            f"一键已读待验收的 {REVIEW_TOTAL} 张未读卡片",
            "待验收 Tab 应显示真实的 205 张未读数量",
        )
        self.assertEqual(
            self.dialog(page).locator(UNREAD_DOT).count(), REVIEW_TOTAL, "待验收列表应有 205 个未读圆点"
        )
        before_shot = self.capture_page(page, f"chunk-before-{suffix}")

        # 让第二片（5 张）请求被服务端拒绝：第一片 200 张已成功，不能回滚成未读。
        seen = {"count": 0}

        def fail_second_chunk(route):
            seen["count"] += 1
            if seen["count"] == 2:
                route.fulfill(
                    status=500,
                    content_type="application/json",
                    body=json.dumps({"error": "injected failure on second chunk"}),
                )
            else:
                route.continue_()

        page.route(f"**/api/v1/projects/{self.review_project}{READ_PATH}", fail_second_chunk)
        with page.expect_request(lambda request: request.url.endswith(f"/{self.review_project}{READ_PATH}")) as first:
            before_button.click()
        first_ids = json.loads(first.value.post_data or "{}").get("card_ids", [])
        self.assertEqual(len(first_ids), LIMIT, "第一批应恰好携带 200 张")
        self.assertEqual(len(set(first_ids)), LIMIT, "第一批内不应重复 ID")

        partial_toast = "已标为已读 200 张，5 张失败"
        page.get_by_text(partial_toast).first.wait_for(state="visible", timeout=15000)
        page.wait_for_timeout(1200)  # 等重新同步完成
        partial_shot = self.capture_page(page, f"chunk-partial-{suffix}")

        self.assertEqual(sizes[:2], [LIMIT, REVIEW_TOTAL - LIMIT], "应只发两批，分别为 200 和 5 张")
        self.assertEqual(len(sizes), 2, "第二片失败后不应再发后续请求")

        after_partial = page.locator(REVIEW_READ_BUTTON).first
        self.assertEqual(
            after_partial.get_attribute("aria-label"),
            f"一键已读待验收的 {REVIEW_TOTAL - LIMIT} 张未读卡片",
            "部分失败后入口数量应为剩下的 5 张",
        )
        self.assertEqual(
            self.dialog(page).locator(UNREAD_DOT).count(), REVIEW_TOTAL - LIMIT, "列表应只剩 5 张未读"
        )

        # 接口层核对：已成功那 200 张确实是已读，没有回滚成未读。
        cards = self.cards_of(self.review_project)
        unread_review = [
            title
            for title, card in cards.items()
            if card.get("unread") and card.get("todo_state") == "review"
        ]
        self.assertEqual(len(unread_review), REVIEW_TOTAL - LIMIT, "服务端应只留下 5 张待验收未读")
        self.assertEqual(
            sorted(title for title, card in cards.items() if card.get("unread") and card.get("todo_state") == "todo"),
            sorted(todo_title(index) for index in range(1, TODO_UNREAD_TOTAL + 1)),
            "待办分组的 3 张未读不应被动到",
        )

        # 去掉故障后重试：只重发未完成的 5 张。
        page.unroute(f"**/api/v1/projects/{self.review_project}{READ_PATH}", fail_second_chunk)
        with page.expect_request(lambda request: request.url.endswith(f"/{self.review_project}{READ_PATH}")) as retry:
            after_partial.click()
        retry_ids = json.loads(retry.value.post_data or "{}").get("card_ids", [])
        self.assertEqual(len(retry_ids), REVIEW_TOTAL - LIMIT, "重试只应携带剩下的 5 张")
        self.assertEqual(set(retry_ids) & set(first_ids), set(), "重试不应重复发送已成功的 200 张")

        page.get_by_text("已标为已读 (5)").first.wait_for(state="visible", timeout=15000)
        page.wait_for_timeout(1200)
        done_shot = self.capture_page(page, f"chunk-done-{suffix}")

        self.assertEqual(sizes, [LIMIT, REVIEW_TOTAL - LIMIT, REVIEW_TOTAL - LIMIT], "总共三批请求，张数如上")
        self.assertEqual(page.locator(REVIEW_READ_BUTTON).count(), 0, "全部已读后一键已读入口应消失")
        self.assertEqual(self.dialog(page).locator(UNREAD_DOT).count(), 0, "待验收列表不应残留未读圆点")

        cards = self.cards_of(self.review_project)
        self.assertEqual(
            sorted(title for title, card in cards.items() if card.get("unread")),
            sorted(todo_title(index) for index in range(1, TODO_UNREAD_TOTAL + 1)),
            "全部完成后只应剩下待办的 3 张未读",
        )
        self.assertEqual(
            len([card for card in cards.values() if card.get("todo_state") == "review"]),
            REVIEW_TOTAL,
            "批量已读不应改变待验收生命周期",
        )
        for card in cards.values():
            self.assertIsNone(card.get("pinned_at"), "批量已读不应改变置顶状态")
        page.close()

        # ---------- 项目 B：免打扰讨论旧入口 205 张 ----------
        page, muted_errors = self.open_panel(width, height, self.muted_project, "discussion")
        muted_sizes = self.read_requests(page, self.muted_project)

        section = page.locator(MUTED_SECTION).first
        section.wait_for(state="visible")
        muted_button = section.locator('button[aria-label="全部已读"]').first
        muted_button.wait_for(state="visible")
        self.assertIn(f"{MUTED_TOTAL} 未读", section.inner_text(), "免打扰分组应显示 205 未读")
        muted_before_shot = self.capture_page(page, f"muted-before-{suffix}")

        muted_button.click()
        page.get_by_text(f"已标为已读 ({MUTED_TOTAL})").first.wait_for(state="visible", timeout=20000)
        page.wait_for_timeout(1200)
        muted_after_shot = self.capture_page(page, f"muted-after-{suffix}")

        self.assertEqual(
            muted_sizes, [LIMIT, MUTED_TOTAL - LIMIT], "旧入口应发 200 + 5 两批，不再整批失败"
        )
        self.assertEqual(
            page.locator(f'{MUTED_SECTION} button[aria-label="全部已读"]').count(),
            0,
            "旧入口完成后不应再有全部已读按钮",
        )
        muted_cards = self.session.call("GET", f"/projects/{self.muted_project}/cards")
        self.assertEqual(
            [card for card in muted_cards if card.get("unread")], [], "免打扰讨论应全部变为已读"
        )
        self.assertEqual(errors, [], "项目 A 浏览器 JavaScript 报错")
        self.assertEqual(muted_errors, [], "项目 B 浏览器 JavaScript 报错")
        page.close()

        columns = 2
        image_width = width - 32 if width < 600 else 576
        panels = [
            (f"① 待验收 Tab：205 张未读，入口显示「一键已读 (205)」", before_shot),
            (f"② 中途失败：提示已标 200 张 / 5 张失败，入口变成「一键已读 (5)」", partial_shot),
            (f"③ 重试成功：只重发 5 张，提示「已标为已读 (5)」，入口消失", done_shot),
            (f"④免打扰分组旧入口：{MUTED_TOTAL} 张未读，全部已读按钮仍在", muted_before_shot),
            ("⑤ 旧入口点击后：200 + 5 两批完成，未读归零", muted_after_shot),
        ]
        # 补一张待办分组截图，证明只改读状态、不碰其他分组。
        page, _ = self.open_panel(width, height, self.review_project, "todo")
        todo_shot = self.capture_page(page, f"todo-after-{suffix}")
        page.close()
        panels.append((f"⑥ 待办分组：{TODO_UNREAD_TOTAL} 张未读原样保留", todo_shot))

        out_path = OUT / f"bulk-mark-read-chunking-{suffix}.png"
        OUT.mkdir(parents=True, exist_ok=True)
        sheet_width = columns * (image_width + 26) + 16 + 36
        self.compose(panels, out_path, columns, image_width, sheet_width)

    def test_desktop(self):
        self.run_flow(1280, 900, "desktop")

    def test_narrow(self):
        self.run_flow(390, 844, "narrow")


if __name__ == "__main__":
    unittest.main(argv=[sys.argv[0], "-v"])
