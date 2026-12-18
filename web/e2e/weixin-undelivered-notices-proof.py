"""微信通道「未送达通知」的浏览器校验与截图。

用法：node e2e/mock-server.mjs & uv run --with playwright python e2e/weixin-undelivered-notices-proof.py http://127.0.0.1:4188
"""
import sys
import unittest
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:4188"
if len(sys.argv) > 1:
    sys.argv.pop(1)

OUT = Path(__file__).resolve().parent.parent / "browser-proof"
SETTINGS_URL = BASE + "/settings/channels"
BLOCK = '[data-testid="remote-channel-undelivered-notices"]'


class WeixinUndeliveredNoticesProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    def open_channels(self, width, height):
        page = self.browser.new_page(viewport={"width": width, "height": height})
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.goto(SETTINGS_URL)
        page.locator(BLOCK).first.wait_for(timeout=15000)
        page.wait_for_timeout(400)
        return page, errors

    def assert_notice_block(self, page):
        block = page.locator(BLOCK).first
        text = block.inner_text()
        self.assertIn("未送达通知 2 条", text)
        self.assertIn("等待重试", text)
        self.assertIn("最终未送达", text)
        self.assertIn("主动推送额度已用尽", text)
        self.assertIn("微信平台多次拒绝发送", text)
        self.assertIn("已尝试 5 次后停止重试", text)
        self.assertIn("含重要提醒", text)
        self.assertIn("4 条通知", text)
        self.assertNotIn("已送达", text)
        self.assertNotIn("发送成功", text)
        return block

    def test_desktop_shows_waiting_and_undelivered_notices(self):
        page, errors = self.open_channels(1280, 860)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        block = self.assert_notice_block(page)
        block.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(OUT / "weixin-undelivered-notices-desktop.png"))
        page.close()

    def test_narrow_shows_waiting_and_undelivered_notices(self):
        page, errors = self.open_channels(390, 844)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        block = self.assert_notice_block(page)
        block.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(OUT / "weixin-undelivered-notices-narrow.png"))
        page.close()


if __name__ == "__main__":
    unittest.main()
