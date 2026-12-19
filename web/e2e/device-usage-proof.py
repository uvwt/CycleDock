"""设备执行记录的浏览器校验与截图。

覆盖：设备执行记录按设备分组（设备名只在组头出现一次）、各状态徽标、目的归并、
相对时间可点开绝对时间、空状态，以及桌面与窄屏同版截图。

用法：node e2e/mock-server.mjs（另开一个终端跑 npm run build 产出 dist）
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
    # todo-1：同一目的连续两步合并一行、换目的另起一行、没写目的只显示动作；两台设备各一组。
    "all-success": {
        "project": "demo-project",
        "card": "todo-1",
        "statuses": ["succeeded", "succeeded", "succeeded", "succeeded"],
        "groups": [("MacMini", 3), ("TianYi", 1)],
    },
    # ongoing-1：最新一台设备重试后成功，之后换到另一台设备；仍按设备各成一组。
    "has-failure": {
        "project": "demo-project",
        "card": "ongoing-1",
        "statuses": ["succeeded", "succeeded", "failed"],
        "groups": [("TianYi", 1), ("MacMini", 2)],
    },
    # todo-many：同一台设备 12 条记录，设备名只该在组头出现一次。
    "many-single-device": {
        "project": "demo-project-b",
        "card": "todo-many",
        "statuses": ["succeeded"] * 7 + ["failed"] + ["succeeded"] * 4,
        "groups": [("Leslie", 12)],
    },
    "empty": {
        "project": "demo-project-b",
        "card": "todo-b",
        "statuses": [],
        "groups": [],
    },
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
        page.wait_for_timeout(300)
        return page, section, errors

    def test_all_success(self):
        self.check_state("all-success")

    def test_has_failure(self):
        self.check_state("has-failure")

    def test_many_single_device(self):
        self.check_state("many-single-device")

    def test_empty(self):
        self.check_state("empty")

    def check_state(self, state):
        for size in SIZES:
            with self.subTest(state=state, size=size):
                expected = STATES[state]
                page, section, errors = self.open_section(
                    expected["project"], expected["card"], size
                )
                self.assertEqual(errors, [], "Browser JavaScript errors")
                self.assert_section(section, state)
                self.shot(page, section, state, size)
                page.close()

    def assert_section(self, section, state):
        expected = STATES[state]
        expected_statuses = expected["statuses"]
        text = section.inner_text()
        for word in JARGON:
            self.assertNotIn(word, text, f"section still exposes {word}: {text}")
        self.assertNotIn("second line must stay hidden", text)

        summary = section.locator('[data-testid="device-usage-summary"]').first.inner_text()
        self.assertTrue(summary.strip(), "collapsed summary should never be empty")

        records = section.locator('[data-testid="device-usage-record"]')
        self.assertEqual(records.count(), len(expected_statuses), summary)
        statuses = [
            records.nth(index).locator("[data-status]").first.get_attribute("data-status")
            for index in range(records.count())
        ]
        self.assertEqual(statuses, expected_statuses)

        # 按设备分组：组数、组头顺序、组内条数，且设备名在列表里只出现一次。
        groups = section.locator('[data-testid="device-usage-group"]')
        self.assertEqual(groups.count(), len(expected["groups"]))
        group_names = [
            groups.nth(index)
            .locator('[data-testid="device-usage-group-name"]')
            .first.inner_text()
            .strip()
            for index in range(groups.count())
        ]
        self.assertEqual(group_names, [name for name, _ in expected["groups"]])
        if groups.count() > 0:
            list_text = section.locator('[data-testid="device-usage-list"]').first.inner_text()
            for name in group_names:
                self.assertEqual(
                    list_text.count(name),
                    1,
                    f"{name} should appear once in the record list: {list_text}",
                )
        for index, (name, count) in enumerate(expected["groups"]):
            group_records = groups.nth(index).locator('[data-testid="device-usage-record"]')
            self.assertEqual(group_records.count(), count, f"{name} group record count")

        # 每条记录仍保留可点开的相对时间。
        self.assertEqual(
            section.locator('[data-testid="device-usage-time"]').count(),
            len(expected_statuses),
        )
        if expected_statuses:
            first_record = records.first
            time_button = first_record.locator('[data-testid="device-usage-time"]').first
            title = time_button.get_attribute("title")
            self.assertTrue(title, "relative time should keep an absolute title")
            self.assertEqual(time_button.get_attribute("aria-expanded"), "false")
            time_button.click()
            self.assertEqual(time_button.get_attribute("aria-expanded"), "true")
            record_text = first_record.inner_text()
            self.assertIn(
                title,
                record_text,
                f"absolute time should show after click: {record_text}",
            )
            # 再点一次收起，截图保持默认状态。
            time_button.click()
            self.assertEqual(time_button.get_attribute("aria-expanded"), "false")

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
            self.assertEqual(
                records.nth(0).locator('[data-testid="device-usage-purpose"]').inner_text(),
                "改用增量同步后重跑备份",
            )
            self.assertEqual(
                records.nth(1).locator('[data-testid="device-usage-purpose"]').inner_text(),
                "先确认备份脚本卡在哪一步",
            )
        if state == "has-failure":
            self.assertIn("重试后成功", text)
            self.assertIn("失败", text)
            self.assertIn("磁盘空间", text)
            self.assertEqual(purposes, [0, 0, 1])
            self.assertIn("排查备份目录为什么写不进去", records.nth(2).inner_text())
        if state == "many-single-device":
            # 同一台设备 12 条记录：设备名只出现一次（上面已断言），每条都还有目的、时间与耗时。
            self.assertIn("耗时", text)
            self.assertEqual(purposes, [1] * 12)
            self.assertIn("没有进程在监听", text)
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
