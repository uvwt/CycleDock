"""思考强度下拉的浏览器校验与截图（对 e2e/mock-server.mjs 夹具，不是真实上游）。

用法：node e2e/mock-server.mjs & python e2e/reasoning-effort-proof.py http://127.0.0.1:4188
"""
import sys
import unittest
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:4188"
if len(sys.argv) > 1:
    sys.argv.pop(1)

OUT = Path(__file__).resolve().parent.parent / "browser-proof"
OUT.mkdir(exist_ok=True)
SETTINGS_URL = BASE + "/settings/models"
MODEL = "gpt-6.3-astra"


class ReasoningEffortProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    def open_settings(self, width, height):
        page = self.browser.new_page(viewport={"width": width, "height": height})
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.goto(SETTINGS_URL)
        page.get_by_text("模型路由").first.wait_for()
        page.wait_for_timeout(600)
        return page, errors

    def settle(self, page):
        # 让 Route 行完整落在视口里，而不是压在底部边缘
        row = page.locator('select[aria-label="模型"]:visible').first
        box = row.bounding_box()
        page.mouse.move(box["x"] + box["width"] / 2, box["y"] + 8)
        page.mouse.wheel(0, 220)
        page.wait_for_timeout(350)

    def shot(self, page, name, scroll=True):
        if scroll:
            self.settle(page)
        path = OUT / name
        page.screenshot(path=str(path), full_page=False)
        return path

    def test_01_desktop_unsupported_model(self):
        page, errors = self.open_settings(1280, 860)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        # 明确切到没有档位声明的模型，避免夹具里上一次保存的状态影响判断
        page.locator('select[aria-label="模型"]:visible').first.select_option(
            "example-model"
        )
        page.wait_for_timeout(400)
        marker = page.locator('[data-testid="reasoning-effort-unsupported"]:visible')
        self.assertEqual(marker.count(), 1)
        self.assertEqual(marker.first.inner_text().strip(), "档位:不支持")
        self.assertEqual(
            page.locator('[data-testid="reasoning-effort-select"]:visible').count(), 0
        )
        marker.first.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        self.shot(page, "reasoning-effort-desktop-unsupported.png")
        page.close()

    def test_02_desktop_supported_model_high(self):
        page, errors = self.open_settings(1280, 860)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        # 模型下拉选到声明了档位的模型，思考强度才出现
        model = page.locator('select[aria-label="模型"]:visible').first
        model.select_option(MODEL)
        page.wait_for_timeout(400)
        effort = page.locator('[data-testid="reasoning-effort-select"]:visible').first
        effort.wait_for()
        self.assertEqual(
            effort.locator("option").all_inner_texts(),
            ["跟随模型默认", "低", "中", "高", "很高", "最高"],
        )
        self.detail = effort
        # 展开状态：先把 Route 行摆到视口中间，再点开下拉，避免截到贴在底边的展开层
        effort.scroll_into_view_if_needed()
        self.settle(page)
        effort.click()
        page.wait_for_timeout(400)
        self.shot(page, "reasoning-effort-desktop-open.png", scroll=False)
        page.keyboard.press("Escape")
        page.wait_for_timeout(200)

        effort.select_option("high")
        page.wait_for_timeout(300)
        self.assertEqual(effort.input_value(), "high")
        effort.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        self.shot(page, "reasoning-effort-desktop-high.png")

        # 保存后重新加载仍然回显「高」，且没有回落到跟随默认
        page.get_by_role("button", name="保存模型路由").first.click()
        page.wait_for_timeout(1200)
        page.goto(SETTINGS_URL)
        page.get_by_text("模型路由").first.wait_for()
        page.wait_for_timeout(900)
        reloaded = page.locator('[data-testid="reasoning-effort-select"]:visible').first
        reloaded.wait_for()
        self.assertEqual(reloaded.input_value(), "high")
        self.assertEqual(reloaded.locator("option:checked").inner_text(), "高")
        self.shot(page, "reasoning-effort-desktop-reloaded.png")
        page.close()

    def test_03_narrow_supported_model(self):
        page, errors = self.open_settings(390, 780)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        model = page.locator('select[aria-label="模型"]:visible').first
        model.select_option(MODEL)
        page.wait_for_timeout(400)
        effort = page.locator('[data-testid="reasoning-effort-select"]:visible').first
        effort.wait_for()
        effort.select_option("high")
        page.wait_for_timeout(300)
        effort.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        self.shot(page, "reasoning-effort-narrow-high.png")
        page.close()

    def test_04_narrow_unsupported_model(self):
        page, errors = self.open_settings(390, 780)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        # 从已保存「高」的模型切到没有档位的模型：下拉消失、提示不支持，旧档位不跟过来
        page.locator('select[aria-label="模型"]:visible').first.select_option(
            "example-model"
        )
        page.wait_for_timeout(400)
        marker = page.locator('[data-testid="reasoning-effort-unsupported"]:visible')
        self.assertEqual(marker.count(), 1)
        self.assertEqual(marker.first.inner_text().strip(), "档位:不支持")
        self.assertEqual(
            page.locator('[data-testid="reasoning-effort-select"]:visible').count(), 0
        )
        marker.first.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        self.shot(page, "reasoning-effort-narrow-unsupported.png")
        page.close()


if __name__ == "__main__":
    unittest.main()
