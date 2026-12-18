"""思考档位的浏览器校验与截图（对 e2e/mock-server.mjs 夹具，不是真实上游）。

覆盖新语义：设置页不再有「模型名后缀档位」勾选步骤；没有档位证据时显示「未知」并保留手填入口；
手填优先于自动识别；清空手填后回到自动结果。桌面与窄屏用同一份构建、同一份夹具。

用法：node e2e/mock-server.mjs & python e2e/reasoning-effort-proof.py http://127.0.0.1:4188
"""
import os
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
# CPA 中转站只给模型 ID，不给档位声明；档位靠手填或后缀探测。
CPA_MODEL = "deepseek-v4.1-flash"
# 普通服务明确声明了两档 low/high，用来验证自动识别。
DECLARED_MODEL = "example-model-pro"


class ReasoningEffortProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.engine = sync_playwright().start()
        # 无网环境可用 PROOF_CHROMIUM 指向本机 Chromium；CI 默认走 Playwright 自带浏览器。
        chromium_path = os.environ.get("PROOF_CHROMIUM") or None
        cls.browser = cls.engine.chromium.launch(headless=True, executable_path=chromium_path)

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

    def settle(self, page, anchor):
        # 把档位证据行滚到视口中间：设置页的可滚动容器是内层 div，
        # 所以用元素自身的 scrollIntoView 而不是窗口滚动，截图才看得到证据行。
        anchor.evaluate("el => el.scrollIntoView({block: 'center', inline: 'nearest'})")
        page.wait_for_timeout(400)

    def shot(self, page, name, anchor=None):
        if anchor is not None:
            self.settle(page, anchor)
        path = OUT / name
        page.screenshot(path=str(path), full_page=False)
        return path

    def select_model(self, page, model):
        page.locator('select[aria-label="模型"]:visible').first.select_option(model)
        page.wait_for_timeout(400)

    def test_01_desktop_unknown_with_manual_entry(self):
        page, errors = self.open_settings(1280, 860)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        # 设置页已取消「模型名后缀档位」勾选：不显示，也不出现在任何位置。
        self.assertEqual(
            page.locator('[data-testid="reasoning-suffix-compatible"]:visible').count(), 0
        )
        self.assertEqual(page.get_by_text("模型名后缀档位").count(), 0)
        # example-model 没有任何档位证据：显示未知，而不是「不支持」。
        self.select_model(page, "example-model")
        marker = page.locator('[data-testid="reasoning-effort-unknown"]:visible')
        self.assertEqual(marker.count(), 1)
        self.assertEqual(marker.first.inner_text().strip(), "档位:未知")
        self.assertEqual(
            page.locator('[data-testid="reasoning-effort-select"]:visible').count(), 0
        )
        marker.first.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        self.shot(page, "reasoning-effort-desktop-unknown.png", anchor=marker.first)

        # 未知不等于不支持：打开手填面板，输入该路由支持的档位。
        page.locator('[data-testid="reasoning-levels-edit"]:visible').first.click()
        page.wait_for_timeout(300)
        manual = page.locator('[data-testid="reasoning-levels-manual"]:visible').first
        manual.wait_for()
        manual.fill("low, medium, high, xhigh, max")
        page.wait_for_timeout(400)
        source_anchor = page.locator('[data-testid="reasoning-levels-source"]:visible').first
        self.shot(page, "reasoning-effort-desktop-manual-edit.png", anchor=source_anchor)
        # 手填后立刻出现档位下拉，且来源标成手填。
        effort = page.locator('[data-testid="reasoning-effort-select"]:visible').first
        effort.wait_for()
        self.assertEqual(
            effort.locator("option").all_inner_texts(),
            ["跟随模型默认", "低", "中", "高", "很高", "最高"],
        )
        source = page.locator('[data-testid="reasoning-levels-source"]:visible').first
        self.assertEqual(source.inner_text().strip(), "手填")
        effort.select_option("high")
        page.wait_for_timeout(300)
        self.shot(page, "reasoning-effort-desktop-manual-high.png", anchor=source_anchor)
        page.close()

    def test_02_desktop_declared_levels_and_clear(self):
        page, errors = self.open_settings(1280, 860)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        # 普通服务声明了 low/high：自动识别直接可用，来源标成上游声明。
        self.select_model(page, DECLARED_MODEL)
        effort = page.locator('[data-testid="reasoning-effort-select"]:visible').first
        effort.wait_for()
        self.assertEqual(
            effort.locator("option").all_inner_texts(),
            ["跟随模型默认", "低", "高"],
        )
        source = page.locator('[data-testid="reasoning-levels-source"]:visible').first
        self.assertEqual(source.inner_text().strip(), "上游声明")
        effort.select_option("high")
        page.wait_for_timeout(300)
        self.shot(
            page,
            "reasoning-effort-desktop-declared.png",
            anchor=page.locator('[data-testid="reasoning-levels-source"]:visible').first,
        )
        page.close()

    def test_03_narrow_unknown_and_manual(self):
        page, errors = self.open_settings(420, 900)
        self.assertEqual(errors, [], "Browser JavaScript errors")
        self.assertEqual(
            page.locator('[data-testid="reasoning-suffix-compatible"]:visible').count(), 0
        )
        self.assertEqual(page.get_by_text("模型名后缀档位").count(), 0)
        self.select_model(page, CPA_MODEL)
        marker = page.locator('[data-testid="reasoning-effort-unknown"]:visible')
        self.assertEqual(marker.count(), 1)
        marker.first.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        self.shot(page, "reasoning-effort-narrow-unknown.png", anchor=marker.first)

        page.locator('[data-testid="reasoning-levels-edit"]:visible').first.click()
        page.wait_for_timeout(300)
        manual = page.locator('[data-testid="reasoning-levels-manual"]:visible').first
        manual.wait_for()
        manual.fill("low, medium, high")
        page.wait_for_timeout(400)
        narrow_anchor = page.locator('[data-testid="reasoning-levels-source"]:visible').first
        self.shot(page, "reasoning-effort-narrow-manual-edit.png", anchor=narrow_anchor)
        effort = page.locator('[data-testid="reasoning-effort-select"]:visible').first
        effort.wait_for()
        self.assertEqual(
            effort.locator("option").all_inner_texts(),
            ["跟随模型默认", "低", "中", "高"],
        )
        effort.select_option("medium")
        page.wait_for_timeout(300)
        self.shot(page, "reasoning-effort-narrow-manual-medium.png", anchor=narrow_anchor)

        # 清空手填：回到自动，这里没有声明也没有探测，所以重新显示未知。
        manual.fill("")
        page.wait_for_timeout(400)
        self.assertEqual(
            page.locator('[data-testid="reasoning-effort-unknown"]:visible').count(), 1
        )
        self.shot(
            page,
            "reasoning-effort-narrow-manual-cleared.png",
            anchor=page.locator('[data-testid="reasoning-effort-unknown"]:visible').first,
        )
        page.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
