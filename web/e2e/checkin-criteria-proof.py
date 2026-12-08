"""巡检判定条件的浏览器校验与截图。

用法：node e2e/mock-server.mjs & python e2e/checkin-criteria-proof.py http://127.0.0.1:4188
"""
import sys
import unittest
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:4188"
if len(sys.argv) > 1:
    sys.argv.pop(1)

OUT = Path(__file__).resolve().parent.parent / "browser-proof"
CARD_URL = BASE + "/cards/demo-project/ongoing-1"
SAVED = "能取到信息就算健康，没发现好价不算异常。"


class CheckinCriteriaProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    def open_detail(self, width, height):
        page = self.browser.new_page(viewport={"width": width, "height": height})
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.goto(CARD_URL)
        page.locator('main [data-testid="card-header-title-button"]:visible').first.click()
        page.get_by_text("巡检判定条件").first.wait_for()
        page.wait_for_timeout(400)
        return page, errors

    def test_desktop_shows_criteria(self):
        page, errors = self.open_detail(1280, 860)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.locator('[data-testid="checkin-criteria"]').first.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        self.assertTrue(page.get_by_text(SAVED).first.is_visible())
        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(OUT / "checkin-criteria-desktop.png"))
        page.close()

    def test_narrow_shows_criteria(self):
        page, errors = self.open_detail(390, 844)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        section = page.locator('[data-testid="checkin-criteria"]').first
        section.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        self.assertTrue(section.is_visible())
        # 窄屏下条件文本可能被前面的用例改写过，这里只校验它确实有已保存内容。
        self.assertNotIn("未配置", section.inner_text())
        OUT.mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(OUT / "checkin-criteria-narrow.png"))
        page.close()

    def test_human_edit_round_trip(self):
        page, errors = self.open_detail(1280, 860)
        # 只在「巡检判定条件」区块内操作，避免命中其他面板的编辑按钮。
        section = page.locator('[data-testid="checkin-criteria"]').first
        section.get_by_role("button", name="修改").first.click()
        textarea = section.locator("textarea").first
        textarea.wait_for()
        edited = "取不到数据才算异常，没发现好价不算异常。"
        textarea.fill(edited)
        save_button = section.get_by_role("button", name="保存").first
        save_button.wait_for()
        self.assertTrue(save_button.is_enabled(), "填写后保存按钮应可点击")
        with page.expect_request(
            lambda request: request.method == "PATCH"
            and "/api/v1/cards/ongoing-1" in request.url
        ) as patched:
            save_button.click()
        self.assertEqual(patched.value.method, "PATCH")
        page.wait_for_timeout(600)
        self.assertTrue(page.get_by_text(edited).first.is_visible())
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()


if __name__ == "__main__":
    unittest.main(argv=[sys.argv[0], "-v"])
