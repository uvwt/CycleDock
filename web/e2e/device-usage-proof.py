"""设备执行记录的浏览器校验与截图。

用法：node e2e/mock-server.mjs（另开一个终端跑 npm run dev 或 preview）
      python e2e/device-usage-proof.py http://127.0.0.1:4188
"""

import sys
import unittest
from pathlib import Path

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:4188"
if len(sys.argv) > 1:
    sys.argv.pop(1)

OUT = Path(__file__).resolve().parent.parent / "browser-proof"
OUT.mkdir(parents=True, exist_ok=True)

# 用户不该再看到底层调度术语。
JARGON = ["轮次", "第 1 轮", "第 2 轮", "次执行", "收到回执", "排程", "Turn", "Attempt"]

STATES = {
    # todo-1：同一目的连续两步合并一行 + 换目的另起一行 + 两条没写目的的动作记录。
    "all-success": ("demo-project", "todo-1", 4, ["succeeded", "succeeded", "succeeded", "succeeded"]),
    "has-failure": ("demo-project", "ongoing-1", 3, ["succeeded", "succeeded", "failed"]),
    "empty": ("demo-project-b", "todo-b", 0, []),
}

SIZES = {"desktop": (1280, 900), "narrow": (390, 844)}


class DeviceUsageProof(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    def open_section(self, project, card, size):
        width, height = SIZES[size]
        page = self.browser.new_page(viewport={"width": width, "height": height})
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.goto(f"{BASE}/cards/{project}/{card}")
        page.locator('main [data-testid="card-header-title-button"]:visible').first.click()
        section = page.locator('[data-testid="card-device-usage"]').first
        section.wait_for()
        page.wait_for_timeout(300)
        if not section.evaluate("el => el.open"):
            section.locator("summary").first.click()
            page.wait_for_timeout(400)
        self.assertTrue(section.evaluate("el => el.open"), "section did not expand")
        return page, section, errors

    def test_all_success(self):
        for size in SIZES:
            with self.subTest(size=size):
                page, section, errors = self.open_section("demo-project", "todo-1", size)
                self.assertEqual(errors, [], "Browser JavaScript errors")
                self.assert_section(section, "all-success")
                self.shot(page, section, "all-success", size)
                page.close()

    def test_has_failure(self):
        for size in SIZES:
            with self.subTest(size=size):
                page, section, errors = self.open_section("demo-project", "ongoing-1", size)
                self.assertEqual(errors, [], "Browser JavaScript errors")
                self.assert_section(section, "has-failure")
                self.shot(page, section, "has-failure", size)
                page.close()

    def test_empty(self):
        for size in SIZES:
            with self.subTest(size=size):
                page, section, errors = self.open_section("demo-project-b", "todo-b", size)
                self.assertEqual(errors, [], "Browser JavaScript errors")
                self.assert_section(section, "empty")
                self.shot(page, section, "empty", size)
                page.close()

    def assert_section(self, section, state):
        _, _, expected_count, expected_statuses = STATES[state]
        text = section.inner_text()
        for word in JARGON:
            self.assertNotIn(word, text, f"section still exposes {word}: {text}")
        self.assertNotIn("second line must stay hidden", text)

        summary = section.locator('[data-testid="device-usage-summary"]').first.inner_text()
        records = section.locator('[data-testid="device-usage-record"]')
        self.assertEqual(records.count(), expected_count, summary)
        statuses = [
            records.nth(index).locator("[data-status]").first.get_attribute("data-status")
            for index in range(records.count())
        ]
        self.assertEqual(statuses, expected_statuses)
        self.assertTrue(summary.strip(), "collapsed summary should never be empty")

        purposes = [
            records.nth(index).locator('[data-testid="device-usage-purpose"]').count()
            for index in range(records.count())
        ]
        if state == "all-success":
            self.assertNotIn("重试", text)
            self.assertIn("耗时", text)
            # 前两条是带目的的阶段（同一目的两步已归并成一行，换目的另起一行），后两条没写目的。
            self.assertEqual(purposes, [1, 1, 0, 0])
            self.assertIn("改用增量同步后重跑备份", records.nth(0).inner_text())
            self.assertIn("先确认备份脚本卡在哪一步", records.nth(1).inner_text())
            self.assertNotIn("先确认备份脚本卡在哪一步", records.nth(2).inner_text())
            # 同一轮次同一设备换目的后分成两行，不再合成一条。
            self.assertEqual(records.nth(0).locator('[data-testid="device-usage-purpose"]').inner_text(), "改用增量同步后重跑备份")
            self.assertEqual(records.nth(1).locator('[data-testid="device-usage-purpose"]').inner_text(), "先确认备份脚本卡在哪一步")
        if state == "has-failure":
            self.assertIn("重试后成功", text)
            self.assertIn("失败", text)
            self.assertIn("磁盘空间", text)
            self.assertEqual(purposes, [0, 0, 1])
            self.assertIn("排查备份目录为什么写不进去", records.nth(2).inner_text())
        if state == "empty":
            self.assertIn("暂无执行记录", summary)
            self.assertIn("暂无执行记录", text)

    def shot(self, page, section, state, size):
        section.scroll_into_view_if_needed()
        page.wait_for_timeout(300)
        path = OUT / f"device-usage-{state}-{size}.png"
        page.screenshot(path=str(path))
        self.assertTrue(path.exists())


if __name__ == "__main__":
    unittest.main(verbosity=2)
