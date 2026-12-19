"""首页「概要」的浏览器校验与截图（对 e2e/mock-server.mjs 夹具，不是真实上游数据）。

覆盖：异常/待确认混排、无急事、AI 失败回退，以及桌面与手机窄屏的同一份构建。
截图写入 web/browser-proof/，供 Review 对照。

用法：node e2e/mock-server.mjs & python e2e/home-overview-proof.py http://[IP]:4188
"""
import sys
import unittest
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://[IP]:4188"
if len(sys.argv) > 1:
    sys.argv.pop(1)

OUT = Path(__file__).resolve().parent.parent / "browser-proof"
OUT.mkdir(exist_ok=True)

DESKTOP = {"width": 1280, "height": 860}
NARROW = {"width": 390, "height": 844}


class HomeOverviewProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    def open_home(self, viewport, mode):
        page = self.browser.new_page(viewport=viewport)
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.request.post(
            BASE + "/api/v1/__fixture/overview-mode", data={"mode": mode}
        )
        page.goto(BASE + "/chat?project=demo-project")
        page.get_by_test_id("home-overview").wait_for()
        page.wait_for_timeout(500)
        return page, errors

    def assert_first_screen(self, page, viewport, max_index=0):
        items = page.get_by_test_id("home-overview-item")
        box = items.nth(max_index).bounding_box()
        self.assertIsNotNone(box)
        self.assertLess(
            box["y"] + box["height"],
            viewport["height"],
            f"首屏（{viewport['width']}x{viewport['height']}）看不到第 {max_index + 1} 条事项",
        )
        self.assertLessEqual(
            page.evaluate("document.documentElement.scrollWidth"),
            viewport["width"],
            "出现横向溢出",
        )

    def test_mixed_desktop(self):
        page, errors = self.open_home(DESKTOP, "mixed")
        expect(page.get_by_test_id("home-overview-item")).to_have_count(3)
        self.assert_first_screen(page, DESKTOP, 0)
        page.screenshot(path=str(OUT / "home-overview-mixed-desktop.png"))
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()

    def test_mixed_narrow(self):
        page, errors = self.open_home(NARROW, "mixed")
        expect(page.get_by_test_id("home-overview-item")).to_have_count(3)
        self.assert_first_screen(page, NARROW, 0)
        page.screenshot(path=str(OUT / "home-overview-mixed-narrow.png"))
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()

    def test_clear_desktop_and_narrow(self):
        for viewport, name in (
            (DESKTOP, "home-overview-clear-desktop.png"),
            (NARROW, "home-overview-clear-narrow.png"),
        ):
            page, errors = self.open_home(viewport, "clear")
            expect(page.get_by_test_id("home-overview-empty")).to_be_visible()
            expect(page.get_by_test_id("home-overview-routine")).to_be_visible()
            page.screenshot(path=str(OUT / name))
            self.assertEqual(errors, [], "Browser JavaScript errors")
            page.close()

    def test_failed_fallback_desktop(self):
        page, errors = self.open_home(DESKTOP, "failed")
        expect(page.get_by_test_id("home-overview-status")).to_contain_text(
            "概要生成失败，先显示已核实的事项"
        )
        expect(page.get_by_test_id("home-overview-item")).to_have_count(3)
        page.screenshot(path=str(OUT / "home-overview-failed-desktop.png"))
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()

    def test_focus_mode_kept_desktop(self):
        page, errors = self.open_home(DESKTOP, "mixed")
        page.get_by_test_id("home-mode-focus").click()
        expect(page.get_by_test_id("home-overview")).to_have_count(0)
        page.get_by_text("当前焦点").wait_for()
        page.wait_for_timeout(300)
        page.screenshot(path=str(OUT / "home-overview-focus-desktop.png"))
        self.assertEqual(errors, [], "Browser JavaScript errors")
        page.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
