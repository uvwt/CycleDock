"""设置页单开关 + 卡片级完成/待验收开关的浏览器校验与截图。

校验「设置页只留浏览器通知一个开关」以及卡片详情里的完成/待验收开关。

用法：npm run build && MOCK_PORT=4188 node e2e/mock-server.mjs &&
     python e2e/notification-preferences-proof.py http://[::1]:4188
只打隔离 fixture（e2e/mock-server.mjs），不触碰真实卡片、真实通知与生产配置。
"""
import sys
import unittest
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://[::1]:4188"
if len(sys.argv) > 1:
    sys.argv.pop(1)

OUT = Path(__file__).resolve().parent.parent / "browser-proof"
OUT.mkdir(parents=True, exist_ok=True)

SETTINGS_URL = BASE + "/settings/general"
CARD_URL = BASE + "/cards/demo-project/todo-1"
HINT = '[data-testid="notification-always-on-hint"]'
HINT_TEXT = (
    "失败、超时、连续失败熔断和待人工确认的工具审批一定会推送，不受这里的开关影响。"
    "待办完成与待验收默认不发通知；想收某张卡的提醒，在卡片详情或菜单里单独开启。"
    "定时巡检、聊天回复与站内状态不受影响。"
)


class NotificationSettingsProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    def open_settings(self, width, height):
        # 无头 Chromium 拿不到真实的通知权限（真实浏览器里由用户点开关时申请），
        # 这里用初始化桩把权限态固定为「已授权」，避免截图里混入与文案无关的环境提示。
        context = self.browser.new_context(viewport={"width": width, "height": height})
        page = context.new_page()
        page.add_init_script(
            "Object.defineProperty(Notification, 'permission', {get: () => 'granted'});"
        )
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.goto(SETTINGS_URL)
        page.wait_for_selector(HINT)
        return page, errors

    def assert_single_switch(self, page):
        switches = page.locator('button[role="switch"]')
        # 通知设置里只允许「浏览器通知」一个开关，Workspace 级待办开关必须彻底消失。
        self.assertEqual(switches.count(), 1)
        self.assertEqual(switches.first.get_attribute("aria-label"), "浏览器通知")
        self.assertEqual(
            page.locator('[data-testid="workspace-todo-notification-switch"]').count(), 0
        )
        self.assertEqual(page.get_by_text("待办完成/待验收通知", exact=True).count(), 0)
        hint = page.locator(HINT)
        expect(hint).to_be_visible()
        self.assertEqual(hint.inner_text().strip(), HINT_TEXT)
        # 说明必须在同一个 Field 里、紧跟开关下方，而不是另一个并列开关段落。
        self.assertEqual(hint.evaluate("el => el.previousElementSibling !== null"), True)

    def test_desktop_settings_single_switch(self):
        page, errors = self.open_settings(1280, 860)
        try:
            self.assert_single_switch(page)
            self.assertEqual(errors, [], "Browser JavaScript errors")
            self.assertEqual(
                page.evaluate("Notification.permission"), "granted", "测试桩未生效"
            )
            page.screenshot(
                path=str(OUT / "notification-settings-desktop.png"), full_page=True
            )
        finally:
            page.close()

    def test_narrow_settings_single_switch(self):
        page, errors = self.open_settings(390, 844)
        try:
            self.assert_single_switch(page)
            self.assertEqual(errors, [], "Browser JavaScript errors")
            page.screenshot(
                path=str(OUT / "notification-settings-narrow.png"), full_page=True
            )
        finally:
            page.close()

    def test_card_level_toggle_on(self):
        page = self.browser.new_page(viewport={"width": 1280, "height": 860})
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        posts = []
        page.on(
            "request",
            lambda req: posts.append((req.method, req.url, req.post_data))
            if req.method == "POST" and "/notifications" in req.url
            else None,
        )
        # fixture 内存态会被上一次运行改成 on，先复位成 default 再断言「默认不发」。
        reset = page.request.post(
            BASE + "/api/v1/cards/todo-1/notifications",
            data={"todo_notification_mode": "default"},
        )
        self.assertEqual(reset.status, 200, f"复位卡片默认态失败: {reset.status}")
        page.goto(CARD_URL)
        # 卡片设置藏在标题胶囊打开的详情抽屉里，先进入抽屉再展开「卡片设置」。
        details = page.locator(
            'main [data-testid="card-header-title-button"]:visible'
        ).first
        details.click()
        page.wait_for_selector(
            '[data-testid="card-detail-settings-toggle"]', timeout=30000
        )
        page.locator('[data-testid="card-detail-settings-toggle"]').click()
        row = page.locator('[data-testid="card-todo-notification-row"]')
        expect(row).to_be_visible()
        switch = row.locator('button[role="switch"]')
        # 默认不发：关态说明必须写清「默认不发」并说明哪些仍然会通知。
        expect(row).to_contain_text("默认不发；失败、超时、熔断和工具审批仍会通知")
        expect(row).to_contain_text(
            "待办完成或进入待验收默认不发通知；在本卡开启后，完成或进入待验收会提醒一次。"
        )
        self.assertEqual(switch.get_attribute("aria-checked"), "false")
        switch.click()
        expect(row).to_contain_text("已开启：待办完成或进入待验收时通知")
        page.wait_for_timeout(500)
        self.assertTrue(
            any(body and "todo_notification_mode" in body for _, _, body in posts),
            f"缺少卡片级开关请求: {posts}",
        )
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.screenshot(
            path=str(OUT / "notification-card-toggle-on.png"), full_page=True
        )
        page.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
