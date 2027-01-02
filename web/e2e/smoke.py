"""Headless browser smoke tests against e2e/mock-server.mjs.

Run: MOCK_PORT=4190 node e2e/mock-server.mjs
     python e2e/smoke.py http://127.0.0.1:4190
This fixture is not a substitute for PostgreSQL integration testing.
"""
import copy
import json
import re
import sys
import unittest

from playwright.sync_api import expect, sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:4188"
if len(sys.argv) > 1:
    sys.argv.pop(1)


class CycleDockSmoke(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.engine = sync_playwright().start()
        cls.browser = cls.engine.chromium.launch(headless=True)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.engine.stop()

    def setUp(self):
        self.page = self.browser.new_page(viewport={"width": 1280, "height": 860})
        self.errors = []
        self.page.on("pageerror", lambda error: self.errors.append(str(error)))

    def tearDown(self):
        self.assertEqual(self.errors, [], "Browser JavaScript errors")
        self.page.close()

    def switch_project(self, name):
        self.page.get_by_role("button", name="选择项目").first.click()
        picker = self.page.get_by_role("menu")
        picker.wait_for()
        picker.get_by_role("menuitem", name=name, exact=True).click()

    def card_details_button(self):
        # 详情面板统一由标题胶囊开关：右上角独立「任务详情」按钮已移除，
        # 桌面端与移动端都通过同一个标题胶囊进入，故按测试标识定位。
        return self.page.locator(
            'main [data-testid="card-header-title-button"]:visible'
        ).first

    def discussion_action_button(self):
        sidebar = self.page.locator('aside[aria-label="讨论列表"]:visible')
        if (self.page.viewport_size or {}).get("width", 1280) < 1024 and not sidebar.is_visible():
            self.page.get_by_role("button", name="打开讨论列表").click()
        sidebar.wait_for()
        row = sidebar.locator('button[aria-current="page"]').locator("..")
        row.hover()
        return row.get_by_role("button", name="更多操作")

    def open_discussion_menu(self):
        self.discussion_action_button().click()
        if (self.page.viewport_size or {}).get("width", 1280) < 768:
            sheet = self.page.locator('[data-slot="sheet-content"]').last
            sheet.wait_for()
            return sheet
        menu = self.page.get_by_role("menu")
        menu.wait_for()
        return menu

    def open_task_details(self):
        self.card_details_button().click()
        details = self.page.get_by_role("region", name="任务详情", exact=True)
        details.wait_for()
        return details

    def test_default_home_is_new_session_with_overview_entry(self):
        # 默认首页（根路径 / 无明确目的地）直接呈现新建会话输入界面，不再先落概要。
        self.page.goto(BASE + "/")
        self.page.wait_for_url(BASE + "/chat")
        self.page.get_by_role("heading", name="今天想推进什么？").wait_for()
        self.assertEqual(self.page.get_by_test_id("overview-workbench").count(), 0)

        # 概要保持显式入口：点「工作台」进入独立概要路由。
        self.page.get_by_role("link", name="工作台").click()
        self.page.wait_for_url(re.compile(r"/overview/demo-project"))
        self.page.get_by_test_id("overview-workbench").wait_for()

        # 从概要返回（含浏览器后退）仍落在新建会话首页。
        self.page.go_back()
        self.page.wait_for_url(BASE + "/chat")
        self.page.get_by_role("heading", name="今天想推进什么？").wait_for()

    def test_discussion_workbench_composer_and_time_separator(self):
        self.page.goto(BASE + "/chat")
        self.page.get_by_role("heading", name="今天想推进什么？").wait_for()
        self.page.locator('aside[aria-label="讨论列表"]').wait_for()
        self.page.get_by_role(
            "button", name=re.compile("讨论服务器巡检计划")
        ).first.click()

        self.page.wait_for_url("**/chat/demo-project/discussion-1")
        self.page.get_by_text("我们需要每天自动检查服务器状态。").wait_for()
        self.page.get_by_text("建议监控 CPU、内存和容器健康").wait_for()

        self.assertEqual(self.page.locator("[data-time-separator]").count(), 1)
        self.assertEqual(
            self.page.locator('aside[aria-label="任务详情"]').count(), 0
        )
        menu = self.open_discussion_menu()
        menu.get_by_role("menuitem", name="编辑信息").click()
        self.page.get_by_role("dialog", name="编辑讨论信息").wait_for()
        self.page.keyboard.press("Escape")
        # 旧「生成任务」按钮已从会话工作台移除；编辑完应回到可输入状态。
        self.page.get_by_role("dialog", name="编辑讨论信息").wait_for(state="hidden")

        collapsed = self.page.locator(
            'textarea[aria-label="发送消息，继续推进任务…"]'
        )
        collapsed.wait_for()
        collapsed.focus()
        self.page.locator(
            'textarea[aria-label="发送消息，继续推进任务…"]'
        ).wait_for()

    def test_confirmation_uses_safe_focus_and_keeps_failed_delete_open(self):
        self.page.goto(BASE + "/chat/demo-project/discussion-1")
        self.open_discussion_menu().get_by_role("menuitem", name="删除讨论").click()
        confirmation = self.page.get_by_role("alertdialog", name="删除这个讨论？")
        cancel = confirmation.get_by_role("button", name="取消")
        cancel.wait_for()
        self.page.wait_for_function("document.activeElement?.textContent === '取消'")
        self.page.keyboard.press("Tab")
        self.assertTrue(confirmation.get_by_role("button", name="删除讨论", exact=True).evaluate("node => node === document.activeElement"))
        self.page.keyboard.press("Tab")
        self.assertTrue(cancel.evaluate("node => node === document.activeElement"))
        self.page.mouse.click(5, 5)
        self.assertTrue(confirmation.is_visible())

        pending_delete = []
        def hold_delete(route):
            if route.request.method == "DELETE":
                pending_delete.append(route)
            else:
                route.continue_()

        self.page.route("**/api/v1/cards/discussion-1", hold_delete)
        confirmation.get_by_role("button", name="删除讨论", exact=True).click()
        self.page.wait_for_function("document.querySelector('[role=alertdialog]')?.getAttribute('aria-busy') === 'true'")
        self.page.keyboard.press("Escape")
        self.assertTrue(confirmation.is_visible())
        self.assertFalse(cancel.is_enabled())
        pending_delete[0].fulfill(status=500, content_type="application/json", body='{"error":{"code":"fixture_failure","message":"模拟删除失败"}}')
        self.page.get_by_text("模拟删除失败", exact=True).wait_for()
        self.assertTrue(confirmation.is_visible())
        self.assertTrue(cancel.is_enabled())
        cancel.click()
        confirmation.wait_for(state="hidden")

    def test_edit_dialog_scrolls_on_small_screen_and_closes_with_escape(self):
        self.page.set_viewport_size({"width": 375, "height": 520})
        self.page.goto(BASE + "/chat/demo-project/discussion-1")
        self.open_discussion_menu().get_by_role("button", name="编辑信息").click()
        editor = self.page.get_by_role("dialog", name="编辑讨论信息")
        title = editor.get_by_placeholder("讨论标题")
        title.wait_for()
        self.page.wait_for_function("document.activeElement?.getAttribute('placeholder') === '讨论标题'")
        self.assertGreaterEqual(editor.get_by_placeholder("目标、范围与必要背景").evaluate("node => node.getBoundingClientRect().height"), 100)
        editor.get_by_role("button", name="保存", exact=True).scroll_into_view_if_needed()
        self.assertLessEqual(self.page.evaluate("document.documentElement.scrollWidth"), 375)
        self.page.keyboard.press("Escape")
        editor.wait_for(state="hidden")
        self.discussion_action_button().focus()
        self.page.keyboard.press("Enter")
        self.page.locator('[data-slot="sheet-content"]').last.wait_for()

    def test_composers_preserve_newline_and_ime_confirmation(self):
        for path, placeholder in [
            ("/chat?project=demo-project", "发送消息，开始讨论…"),
            ("/chat/demo-project/discussion-1", "发送消息，继续推进任务…"),
        ]:
            self.page.goto(BASE + path)
            self.page.locator('textarea[aria-label="' + placeholder + '"]').focus()
            composer = self.page.locator('textarea[aria-label="' + placeholder + '"]')
            composer.fill("保留输入")
            composer.dispatch_event("keydown", {"key": "Enter", "isComposing": True, "bubbles": True})
            self.assertEqual(composer.input_value(), "保留输入")
            composer.press("End")
            composer.press("Shift+Enter")
            self.assertEqual(composer.input_value(), "保留输入\n")
            self.assertEqual(self.page.url, BASE + path)

    def test_new_discussion_button_only_opens_draft_until_first_send(self):
        create_requests = []
        self.page.on(
            "request",
            lambda request: create_requests.append(request.url)
            if request.method == "POST"
            and request.url.endswith("/api/v1/projects/demo-project/discussions")
            else None,
        )

        self.page.goto(BASE + "/chat/demo-project/discussion-1")
        self.page.get_by_role("button", name="新建讨论", exact=True).click()
        self.page.wait_for_url("**/chat?project=demo-project")
        collapsed = self.page.locator(
            'textarea[aria-label="发送消息，开始讨论…"]'
        )
        collapsed.wait_for()
        self.page.wait_for_timeout(100)
        self.assertEqual(create_requests, [])

        # 草稿首页的“新建讨论”同样只回到草稿入口，不得提前落库。
        self.page.get_by_role("button", name="新建讨论", exact=True).click()
        self.page.wait_for_timeout(100)
        self.assertEqual(create_requests, [])

        collapsed.focus()
        self.page.locator(
            'textarea[aria-label="发送消息，开始讨论…"]'
        ).fill("只在发送第一句话时创建会话")
        self.page.get_by_role("button", name="发送", exact=True).click()
        self.page.get_by_role("button", name="重试发送").wait_for()
        self.assertEqual(len(create_requests), 1)

        self.page.get_by_role("button", name="重试发送").click()
        self.page.wait_for_url("**/chat/demo-project/discussion-*")
        self.assertEqual(len(create_requests), 1)

    def test_discussion_create_failure_keeps_draft_without_pending_card(self):
        self.page.goto(BASE + "/chat?project=demo-project")
        self.page.get_by_role(
            "button", name=re.compile("讨论服务器巡检计划")
        ).first.wait_for()
        rows = self.page.locator(
            'aside[aria-label="讨论列表"] button'
        )
        before = rows.count()
        collapsed = self.page.locator(
            'textarea[aria-label="发送消息，开始讨论…"]'
        )
        collapsed.focus()
        expanded = self.page.locator(
            'textarea[aria-label="发送消息，开始讨论…"]'
        )
        expanded.fill("创建失败也不能丢草稿")
        fixture = self.page.request.post(
            BASE + "/api/v1/__fixture/fail-next-discussion"
        )
        self.assertEqual(fixture.status, 200)
        self.page.get_by_role("button", name="发送", exact=True).click()
        self.page.get_by_text("模拟 Discussion 创建失败", exact=True).wait_for()
        self.assertEqual(expanded.input_value(), "创建失败也不能丢草稿")
        self.assertEqual(rows.count(), before)
        self.assertEqual(
            self.page.get_by_role("button", name="重试发送").count(), 0
        )

    def test_discussion_draft_survives_project_switch(self):
        self.page.goto(BASE + "/chat?project=demo-project")
        collapsed = self.page.locator(
            'textarea[aria-label="发送消息，开始讨论…"]'
        )
        collapsed.focus()
        self.page.locator(
            'textarea[aria-label="发送消息，开始讨论…"]'
        ).fill("切换项目后继续编辑这段草稿")
        # React useEffect 异步持久化草稿；在切项目之前等待真实保存完成，
        # 而不是依赖宿主机器恰好在点击之间有足够的空闲时间。
        self.page.wait_for_function(
            "() => JSON.parse(localStorage.getItem('cycledock.new-discussion.drafts.v2') || '{}')['demo-project']?.content === '切换项目后继续编辑这段草稿'"
        )

        self.switch_project("产品发布")
        self.page.wait_for_url("**/chat?project=demo-project-b")
        self.page.get_by_role(
            "heading", name="今天想推进什么？", exact=True
        ).wait_for()

        self.switch_project("NexusDock 运维")
        self.page.wait_for_url("**/chat?project=demo-project")
        restored = self.page.locator(
            'textarea[aria-label="发送消息，开始讨论…"]'
        )
        restored.wait_for()
        # URL 先于 ProjectContext 组件渲染更新，必须等待项目完成切换。
        expect(restored).to_have_value("切换项目后继续编辑这段草稿", timeout=10000)

    def test_welcome_message_creates_discussion_and_sends_first_turn(self):
        self.page.goto(BASE + "/chat")
        collapsed = self.page.locator(
            'textarea[aria-label="发送消息，开始讨论…"]'
        )
        collapsed.wait_for()
        collapsed.focus()
        expanded = self.page.locator(
            'textarea[aria-label="发送消息，开始讨论…"]'
        )
        expanded.fill("把服务器巡检交给 AI 负责")
        self.page.get_by_role("button", name="发送", exact=True).click()

        self.page.get_by_role("button", name="重试发送").wait_for()
        self.assertEqual(
            self.page.locator(
                'textarea[aria-label="发送消息，开始讨论…"]'
            ).input_value(),
            "把服务器巡检交给 AI 负责",
        )
        self.page.get_by_role("button", name="重试发送").click()
        self.page.wait_for_url("**/chat/demo-project/discussion-*")
        self.page.get_by_text("把服务器巡检交给 AI 负责").wait_for()

    def test_board_manual_todo_and_default_details(self):
        self.page.goto(BASE + "/board/demo-project")
        self.page.get_by_role("button", name="新建待办").click()
        dialog = self.page.get_by_role("dialog", name="新建待办")
        dialog.wait_for()
        dialog.get_by_role("textbox", name="待办标题").fill("手工填写待办")
        dialog.get_by_role("textbox", name="待办描述").fill(
            "这个待办不经过模型生成"
        )
        dialog.get_by_role("button", name="创建待办").click()

        self.page.wait_for_url("**/cards/demo-project/todo-*")
        self.page.get_by_text("手工填写待办", exact=True).first.wait_for()
        self.assertEqual(
            self.page.locator('aside[aria-label="任务详情"]').count(), 0
        )
        details = self.open_task_details()
        details.get_by_text("这个待办不经过模型生成").wait_for()

    def test_review_history_has_one_centered_jump_and_preserves_unread(self):
        page = self.page
        detail = page.request.get(BASE + "/api/v1/cards/todo-1").json()
        card = detail["card"]
        card.pop("current_attempt_status", None)
        card.update(todo_state="review", unread=True, last_read_message_sequence=1,
                    latest_message_sequence=11, pending_tool_approval_count=0)
        # 十条跨屏长消息，向上翻一段后未读起点仍在视口上方。
        detail.update(current_attempt=None, attempt_history=[], pending_turns=[],
                      has_more_before=False, timeline=[{
            "id": f"reply-{i}", "sequence": i + 1, "type": "message",
            "content": f"第 {i} 条回复：" + "核对历史记录后，继续确认每一项的处理结果。" * 9,
            "actor_kind": "cycle_agent", "actor_name": "Cycle Agent",
            "created_at": card["updated_at"],
        } for i in range(11)])
        page.route("**/api/v1/projects/demo-project/cards", lambda r: r.fulfill(json=[card]))
        page.route("**/api/v1/cards/todo-1", lambda r: r.fulfill(json=detail))
        page.route("**/api/v1/cards/todo-1/read", lambda r: r.fulfill(json={"last_read_message_sequence": 11}))
        page.route("**/api/v1/cards/todo-1/stream", lambda r: r.fulfill(
            content_type="text/event-stream", body=": connected\n\n"))
        log = page.get_by_role("log")
        down = page.get_by_test_id("latest-jump-fab")
        up = page.get_by_test_id("unread-jump-fab")
        for width, height in [(390, 844), (1280, 860)]:
            with self.subTest(width=width):
                page.set_viewport_size({"width": width, "height": height})
                page.goto(BASE + "/cards/demo-project/todo-1")
                bar = page.get_by_text("任务待验收", exact=True)
                expect(bar).to_be_visible()
                expect(up).to_have_accessible_name("查看未读 10 条消息")
                expect(down).to_have_count(0)
                log.evaluate("el => el.scrollTop -= 420")
                expect(down).to_be_visible()
                expect(up).to_have_count(0)
                expect(down).to_have_accessible_name("跳到最新")
                expect(down).to_have_text("")
                expect(down.locator(":scope > svg.lucide-arrow-down:only-child")).to_have_count(1)
                box, area = down.bounding_box(), log.bounding_box()
                self.assertAlmostEqual(box["x"] + box["width"] / 2,
                                       area["x"] + area["width"] / 2, delta=1)
                self.assertEqual(box["width"], box["height"])
                self.assertLess(box["y"] + box["height"], bar.bounding_box()["y"])
                down.press("Enter")
                expect(down).to_have_count(0)
                expect(up).to_have_text("查看未读 10 条消息")
                self.assertLessEqual(log.evaluate("el => el.scrollHeight - el.scrollTop - el.clientHeight"), 1)
                up.click()
                expect(log.locator('[data-event-id="reply-1"]')).to_be_in_viewport()
                expect(up).to_have_count(0)
                down.click()
                expect(down).to_have_count(0)
                expect(up).to_have_count(0)
                expect(log.locator('[data-event-id="reply-10"]')).to_be_in_viewport()

    def test_entering_work_card_clears_unread_before_list_refetch(self):
        original = self.page.request.get(BASE + "/api/v1/cards/todo-1").json()
        card = copy.deepcopy(original["card"])
        card.pop("current_attempt_status", None)
        card.pop("pending_tool_approval_count", None)
        card.update(unread=True, latest_message_sequence=10,
                    last_read_message_sequence=0)
        detail = copy.deepcopy(original)
        # 真实详情接口没有已读字段，不能让 fixture 掩盖触发条件错误。
        detail["card"] = {
            key: value for key, value in card.items()
            if key not in ("unread", "latest_message_sequence", "last_read_message_sequence")
        }
        detail["current_attempt"] = None
        detail["timeline"] = [{
            "id": "unread-reply", "sequence": 10, "type": "message",
            "actor_kind": "agent", "actor_name": "Agent", "content": "检查完成",
            "created_at": card["updated_at"],
        }]
        reads = []
        pending_lists = []

        def list_cards(route):
            if reads:
                # 暂不返回刷新结果，验证成功响应直接更新了缓存。
                pending_lists.append(route)
            else:
                route.fulfill(json=[card])

        def mark_read(route):
            reads.append(route.request.method)
            route.fulfill(json={"last_read_message_sequence": 10})

        self.page.route("**/api/v1/projects/demo-project/cards", list_cards)
        self.page.route("**/api/v1/cards/todo-1", lambda route: route.fulfill(json=detail))
        self.page.route("**/api/v1/cards/todo-1/read", mark_read)
        self.page.route("**/api/v1/cards/todo-1/stream", lambda route: route.fulfill(
            content_type="text/event-stream", body=": connected\n\n"
        ))
        self.page.goto(BASE + "/board/demo-project")
        expect(self.page.locator("main").get_by_label("有新回复")).to_have_count(1)
        expect(self.page.get_by_label("有新回复")).to_have_count(2)
        self.page.get_by_role("button", name=re.compile(card["title"])).first.click()
        self.page.wait_for_url("**/cards/demo-project/todo-1")
        self.page.get_by_text("检查完成", exact=True).wait_for()
        # 在刷新请求被阻塞时返回看板，蓝点也应已经消失。
        self.page.go_back()
        expect(self.page.get_by_role("button", name=re.compile(card["title"])).first).to_be_visible()
        expect(self.page.get_by_label("有新回复")).to_have_count(0)
        self.assertEqual(reads, ["POST"])
        self.assertTrue(pending_lists, "mark read must invalidate the card list")
        card.update(unread=False, last_read_message_sequence=10)
        for route in pending_lists:
            route.fulfill(json=[card])
        # 重新加载仍采用后端已读游标，不依赖页面内的临时隐藏。
        reads.clear()
        self.page.reload()
        expect(self.page.get_by_role("button", name=re.compile(card["title"])).first).to_be_visible()
        expect(self.page.get_by_label("有新回复")).to_have_count(0)

    def test_open_card_marks_new_visible_messages_read(self):
        detail = self.page.request.get(BASE + "/api/v1/cards/todo-1").json()
        detail["current_attempt"] = None
        detail["card"].pop("current_attempt_status", None)
        detail["timeline"] = []
        reads = []
        self.page.add_init_script("""
            window.EventSource = class extends EventTarget {
                constructor() { super(); window.cardTestStream = this; }
                close() {}
            };
        """)
        self.page.route("**/api/v1/cards/todo-1", lambda route: route.fulfill(json=detail))

        def mark_read(route):
            reads.append(route.request.method)
            route.fulfill(json={"last_read_message_sequence": len(detail["timeline"])})

        self.page.route("**/api/v1/cards/todo-1/read", mark_read)
        # 即使详情没有 unread、timeline 为空，首次进入也必须发送已读请求。
        with self.page.expect_response("**/api/v1/cards/todo-1/read"):
            self.page.goto(BASE + "/cards/demo-project/todo-1")
        self.card_details_button().wait_for()
        self.assertEqual(reads, ["POST"])
        with self.page.expect_request("**/api/v1/cards/todo-1/read"):
            detail["timeline"].append({
                "id": "new-visible-message", "sequence": 1, "type": "message",
                "actor_kind": "agent", "actor_name": "Agent", "content": "新增可见回复",
                "created_at": detail["card"]["updated_at"],
            })
            self.page.evaluate("window.cardTestStream.dispatchEvent(new Event('event.created'))")
        self.page.get_by_text("新增可见回复", exact=True).wait_for()
        self.assertEqual(reads, ["POST", "POST"])

    def test_existing_todo_stream_and_desktop_details(self):
        self.page.goto(BASE + "/board/demo-project")
        self.page.get_by_role(
            "button", name=re.compile("检查 RN 服务器异常日志")
        ).first.click()

        self.page.wait_for_url("**/cards/demo-project/todo-1")
        status_switch = self.page.get_by_role(
            "button", name="切换任务状态"
        )
        status_switch.wait_for()
        status_switch.click()
        self.assertTrue(
            self.page.get_by_role(
                "menuitem", name="已完成", exact=True
            ).is_disabled()
        )
        self.page.keyboard.press("Escape")
        self.card_details_button().wait_for()
        self.assertEqual(
            self.page.locator('aside[aria-label="任务详情"]').count(), 0
        )
        self.page.get_by_role("status", name="正在思考并生成回复").first.wait_for()
        self.page.get_by_text("分析错误日志", exact=True).wait_for()
        self.page.get_by_role("button", name="取消排队").wait_for()
        self.page.get_by_role("button", name="重试", exact=True).wait_for()
        self.page.get_by_text("系统触发 / 未关联历史").wait_for()
        self.page.locator("[id^=event-]").filter(has_text="状态变化").filter(has_text="待办").filter(has_text="进行中").wait_for()
        self.page.get_by_text(
            "已定位 Docker 容器的错误记录。"
        ).wait_for(timeout=8000)

    def test_composer_uses_one_stop_or_send_button(self):
        original = self.page.request.get(BASE + "/api/v1/cards/todo-1").json()
        state = {"stopped": False}
        comments = []
        def detail(route):
            payload = copy.deepcopy(original)
            if state["stopped"]:
                payload["current_attempt"] = None
            route.fulfill(json=payload)
        def stop(route):
            state["stopped"] = True
            route.fulfill(status=204)
        self.page.route("**/api/v1/cards/todo-1", detail)
        self.page.route("**/attempts/attempt-running/cancel", stop)
        self.page.on("request", lambda request: comments.append(request) if request.method == "POST" and request.url.endswith("/comments") else None)
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        composer = self.page.locator("main form")
        composer.get_by_role("button", name="中止", exact=True).wait_for()
        # 输入框包含模型选择、添加图片以及唯一的发送/中止主按钮，共 3 个按钮。
        self.assertEqual(composer.get_by_test_id("composer-image-button").count(), 1)
        self.assertEqual(composer.get_by_role("button").count(), 3)
        self.assertEqual(composer.get_by_role("button", name="发送", exact=True).count(), 0)
        text = composer.get_by_role("textbox")
        text.fill("后续要求")
        self.assertEqual(composer.get_by_role("button", name="中止", exact=True).count(), 0)
        self.assertTrue(composer.get_by_role("button", name="发送", exact=True).is_enabled())
        text.fill("")
        with self.page.expect_request(lambda request: request.url.endswith("/attempts/attempt-running/cancel")):
            composer.get_by_role("button", name="中止", exact=True).click()
        composer.get_by_role("button", name="发送", exact=True).wait_for()
        self.assertEqual(composer.get_by_role("button").count(), 3)
        self.assertEqual(composer.get_by_role("button", name="中止", exact=True).count(), 0)
        self.assertEqual(comments, [], "stop must not submit a message")
        self.assertTrue(composer.get_by_role("button", name="发送", exact=True).is_disabled())

    def test_running_bubble_follows_sent_assistant_messages(self):
        self.page.route("**/api/v1/cards/todo-1/stream", lambda route: route.fulfill(
            status=200, content_type="text/event-stream", body=": waiting\n\n"
        ))
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        running = self.page.locator('article[data-execution-id="attempt-running"]')
        running.wait_for()
        self.page.locator('[data-queued-turn="turn-queued"]').wait_for()
        reply = self.page.locator("#event-event-10")
        queue = self.page.get_by_role("region", name="待执行队列")
        reply_box = reply.bounding_box()
        running_box = running.bounding_box()
        queue_box = queue.bounding_box()
        self.assertLessEqual(reply_box["y"] + reply_box["height"], running_box["y"])
        self.assertLessEqual(running_box["y"] + running_box["height"], queue_box["y"])
        self.assertEqual(self.page.get_by_role("status", name="正在思考并生成回复").count(), 1)

    def mock_queue_transition(self):
        state = {"mode": "pending"}
        original = self.page.request.get(BASE + "/api/v1/cards/todo-1").json()

        def card_detail(route):
            detail = copy.deepcopy(original)
            if state["mode"] != "pending":
                detail["pending_turns"] = []
            if state["mode"] == "cancelled":
                detail["timeline"] = [event for event in detail["timeline"] if event["id"] != "event-7"]
            if state["mode"] == "claimed":
                detail["current_attempt"].update({
                    "id": "attempt-steered", "turn_id": "turn-queued",
                    "source_event_id": "event-7", "status": "running",
                })
            route.fulfill(json=detail)

        self.page.route("**/api/v1/cards/todo-1", card_detail)
        return state

    def test_queued_input_uses_compact_rows_and_steers_original_turn(self):
        state = self.mock_queue_transition()
        def steer(route):
            state["mode"] = "claimed"
            route.fulfill(status=204)
        self.page.route("**/turns/turn-queued/steer", steer)
        comments = []
        self.page.on("request", lambda request: comments.append(request) if request.method == "POST" and request.url.endswith("/comments") else None)
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        row = self.page.locator('[data-queued-turn="turn-queued"]')
        row.wait_for()
        timeline = self.page.get_by_role("log", name="统一消息时间线")
        self.assertEqual(timeline.get_by_text("顺便检查磁盘空间。", exact=True).count(), 0)
        self.assertEqual(self.page.locator("#event-event-7").count(), 0)
        self.assertEqual(row.locator("article").count(), 0)
        row_box = row.bounding_box()
        composer_box = self.page.locator("main form").bounding_box()
        self.assertLessEqual(row_box["y"] + row_box["height"], composer_box["y"] + 2)
        row.get_by_role("button", name="编辑内容").click()
        editor = self.page.get_by_role("dialog", name="编辑内容")
        self.assertEqual(editor.get_by_role("textbox", name="排队输入").input_value(), "顺便检查磁盘空间。")
        self.page.keyboard.press("Escape")
        with self.page.expect_request(lambda request: request.url.endswith("/turns/turn-queued/steer")):
            row.get_by_role("button", name="引导", exact=True).click()
        row.wait_for(state="detached")
        timeline.get_by_text("顺便检查磁盘空间。", exact=True).wait_for()
        self.assertEqual(self.page.locator("#event-event-7").count(), 1)
        self.assertEqual(comments, [], "steer must reuse the existing Turn")

    def test_queued_input_edit_saves_original_item_and_keeps_failed_draft(self):
        original = self.page.request.get(BASE + "/api/v1/cards/todo-1").json()
        state = {"content": "顺便检查磁盘空间。", "attempts": 0}
        def detail(route):
            payload = copy.deepcopy(original)
            payload["pending_turns"][0]["content"] = state["content"]
            for event in payload["timeline"]:
                if event["id"] == "event-7":
                    event["content"] = state["content"]
            route.fulfill(json=payload)
        def edit(route):
            self.assertEqual(route.request.method, "PATCH")
            state["attempts"] += 1
            if state["attempts"] == 1:
                route.fulfill(status=409, json={"error": {"message": "模拟保存失败"}})
            else:
                state["content"] = route.request.post_data_json["content"]
                route.fulfill(status=204)
        self.page.route("**/api/v1/cards/todo-1", detail)
        self.page.route("**/api/v1/cards/todo-1/turns/turn-queued", edit)
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        row = self.page.locator('[data-queued-turn="turn-queued"]')
        row.wait_for()
        row.get_by_role("button", name="编辑内容").click()
        editor = self.page.get_by_role("dialog", name="编辑内容")
        content = editor.get_by_role("textbox", name="排队输入")
        content.fill("   ")
        self.assertTrue(editor.get_by_role("button", name="保存", exact=True).is_disabled())
        content.fill("更新后的排队要求")
        editor.get_by_role("button", name="保存", exact=True).click()
        editor.get_by_role("alert").get_by_text("模拟保存失败", exact=True).wait_for()
        self.assertEqual(content.input_value(), "更新后的排队要求")
        editor.get_by_role("button", name="保存", exact=True).click()
        editor.wait_for(state="hidden")
        row.get_by_role("button", name="更新后的排队要求", exact=True).wait_for()
        self.assertEqual(self.page.locator("#event-event-7").count(), 0)
        self.page.reload()
        row.get_by_role("button", name="更新后的排队要求", exact=True).wait_for()
        row.get_by_role("button", name="编辑内容").click()
        editor.get_by_role("textbox", name="排队输入").fill("不保存的草稿")
        editor.get_by_role("button", name="取消", exact=True).click()
        row.get_by_role("button", name="更新后的排队要求", exact=True).wait_for()
        self.assertEqual(state["attempts"], 2)

    def test_mobile_queue_delete_preserves_failed_row_and_removes_cancelled_bubble(self):
        self.page.set_viewport_size({"width": 375, "height": 812})
        state = self.mock_queue_transition()
        def cancel(route):
            if state.get("failed"):
                state["mode"] = "cancelled"
                route.fulfill(status=204)
            else:
                state["failed"] = True
                route.fulfill(status=409, json={"error": {"message": "模拟取消失败"}})
        self.page.route("**/turns/turn-queued/cancel", cancel)
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        row = self.page.locator('[data-queued-turn="turn-queued"]')
        row.wait_for()
        self.assertLessEqual(self.page.evaluate("document.documentElement.scrollWidth"), 375)
        row.get_by_role("button", name="取消排队").click()
        self.page.get_by_text("模拟取消失败", exact=True).wait_for()
        row.get_by_role("button", name="取消排队").click()
        row.wait_for(state="detached")
        self.assertEqual(self.page.locator("#event-event-7").count(), 0)
        self.page.reload()
        self.card_details_button().wait_for()
        self.assertEqual(self.page.locator('[data-queued-turn="turn-queued"]').count(), 0)
        self.assertEqual(self.page.locator("#event-event-7").count(), 0)

    def test_todo_results_preserve_event_order_without_duplicate_body(self):
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        self.page.get_by_role("log", name="统一消息时间线").wait_for()

        # 会话按业务轮次顺序呈现 Human A -> Result A -> Human B 的一问一答交错，
        # 且最终 Markdown 正文只出现一次。
        turn_order = self.page.locator(
            "#event-event-9, #event-event-10, #event-event-3"
        ).evaluate_all("nodes => nodes.map(node => node.id)")
        self.assertEqual(
            turn_order,
            ["event-event-9", "event-event-10", "event-event-3"],
        )
        result = self.page.locator("#event-event-10")
        result.locator("strong").get_by_text(
            "上一轮日志检查完成", exact=True
        ).wait_for()
        self.assertEqual(
            self.page.get_by_text("上一轮日志检查完成", exact=True).count(), 1
        )

    def test_work_detail_sidebar_groups_and_info_alignment(self):
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        sidebar = self.page.locator('aside[aria-label="任务列表"]')
        sidebar.wait_for()

        working = sidebar.get_by_role("button", name=re.compile(r"^进行中"))
        todo = sidebar.get_by_role("button", name=re.compile(r"^待办"))
        review = sidebar.get_by_role("button", name=re.compile(r"^待验收"))
        done = sidebar.get_by_role("button", name=re.compile(r"^已完成"))
        self.assertEqual(sidebar.get_by_role("button", name=re.compile(r"^持续事项")).count(), 0)

        self.assertEqual(working.get_attribute("aria-expanded"), "true")
        self.assertEqual(todo.get_attribute("aria-expanded"), "false")
        self.assertEqual(review.get_attribute("aria-expanded"), "true")
        self.assertEqual(done.get_attribute("aria-expanded"), "false")

        active_task = sidebar.get_by_role(
            "button", name=re.compile("检查 RN 服务器异常日志")
        )
        self.assertEqual(active_task.get_attribute("aria-current"), "page")

        actions = self.page.locator('aside button[aria-label="快速切换卡片 (⌘K)"]:visible')
        actions_box = actions.bounding_box()
        self.assertIsNotNone(actions_box)
        self.assertLess(actions_box["x"], 64)
        todo.click()
        self.assertEqual(working.get_attribute("aria-expanded"), "true")
        self.assertEqual(todo.get_attribute("aria-expanded"), "true")

    def test_plans_own_ongoing_work_and_detail_navigation(self):
        self.page.goto(BASE + "/board/demo-project")
        self.page.locator('a[href="/plans/demo-project"]').first.wait_for()
        self.assertEqual(self.page.get_by_role("button", name=re.compile("每天检查服务器健康")).count(), 0)
        self.page.get_by_role("link", name="定时", exact=True).first.click()
        self.page.wait_for_url("**/plans/demo-project")
        self.page.get_by_role("button", name=re.compile("每天检查服务器健康")).click()
        self.page.wait_for_url("**/plans/demo-project/ongoing-1")
        sidebar = self.page.locator('aside[aria-label="定时任务列表"]')
        sidebar.wait_for()
        self.assertEqual(sidebar.get_by_role("button", name=re.compile("每天检查服务器健康")).get_attribute("aria-current"), "page")
        self.assertEqual(self.page.locator('aside[aria-label="任务列表"]').count(), 0)
        self.page.get_by_role("link", name="定时", exact=True).first.click()
        self.assertFalse(sidebar.is_visible())
        self.page.get_by_role("link", name="定时", exact=True).first.click()
        sidebar.wait_for()
        self.switch_project("产品发布")
        self.page.wait_for_url("**/plans/demo-project-b")
        self.page.get_by_text("这个项目还没有定时任务", exact=True).wait_for()

    def test_plans_include_unscheduled_work_and_filter_by_lifecycle(self):
        self.page.route("**/api/v1/projects/demo-project/schedules", lambda route: route.fulfill(json=[]))
        self.page.goto(BASE + "/plans/demo-project")
        self.page.get_by_text("未设置自动执行时间", exact=True).wait_for()
        self.page.get_by_role("button", name="已暂停", exact=True).click()
        self.page.get_by_text("这个筛选下没有定时任务", exact=True).wait_for()
        self.page.get_by_role("button", name="运行中", exact=True).click()
        self.page.get_by_role("button", name=re.compile("每天检查服务器健康")).wait_for()
        self.page.goto(BASE + "/cards/demo-project/ongoing-1")
        self.page.wait_for_url("**/plans/demo-project/ongoing-1")

    def test_activity_agents_filter_server_results_and_preserve_status(self):
        self.page.goto(BASE + "/activity/demo-project")
        agents = self.page.get_by_role("complementary", name="Agent 列表")
        agents.get_by_role("button", name="Cycle", exact=True).wait_for()
        agents.get_by_role("button", name="Claude Code", exact=True).wait_for()
        activity = self.page.get_by_role("region", name="活动列表")
        activity.get_by_text("Cycle 正在检查日志", exact=True).wait_for()
        with self.page.expect_request(lambda request:
            "/activity?" in request.url and "source_id=22222222" in request.url
        ):
            agents.get_by_role("button", name="Codex", exact=True).click()
        activity.get_by_text("Codex 已完成巡检", exact=True).wait_for()
        self.assertEqual(activity.get_by_text("Cycle 正在检查日志", exact=True).count(), 0)
        self.page.get_by_role("button", name="已完成", exact=True).click()
        self.assertIn("source_id=22222222", self.page.url)
        self.page.reload()
        activity.get_by_text("Codex 已完成巡检", exact=True).wait_for()
        self.assertEqual(agents.get_by_role("button", name="Codex", exact=True).get_attribute("aria-pressed"), "true")
        agents.get_by_role("button", name="Claude Code", exact=True).click()
        self.assertIn("view=completed", self.page.url)
        self.page.get_by_text("这个筛选下没有活动", exact=True).wait_for()
        agents.get_by_role("button", name="全部来源", exact=True).click()
        activity.get_by_text("Codex 已完成巡检", exact=True).wait_for()
        self.assertNotIn("source_id=", self.page.url)
        self.switch_project("产品发布")
        self.page.wait_for_url("**/activity/demo-project-b")
        self.page.get_by_text("这个项目还没有活动", exact=True).wait_for()

    def test_mobile_activity_agent_filter_and_plan_navigation(self):
        self.page.set_viewport_size({"width": 375, "height": 812})
        self.page.goto(BASE + "/activity/demo-project")
        agents = self.page.get_by_role("complementary", name="Agent 列表")
        agents.get_by_role("button", name="Codex", exact=True).click()
        activity = self.page.get_by_role("region", name="活动列表")
        activity.get_by_text("Codex 已完成巡检", exact=True).wait_for()
        self.assertLessEqual(self.page.evaluate("document.documentElement.scrollWidth"), 375)
        activity.get_by_role("button", name=re.compile("每天检查服务器健康")).click()
        self.page.wait_for_url("**/plans/demo-project/ongoing-1")
        self.page.get_by_role("button", name="打开定时列表").click()
        self.page.get_by_role("dialog", name="定时列表").wait_for()

    def test_project_switch_keeps_work_and_chat_scopes_isolated(self):
        self.page.goto(BASE + "/board/demo-project")
        self.switch_project("产品发布")
        self.page.wait_for_url("**/board/demo-project-b")
        self.page.get_by_role(
            "button", name=re.compile("准备发布清单")
        ).first.wait_for()
        self.assertEqual(
            self.page.get_by_role(
                "button", name=re.compile("检查 RN 服务器异常日志")
            ).count(),
            0,
        )

        self.page.goto(BASE + "/chat?project=demo-project")
        self.switch_project("产品发布")
        self.page.wait_for_url("**/chat?project=demo-project-b")
        self.page.get_by_role(
            "button", name=re.compile("讨论版本发布")
        ).first.wait_for()
        self.assertEqual(
            self.page.get_by_role(
                "button", name=re.compile("讨论服务器巡检计划")
            ).count(),
            0,
        )

    def test_discussion_edit_failure_keeps_unsaved_input(self):
        self.page.goto(BASE + "/chat/demo-project/discussion-1")
        menu = self.open_discussion_menu()
        menu.get_by_role("menuitem", name="编辑信息").click()
        editor = self.page.get_by_role("dialog", name="编辑讨论信息")
        editor.wait_for()
        title = editor.get_by_placeholder("讨论标题")
        title.fill("保存失败仍保留")

        def fail_card_patch(route):
            if route.request.method == "PATCH":
                route.fulfill(
                    status=500,
                    content_type="application/json",
                    body='{"error":{"code":"fixture_save_failure","message":"模拟保存失败"}}',
                )
            else:
                route.continue_()

        self.page.route("**/api/v1/cards/discussion-1", fail_card_patch)
        editor.get_by_role("button", name="保存", exact=True).click()
        self.page.get_by_text("模拟保存失败", exact=True).wait_for()
        self.assertEqual(title.input_value(), "保存失败仍保留")
        self.assertEqual(editor.get_by_placeholder("讨论标题").count(), 1)
        self.page.unroute("**/api/v1/cards/discussion-1", fail_card_patch)

    def test_ongoing_health_schedule_and_source_are_preserved(self):
        self.page.goto(BASE + "/plans/demo-project")
        self.page.get_by_role(
            "button", name=re.compile("每天检查服务器健康")
        ).first.click()
        self.page.wait_for_url("**/plans/demo-project/ongoing-1")
        details = self.open_task_details()
        details.locator('[data-health-status="healthy"]').wait_for()
        details.get_by_text("正常", exact=True).wait_for()
        details.get_by_text("每天 09:00", exact=True).wait_for()
        details.get_by_text("讨论服务器巡检计划", exact=True).wait_for()
        details.get_by_role("button", name="新增日程").click()
        details.get_by_text("新增日程", exact=True).last.wait_for()
        details.get_by_role("button", name="取消").last.click()

    def test_schedule_validation_and_frequency_switch(self):
        self.page.goto(BASE + "/cards/demo-project/ongoing-1")
        details = self.open_task_details()
        details.get_by_role("button", name="新增日程").click()
        details.get_by_label("IANA 时区").fill("Not/AZone")
        details.get_by_role("button", name="保存", exact=True).click()
        details.get_by_role("alert").filter(has_text="IANA 时区").wait_for()
        details.get_by_label("IANA 时区").fill("Asia/Shanghai")
        details.get_by_label("频率", exact=True).select_option("monthly")
        details.get_by_label("日期（1–28）").fill("29")
        details.get_by_role("button", name="保存", exact=True).click()
        details.get_by_role("alert").filter(has_text="日期应为 1–28").wait_for()
        details.get_by_label("频率", exact=True).select_option("daily")
        with self.page.expect_request(lambda request: request.method == "POST" and request.url.endswith("/schedules")) as sent:
            details.get_by_role("button", name="保存", exact=True).click()
        self.assertNotIn("day_of_month", sent.value.post_data_json)
        self.assertNotIn("day_of_week", sent.value.post_data_json)
        # 新增日程提交后详情面板会再拉一次项目日程，列表刷新比表单关闭晚一步：
        # 先轮询等新增行真正出现，再取删除前的基准，否则会读到刷新过程中的旧行数。
        schedule_rows = details.locator('[data-testid="schedule-row"]')
        expect(schedule_rows).to_have_count(2)
        # 单条日程只保留编辑和删除：行内不再有暂停/启用
        expect(details.get_by_role("button", name="暂停", exact=True)).to_have_count(0)
        expect(details.get_by_role("button", name="启用", exact=True)).to_have_count(0)
        rows_before = schedule_rows.count()
        # 删除先弹确认框，取消后不发请求也不能少行：同样轮询等行数落回基准
        details.get_by_role("button", name="删除日程").first.click()
        confirm = self.page.get_by_role("alertdialog")
        confirm.wait_for()
        confirm.get_by_role("button", name="取消").click()
        confirm.wait_for(state="hidden")
        expect(schedule_rows).to_have_count(rows_before)
        details.get_by_role("button", name="删除日程").first.click()
        confirm = self.page.get_by_role("alertdialog")
        confirm.wait_for()
        with self.page.expect_request(lambda request: request.method == "DELETE" and "/schedules/" in request.url):
            confirm.get_by_role("button", name="确认删除").click()
        self.page.get_by_text("日程已移除，历史执行记录保留在时间线中").wait_for()
        # 确认删除后只剩未删除的那一行，避免列表还没刷新就结束用例。
        expect(schedule_rows).to_have_count(rows_before - 1)

    def test_mcp_validation_token_retention_and_delete_cancel(self):
        self.page.goto(BASE + "/settings/mcp")
        self.page.get_by_text("守卫已开启").wait_for()
        self.page.get_by_role("button", name=re.compile("示例 MCP")).click()
        form = self.page.get_by_role("dialog", name="编辑 MCP 服务")
        # MCP 表单仅保留布尔开关，不再展示独立的模式/小模型/超时/自定义规则输入
        self.assertEqual(form.get_by_label("守卫评估模式").count(), 0)
        guard_switch = form.get_by_role("switch", name="启用工具安全守卫")
        expect(guard_switch).to_be_checked()
        guard_switch.click()
        expect(guard_switch).not_to_be_checked()
        form.get_by_label("请求超时（毫秒）").fill("999")
        form.get_by_role("button", name="测试", exact=True).click()
        form.get_by_role("alert").filter(has_text="1000").wait_for()
        form.get_by_label("请求超时（毫秒）").fill("30000")
        form.get_by_label("Bearer Token（可选）").fill("fixture-token")
        with self.page.expect_request(lambda request: request.method == "PUT" and "/mcp-connections/" in request.url) as save_req:
            form.get_by_role("button", name="保存连接").click()
        self.assertFalse(save_req.value.post_data_json["tool_guard_enabled"])
        self.assertNotIn("tool_guard_mode", save_req.value.post_data_json)
        form.wait_for(state="hidden")
        self.assertEqual(self.page.get_by_text("守卫已开启").count(), 0)
        self.page.get_by_role("button", name=re.compile("示例 MCP")).click()
        form.get_by_role("switch", name="启用工具安全守卫").click()
        with self.page.expect_request(lambda request: request.method == "PUT" and "/mcp-connections/" in request.url) as reenable_req:
            form.get_by_role("button", name="保存连接").click()
        self.assertTrue(reenable_req.value.post_data_json["tool_guard_enabled"])
        form.wait_for(state="hidden")
        self.page.get_by_text("守卫已开启").wait_for()
        self.page.get_by_role("button", name=re.compile("示例 MCP")).click()
        self.assertEqual(form.get_by_label("Bearer Token（可选）").input_value(), "")
        form.get_by_label("清除已保存的 Token（改为匿名连接）").check()
        form.get_by_label("Bearer Token（可选）").fill("replacement")
        self.assertFalse(form.get_by_label("清除已保存的 Token（改为匿名连接）").is_checked())
        form.get_by_label("清除已保存的 Token（改为匿名连接）").check()
        self.assertEqual(form.get_by_label("Bearer Token（可选）").input_value(), "")
        with self.page.expect_request(lambda request: request.url.endswith("/agent/mcp-test")) as sent:
            form.get_by_role("button", name="测试", exact=True).click()
        self.assertTrue(sent.value.post_data_json["clear_bearer_token"])
        self.assertNotIn("enabled", sent.value.post_data_json)
        form.get_by_role("button", name="删除", exact=True).click()
        confirmation = self.page.get_by_role("alertdialog", name="删除 MCP 服务")
        confirmation.get_by_role("button", name="取消").click()
        form.wait_for()

    def test_shell_uses_logo_without_account_drawer(self):
        self.page.goto(BASE + "/board/demo-project")
        self.page.get_by_role("heading", name="任务", exact=True).wait_for()
        self.assertEqual(
            self.page.get_by_role("button", name="账户与工作空间").count(), 0
        )
        logo = self.page.get_by_role("button", name="CycleDock").locator("img")
        logo.wait_for()
        self.assertTrue(logo.get_attribute("src").endswith("cycledock-logo.png"))
        self.page.get_by_role("link", name="设置").click()
        self.page.get_by_role("heading", name="设置", exact=True).wait_for()
        self.page.get_by_role("link", name="常规", exact=True).wait_for()

    def test_mobile_discussion_drawer_and_actions_modal(self):
        self.page.set_viewport_size({"width": 375, "height": 812})
        self.page.goto(BASE + "/chat")
        self.page.get_by_role("heading", name="今天想推进什么？").wait_for()
        self.page.get_by_role("button", name="打开讨论列表").click()
        discussion_dialog = self.page.get_by_role("dialog", name="讨论列表")
        discussion_dialog.wait_for()
        self.assertEqual(
            discussion_dialog.locator('nav[aria-label="工作区导航"]:visible').count(), 1
        )
        discussion_dialog.get_by_role(
            "button", name=re.compile("讨论服务器巡检计划")
        ).click()

        self.page.wait_for_url("**/chat/demo-project/discussion-1")
        self.page.locator(
            'header nav[aria-label="主导航"]'
        ).wait_for(state="detached")
        self.assertEqual(
            self.page.locator('nav[aria-label="主导航"]:visible').count(), 0
        )
        self.page.get_by_role("button", name="打开讨论列表").wait_for()
        menu = self.open_discussion_menu()
        menu.get_by_role("button", name="编辑信息").click()
        self.page.get_by_role("dialog", name="编辑讨论信息").wait_for()
        self.assertLessEqual(
            self.page.evaluate("document.documentElement.scrollWidth"), 390
        )

    def test_mobile_work_drawer_tracks_active_group(self):
        self.page.set_viewport_size({"width": 375, "height": 812})
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        self.assertEqual(
            self.page.locator('aside[aria-label="任务列表"]:visible').count(), 0
        )
        self.page.get_by_role("button", name="打开任务列表").click()
        drawer = self.page.get_by_role("dialog", name="任务列表")
        drawer.wait_for()
        work_sidebar = drawer.locator('aside[aria-label="任务列表"]')
        self.assertEqual(
            work_sidebar.get_by_role(
                "button", name=re.compile(r"^进行中")
            ).get_attribute("aria-expanded"),
            "true",
        )
        work_sidebar.get_by_role(
            "button", name=re.compile("检查 RN 服务器异常日志")
        ).wait_for()
        self.assertLessEqual(
            self.page.evaluate("document.documentElement.scrollWidth"), 390
        )

    def test_mobile_chat_composer_and_actions_unobstructed(self):
        self.page.set_viewport_size({"width": 390, "height": 844})
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        stop_btn = self.page.locator('form button[aria-label="中止"]')
        stop_btn.wait_for()
        main_chat_btn = self.page.locator('button[aria-label="打开主聊天"]')
        main_chat_btn.wait_for()
        self.assertTrue(main_chat_btn.is_visible())
        hit_stop = self.page.evaluate(
            """() => {
                const ta = document.querySelector('textarea[aria-label="发送消息，继续推进任务…"]');
                const btn = document.querySelector('form button[aria-label="中止"]');
                const fab = document.querySelector('button[aria-label="打开主聊天"]');
                const form = ta.closest('form');
                const tRect = ta.getBoundingClientRect();
                const bRect = btn.getBoundingClientRect();
                const fRect = fab.getBoundingClientRect();
                const hitTa = document.elementFromPoint(tRect.left + tRect.width / 2, tRect.top + tRect.height / 2);
                const hitBtn = document.elementFromPoint(bRect.left + bRect.width / 2, bRect.top + bRect.height / 2);
                const hitFab = document.elementFromPoint(fRect.left + fRect.width / 2, fRect.top + fRect.height / 2);
                return Boolean(hitTa && form.contains(hitTa))
                    && Boolean(hitBtn && (hitBtn === btn || btn.contains(hitBtn)))
                    && Boolean(hitFab && (hitFab === fab || fab.contains(hitFab)));
            }"""
        )
        self.assertTrue(hit_stop)

        self.page.goto(BASE + "/chat/demo-project/discussion-1")
        self.page.locator('textarea[aria-label="发送消息，继续推进任务…"]').wait_for()
        for idx in range(1, 5):
            resp = self.page.request.post(
                BASE + "/api/v1/cards/discussion-1/comments",
                data={
                    "content": f"移动端滚动遮挡回归 #{idx}\n```ts\nconst n = {idx};\n```\n尾部文本 #{idx}"
                },
            )
            self.assertTrue(resp.ok)
        self.page.reload()
        self.page.get_by_text("尾部文本 #4").wait_for()
        textarea = self.page.locator('textarea[aria-label="发送消息，继续推进任务…"]')
        textarea.fill("第一行\n第二行\n第三行\n第四行\n第五行")
        self.page.wait_for_timeout(120)
        layout_ok = self.page.evaluate(
            """() => {
                const log = document.querySelector('[role="log"]');
                log.scrollTop = log.scrollHeight;
                const form = document.querySelector('textarea[aria-label="发送消息，继续推进任务…"]').closest('form');
                const sendBtn = form.querySelector('button[aria-label="发送"]');
                const bubbles = Array.from(document.querySelectorAll('[id^="event-"]'));
                const lastBubble = bubbles[bubbles.length - 1];
                const fRect = form.getBoundingClientRect();
                const lbRect = lastBubble.getBoundingClientRect();
                const sRect = sendBtn.getBoundingClientRect();
                const hitSend = document.elementFromPoint(sRect.left + sRect.width / 2, sRect.top + sRect.height / 2);
                const bottomClear = lbRect.bottom <= fRect.top;

                log.scrollTop = Math.max(0, log.scrollHeight - log.clientHeight - 70);
                const hitSendMid = document.elementFromPoint(sRect.left + sRect.width / 2, sRect.top + sRect.height / 2);
                return bottomClear
                    && Boolean(hitSend && (hitSend === sendBtn || sendBtn.contains(hitSend)))
                    && Boolean(hitSendMid && (hitSendMid === sendBtn || sendBtn.contains(hitSendMid)));
            }"""
        )
        self.assertTrue(layout_ok)

    def test_model_routes_can_add_reorder_and_save(self):
        # 测试环境的 mock-server 同进程持久化 settings，重复执行也必须从固定基线开始。
        current = self.page.request.get(BASE + "/api/v1/agent/settings").json()
        current["routes"] = [{
            "id": "00000000-0000-4000-8000-000000000101",
            "enabled": True,
            "provider_type": "openai_compatible",
            "credential_id": "",
            "provider_base_url": "https://api.example.com/v1",
            "model": "example-model",
            "api_key_env": "CYCLEDOCK_MODEL_API_KEY",
        }]
        reset = self.page.request.put(BASE + "/api/v1/agent/settings", data=current)
        self.assertTrue(reset.ok, "reset fixture model routes")
        self.page.goto(BASE + "/settings/models")
        self.page.get_by_role("heading", name="模型账号与服务").wait_for()
        self.page.get_by_text("模型路由", exact=True).wait_for()
        handles = self.page.get_by_role("button", name="拖拽调整优先级")
        self.assertEqual(handles.count(), 1)

        # 目前通过现有服务商打开弹窗添加 Route，通过 dnd-kit 键盘传感器调整优先级。
        self.page.get_by_role(
            "button", name="查看可用模型"
        ).first.click()
        dialog = self.page.get_by_role("dialog", name="配置服务商接口")
        dialog.wait_for()
        dialog.get_by_role("button", name="手动添加模型 Route").click()
        dialog.get_by_role("button", name="完成", exact=True).click()
        dialog.wait_for(state="hidden")
        self.assertEqual(handles.count(), 2)
        handles.nth(1).focus()
        self.page.keyboard.press("Space")
        self.page.wait_for_timeout(200)
        self.page.keyboard.press("ArrowUp")
        self.page.wait_for_timeout(300)
        self.page.keyboard.press("Space")

        with self.page.expect_request(
            lambda request: request.url.endswith("/api/v1/agent/settings")
            and request.method == "PUT"
        ) as request_info:
            self.page.get_by_role("button", name="保存模型路由").click()
        payload = request_info.value.post_data_json
        self.assertEqual(len(payload["routes"]), 2)
        self.assertEqual(payload["routes"][0]["model"], "")
        self.assertEqual(payload["routes"][1]["model"], "example-model")
        self.assertTrue(payload["routes"][0].get("api_credential_id"))
        self.assertEqual(
            payload["routes"][0]["api_credential_id"],
            payload["routes"][1]["api_credential_id"],
        )

    def test_custom_api_credential_create_rotate_and_share_across_routes(self):
        self.page.goto(BASE + "/settings/models")
        self.page.get_by_role("heading", name="模型账号与服务").wait_for()

        self.page.get_by_role("button", name="添加 API").click()
        dialog = self.page.get_by_role("dialog", name="配置服务商接口")
        dialog.wait_for()
        dialog.get_by_placeholder("如 CPA 主力网关 / DeepSeek 生产").fill("CPA 主力网关")
        dialog.get_by_placeholder("Base URL，如 https://api.deepseek.com/v1").fill(
            "https://cpa.example.com/v1/"
        )
        dialog.locator('input[type="password"]').fill("sk-cpa-initial")

        with self.page.expect_request(
            lambda request: request.url.endswith("/api/v1/agent/api-credentials")
            and request.method == "POST"
        ) as create_req:
            dialog.get_by_role("button", name="查看可用模型").click()
            dialog.get_by_role("button", name="Example Model", exact=False).first.click()
        created_payload = create_req.value.post_data_json
        self.assertEqual(created_payload["name"], "CPA 主力网关")
        self.assertEqual(created_payload["base_url"], "https://cpa.example.com/v1")
        self.assertEqual(created_payload["api_key"], "sk-cpa-initial")

        # 继续在同一凭据下添加第二个模型：不应再次创建重复凭据，而应共享同一 api_credential_id
        dialog.get_by_role("button", name="Example Model Pro").click()
        dialog.get_by_role("button", name="完成", exact=True).click()
        dialog.wait_for(state="hidden")

        with self.page.expect_request(
            lambda request: request.url.endswith("/api/v1/agent/settings")
            and request.method == "PUT"
        ) as save_req:
            self.page.get_by_role("button", name="保存模型路由").click()
        saved_routes = [
            r
            for r in save_req.value.post_data_json["routes"]
            if r.get("provider_base_url") == "https://cpa.example.com/v1"
        ]
        self.assertEqual(len(saved_routes), 2)
        self.assertEqual(
            saved_routes[0]["api_credential_id"],
            saved_routes[1]["api_credential_id"],
        )

        # 重新打开该服务商凭据原地轮换 API Key
        cpa_row = self.page.locator("div").filter(has_text="CPA 主力网关").first
        self.assertTrue(cpa_row.is_visible())
        self.page.get_by_role("button", name="查看可用模型").last.click()
        dialog.wait_for()
        dialog.locator('input[type="password"]').fill("sk-cpa-rotated")
        with self.page.expect_request(
            lambda request: "/api/v1/agent/api-credentials/" in request.url
            and request.method == "PUT"
        ) as rotate_req:
            dialog.get_by_role("button", name="保存凭据").click()
        self.assertEqual(rotate_req.value.post_data_json["api_key"], "sk-cpa-rotated")
        dialog.get_by_role("button", name="完成", exact=True).click()
        dialog.wait_for(state="hidden")

    def test_builtin_agent_toggle_updates_settings_and_composer(self):
        reset = self.page.request.put(
            BASE + "/api/v1/agent/builtin-agent", data={"enabled": True}
        )
        self.assertTrue(reset.ok, "reset builtin agent enabled")
        try:
            self.page.goto(BASE + "/settings/models")
            self.page.get_by_role("heading", name="内置 Cycle Agent").wait_for()
            toggle = self.page.get_by_role("switch", name="启动内置 Cycle Agent")
            self.assertEqual(toggle.get_attribute("aria-checked"), "true")

            with self.page.expect_request(
                lambda request: request.url.endswith("/api/v1/agent/builtin-agent")
                and request.method == "PUT"
            ) as off_req:
                toggle.click()
            self.assertEqual(off_req.value.post_data_json, {"enabled": False})
            self.page.get_by_text("已关闭", exact=True).wait_for()
            self.assertEqual(toggle.get_attribute("aria-checked"), "false")

            # 关闭内置 Cycle Agent 后，对话页展示非阻塞提示且仍可正常输入发送。
            self.page.goto(BASE + "/chat/demo-project/discussion-1")
            self.page.get_by_text(
                "内置 Cycle Agent 已关闭，新消息将保留在待处理队列，等待外部 MCP 客户端认领。"
            ).wait_for()
            composer = self.page.locator("textarea").first
            composer.fill("外部客户端待认领测试")
            send_btn = self.page.get_by_role("button", name="发送")
            self.assertFalse(send_btn.is_disabled())

            # 重新开启开关并确认恢复。
            self.page.goto(BASE + "/settings/models")
            toggle = self.page.get_by_role("switch", name="启动内置 Cycle Agent")
            with self.page.expect_request(
                lambda request: request.url.endswith("/api/v1/agent/builtin-agent")
                and request.method == "PUT"
            ) as on_req:
                toggle.click()
            self.assertEqual(on_req.value.post_data_json, {"enabled": True})
            self.page.get_by_text("已开启", exact=True).wait_for()
            self.assertEqual(toggle.get_attribute("aria-checked"), "true")
        finally:
            self.page.request.put(
                BASE + "/api/v1/agent/builtin-agent", data={"enabled": True}
            )

    def test_settings_and_persistent_language_theme(self):
        self.page.goto(BASE + "/settings/general")
        self.page.get_by_role("combobox", name="界面语言").select_option("en")
        self.page.get_by_role("heading", name="Settings", exact=True).wait_for()
        self.page.get_by_role("combobox", name="Appearance").select_option(
            "dark"
        )
        self.assertEqual(
            self.page.evaluate("document.documentElement.dataset.theme"),
            "dark",
        )
        surface = self.page.locator(".bg-canvas").first.evaluate(
            "(element) => getComputedStyle(element).backgroundColor"
        )
        self.assertNotEqual(surface, "rgb(248, 250, 252)")
        self.page.reload()
        self.page.get_by_role("heading", name="Settings", exact=True).wait_for()
        self.assertEqual(
            self.page.get_by_role(
                "combobox", name="Appearance"
            ).input_value(),
            "dark",
        )
        self.assertEqual(
            self.page.get_by_role("combobox", name="Language").input_value(),
            "en",
        )
        self.assertEqual(
            self.page.evaluate("document.documentElement.lang"), "en"
        )
        self.page.get_by_role("link", name="Chat", exact=True).click()
        self.page.get_by_role(
            "heading", name="What would you like to move forward today?"
        ).wait_for()
        self.page.locator(
            'button[aria-label="New discussion"]'
        ).first.wait_for()
        self.assertEqual(
            self.page.evaluate("document.documentElement.dataset.theme"),
            "dark",
        )

    def test_mobile_chat_bubble_width_input_font_and_clean_top_surface(self):
        self.page.set_viewport_size({"width": 375, "height": 812})
        self.page.goto(BASE + "/board/demo-project")
        self.page.locator("header").first.wait_for()

        self.page.goto(BASE + "/chat/demo-project/discussion-1")
        self.page.get_by_text("建议监控 CPU、内存和容器健康").wait_for()
        metrics = self.page.evaluate(
            """() => {
                const textarea = document.querySelector('textarea');
                const bubble = document.querySelector('#event-event-2');
                const msg = bubble ? bubble.querySelector('.prose-chat')?.closest('div') : null;
                const topBar = document.querySelector('[data-mobile-top-surface]');
                return {
                    scrollWidth: document.documentElement.scrollWidth,
                    textareaFontSize: textarea ? parseFloat(window.getComputedStyle(textarea).fontSize) : 0,
                    bubbleMaxWidth: bubble ? window.getComputedStyle(bubble).maxWidth : '',
                    msgWidth: msg ? msg.getBoundingClientRect().width : 0,
                    topVisible: Boolean(topBar && topBar.getBoundingClientRect().height >= 56),
                };
            }"""
        )
        self.assertLessEqual(metrics["scrollWidth"], 375)
        self.assertGreaterEqual(metrics["textareaFontSize"], 16)
        self.assertEqual(metrics["bubbleMaxWidth"], "92%")
        self.assertGreater(metrics["msgWidth"], 240)
        self.assertTrue(metrics["topVisible"])
    def test_mobile_topbar_buttons_aligned_and_simplified(self):
        self.page.set_viewport_size({"width": 375, "height": 812})
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        self.page.get_by_role("button", name="打开任务列表").wait_for()

        # 手机端卡片页顶部不展示页面导航、项目切换和设备在线列表按钮
        self.assertEqual(
            self.page.locator('button[aria-label="切换页面"]:visible').count(), 0
        )
        self.assertEqual(
            self.page.locator('button[aria-label="选择项目"]:visible').count(), 0
        )
        self.assertEqual(
            self.page.locator('button[aria-label="设备在线列表"]:visible').count(), 0
        )

        # 顶部保留当前的新建会话入口，不恢复旧的更多操作按钮。
        self.assertEqual(
            self.page.locator('[data-mobile-top-surface] button[aria-label="更多操作"]').count(), 0
        )
        # 左右两侧保留的顶部按钮高度必须一致（32px）且处于同一条水平中心线上
        labels = ["打开任务列表", "任务详情", "快速切换卡片 (⌘K)"]
        boxes = {}
        for label in labels:
            btn = self.page.locator(
                f'main section > div button[aria-label="{label}"]:visible'
            )
            self.assertEqual(btn.count(), 1, f"expected visible top button: {label}")
            boxes[label] = btn.bounding_box()

        first = boxes[labels[0]]
        first_center = first["y"] + first["height"] / 2
        for label, box in boxes.items():
            self.assertAlmostEqual(
                box["height"], 32, delta=0.5, msg=f"{label} height={box['height']}"
            )
            self.assertAlmostEqual(
                box["y"] + box["height"] / 2,
                first_center,
                delta=0.5,
                msg=f"{label} vertical center misaligned: {box}",
            )

        # 验证手机端上下滑动聊天列表时，顶部按钮不随列表滚动消失，且列表首条气泡不被顶部栏背景遮挡
        self.page.goto(BASE + "/chat/demo-project/discussion-1")
        self.page.get_by_text("建议监控 CPU、内存和容器健康").wait_for()
        for idx in range(1, 7):
            resp = self.page.request.post(
                BASE + "/api/v1/cards/discussion-1/comments",
                data={"content": f"移动端顶部固定与防遮挡回归消息 #{idx}"},
            )
            self.assertTrue(resp.ok)
        self.page.reload()
        self.page.get_by_text("移动端顶部固定与防遮挡回归消息 #6").wait_for()

        scroll_check = self.page.evaluate(
            """() => {
                const log = document.querySelector('[role="log"]');
                const topBar = document.querySelector('[data-mobile-top-surface]');
                const topButtons = [
                    '打开讨论列表',
                    '任务详情',
                    '快速切换卡片 (⌘K)',
                ].map((label) =>
                    document.querySelector(`[data-mobile-top-surface] button[aria-label="${label}"]`)
                );
                if (!log || !topBar || topButtons.some((b) => !b)) {
                    return { ok: false, reason: 'missing elements' };
                }

                log.scrollTop = 0;
                const topBarRectAtTop = topBar.getBoundingClientRect();
                const logRectAtTop = log.getBoundingClientRect();
                const firstBubble = document.querySelector('[id^="event-"]');
                const firstBubbleRect = firstBubble ? firstBubble.getBoundingClientRect() : null;
                const initialBtnRects = topButtons.map((b) => b.getBoundingClientRect());

                log.scrollTop = Math.max(120, Math.floor(log.scrollHeight / 2));
                window.scrollTo(0, 200);
                const midBtnRects = topButtons.map((b) => b.getBoundingClientRect());
                const midBtnHits = topButtons.map((b, i) => {
                    const r = midBtnRects[i];
                    const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
                    return Boolean(hit && (hit === b || b.contains(hit)));
                });

                log.scrollTop = log.scrollHeight;
                const bottomBtnRects = topButtons.map((b) => b.getBoundingClientRect());

                const buttonsFixed = initialBtnRects.every((initRect, i) =>
                    Math.abs(initRect.top - midBtnRects[i].top) < 0.5 &&
                    Math.abs(initRect.top - bottomBtnRects[i].top) < 0.5 &&
                    initRect.top >= 0 &&
                    initRect.bottom <= 56.5
                );
                const firstBubbleUnobscured = Boolean(
                    firstBubbleRect && initialBtnRects.every((r) => firstBubbleRect.top >= r.bottom - 0.5)
                );

                return {
                    ok: buttonsFixed && firstBubbleUnobscured && midBtnHits.every(Boolean),
                    buttonsFixed,
                    firstBubbleUnobscured,
                    midBtnHits,
                    topBarBottom: topBarRectAtTop.bottom,
                    logTop: logRectAtTop.top,
                    firstBubbleTop: firstBubbleRect ? firstBubbleRect.top : null,
                };
            }"""
        )
        self.assertTrue(
            scroll_check["ok"],
            f"mobile topbar scroll/occlusion check failed: {scroll_check}",
        )
    def test_agent_settings_hide_runtime_controls(self):
        self.page.goto(BASE + "/settings/models")
        # 全局指令只剩顶部一处入口，它现在和同页其他区块一样是分区标题，按标题等页面就绪。
        self.page.get_by_role("heading", name="全局指令", exact=True).wait_for()
        for removed in ("启用 Cycle Agent", "请求超时（毫秒）", "最大工具轮次", "Workspace Agent Instructions", "设定工作区内 Agent 的通用行为准则"):
            self.assertEqual(
                self.page.get_by_text(removed, exact=True).count(),
                0,
                f"runtime-only or removed text is still visible: {removed}",
            )

    def test_ios_pwa_push_subscription_and_background_idle(self):
        ios_ua = (
            "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) "
            "AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1"
        )
        # 1. iPhone Safari 普通标签页（非主屏幕 standalone）：禁用开关并提示添加到主屏幕，且不弹通知卡片。
        safari_ctx = self.browser.new_context(user_agent=ios_ua)
        try:
            safari_page = safari_ctx.new_page()
            safari_page.add_init_script(
                """
                Object.defineProperty(navigator, "standalone", { value: false, configurable: true });
                window.Notification = Object.assign(function Notification() {}, {
                  permission: "default",
                  requestPermission: async () => "granted",
                });
                """
            )
            safari_page.goto(BASE + "/settings/general")
            safari_page.get_by_text(
                "iPhone 和 iPad 需要先通过分享菜单把 CycleDock 添加到主屏幕"
            ).wait_for()
            self.assertTrue(
                safari_page.get_by_role("switch", name="浏览器通知").is_disabled()
            )
            self.assertEqual(
                safari_page.locator('aside[aria-label="浏览器通知"]').count(), 0
            )
        finally:
            safari_ctx.close()

        # 2. iPhone 主屏幕 PWA standalone：预热后点击一次完成 Apple Web Push 订阅，切后台立刻发 /inactive。
        pwa_ctx = self.browser.new_context(user_agent=ios_ua)
        try:
            pwa_page = pwa_ctx.new_page()
            saved_subscriptions = []
            inactive_calls = []
            vapid_pub = (
                "BEl62iUYgUivxIkv69yViEuiBIa-Ib9-SkvMeAtA3LFgDzkrxZJjSgSnfckjBJuBkr3qBUYIHBQFLXYp5Nksh8U"
            )

            pwa_page.route(
                "**/api/v1/notifications/push",
                lambda route: route.fulfill(
                    status=200,
                    content_type="application/json",
                    body=f'{{"public_key":"{vapid_pub}"}}',
                ),
            )
            pwa_page.route(
                "**/api/v1/notifications/push/subscription",
                lambda route: (
                    saved_subscriptions.append(route.request.post_data_json),
                    route.fulfill(status=204, body=""),
                )[1],
            )
            pwa_page.route(
                "**/api/v1/notifications/push/inactive",
                lambda route: (
                    inactive_calls.append(route.request.post_data_json),
                    route.fulfill(status=204, body=""),
                )[1],
            )

            pwa_page.add_init_script(
                """
                Object.defineProperty(navigator, "standalone", { value: true, configurable: true });
                let currentSub = null;
                let gestureActive = false;
                window.addEventListener("click", () => {
                  gestureActive = true;
                  setTimeout(() => { gestureActive = false; }, 30);
                }, true);
                const fakePushManager = {
                  getSubscription: async () => currentSub,
                  subscribe: async (opts) => {
                    if (!gestureActive) {
                      throw new DOMException("User gesture required on iOS WebKit", "NotAllowedError");
                    }
                    currentSub = {
                      endpoint: "https://web.push.apple.com/QTestIosStandaloneEndpoint",
                      options: { applicationServerKey: opts.applicationServerKey.buffer },
                      toJSON: () => ({
                        endpoint: "https://web.push.apple.com/QTestIosStandaloneEndpoint",
                        keys: { p256dh: "p256dh-ios-test", auth: "auth-ios-test" },
                      }),
                      unsubscribe: async () => { currentSub = null; return true; },
                    };
                    return currentSub;
                  },
                };
                const fakeReg = { pushManager: fakePushManager, active: { postMessage() {} } };
                Object.defineProperty(navigator, "serviceWorker", {
                  configurable: true,
                  value: {
                    register: async () => fakeReg,
                    ready: Promise.resolve(fakeReg),
                    getRegistration: async () => fakeReg,
                    addEventListener: () => {},
                    removeEventListener: () => {},
                  },
                });
                window.Notification = Object.assign(function Notification() {}, {
                  permission: "default",
                  requestPermission: async () => {
                    if (!gestureActive) return "default";
                    window.Notification.permission = "granted";
                    return "granted";
                  },
                });
                """
            )
            pwa_page.goto(BASE + "/settings/general")
            switch = pwa_page.get_by_role("switch", name="浏览器通知")
            switch.wait_for()
            pwa_page.wait_for_function("() => true")
            # 等待预热请求完成，模拟用户在设置页点击开启开关
            pwa_page.wait_for_timeout(150)
            switch.click()
            expect(switch).to_have_attribute("aria-checked", "true")
            self.assertGreaterEqual(len(saved_subscriptions), 1)
            self.assertEqual(
                saved_subscriptions[0]["endpoint"],
                "https://web.push.apple.com/QTestIosStandaloneEndpoint",
            )

            # 模拟 iOS 上滑切回主屏幕或锁屏（仅触发 visibilitychange hidden，不触发 pagehide）
            pwa_page.evaluate(
                """
                Object.defineProperty(document, "visibilityState", {
                  value: "hidden",
                  configurable: true,
                });
                document.dispatchEvent(new Event("visibilitychange"));
                """
            )
            pwa_page.wait_for_timeout(150)
            self.assertGreaterEqual(len(inactive_calls), 1)
            self.assertEqual(
                inactive_calls[0]["endpoint"],
                "https://web.push.apple.com/QTestIosStandaloneEndpoint",
            )
        finally:
            pwa_ctx.close()

    def test_background_refetch_preserves_page_and_401_redirects_to_login(self):
        self.page.goto(BASE + "/chat/demo-project/discussion-1")
        self.page.get_by_text("我们需要每天自动检查服务器状态。").wait_for()

        # 1. 后台静默重刷（如 SSE 重连触发 sync）若偶发 500 报错，已有会话内容与输入草稿应保持可见，不被 ErrorView 整屏覆盖
        composer = self.page.locator(
            'textarea[aria-label="发送消息，继续推进任务…"]'
        )
        composer.fill("保留中的未发送草稿")
        card_500_calls = []

        def fail_card_500(route):
            if route.request.url.endswith("/stream"):
                route.continue_()
                return
            card_500_calls.append(route.request.url)
            route.fulfill(
                status=500,
                content_type="application/json",
                body='{"error":{"code":"internal_error","message":"temporary network blip"}}',
            )

        self.page.route("**/api/v1/cards/discussion-1*", fail_card_500)
        # 模拟手机锁屏再亮屏触发 useCardStream 重连并调用 sync() 刷新卡片
        self.page.evaluate(
            """
            Object.defineProperty(document, "visibilityState", {
              value: "hidden",
              configurable: true,
            });
            document.dispatchEvent(new Event("visibilitychange"));
            """
        )
        self.page.wait_for_timeout(50)
        self.page.evaluate(
            """
            Object.defineProperty(document, "visibilityState", {
              value: "visible",
              configurable: true,
            });
            document.dispatchEvent(new Event("visibilitychange"));
            """
        )
        self.page.wait_for_timeout(300)
        self.assertGreaterEqual(len(card_500_calls), 1)
        expect(self.page.get_by_text("我们需要每天自动检查服务器状态。")).to_be_visible()
        expect(composer).to_have_value("保留中的未发送草稿")
        self.assertEqual(
            self.page.get_by_text("temporary network blip").count(), 0
        )

        # 2. 静置期间若会话过期导致业务接口返回 401 unauthorized，应自动联动 keys.me 切回登录页，不裸露 authentication required 红框
        self.page.unroute("**/api/v1/cards/discussion-1*")
        unauthorized_body = '{"error":{"code":"unauthorized","message":"authentication required"}}'
        self.page.route(
            "**/api/v1/me",
            lambda route: route.fulfill(
                status=401,
                content_type="application/json",
                body=unauthorized_body,
            ),
        )

        def fail_card_401(route):
            if route.request.url.endswith("/stream"):
                route.continue_()
                return
            route.fulfill(
                status=401,
                content_type="application/json",
                body=unauthorized_body,
            )

        self.page.route("**/api/v1/cards/discussion-1*", fail_card_401)
        self.page.evaluate(
            """
            Object.defineProperty(document, "visibilityState", {
              value: "hidden",
              configurable: true,
            });
            document.dispatchEvent(new Event("visibilitychange"));
            """
        )
        self.page.wait_for_timeout(50)
        self.page.evaluate(
            """
            Object.defineProperty(document, "visibilityState", {
              value: "visible",
              configurable: true,
            });
            document.dispatchEvent(new Event("visibilitychange"));
            """
        )
        self.page.get_by_role("heading", name="登录 CycleDock").wait_for()
        self.assertEqual(
            self.page.get_by_text("authentication required").count(), 0
        )

    def test_device_guard_moved_from_settings_to_nexusdock_page(self):
        # 1. 设置页面不再展示「设备守卫」入口，且旧路由自动兼容重定向至 /nexusdock
        #    并新增「工具守卫」全局统一配置标签页 (/settings/tool-guard)
        self.page.goto(BASE + "/settings/general")
        self.page.get_by_role("heading", name="设置", exact=True).wait_for()
        settings_nav = self.page.get_by_role("navigation", name="设置")
        self.assertEqual(
            settings_nav.get_by_role("link", name="设备守卫").count(), 0
        )
        settings_nav.get_by_role("link", name="工具守卫").click()
        self.page.wait_for_url("**/settings/tool-guard")
        self.page.get_by_role("heading", name="工作区全局工具守卫").wait_for()
        self.page.get_by_role("combobox", name="全局拦截档位").select_option("strict")
        self.page.get_by_role("textbox", name="全局自定义守卫规则").fill(
            "允许本地构建，禁止修改系统钥匙串"
        )
        self.page.get_by_role("button", name="保存全局守卫配置").click()
        self.page.get_by_text("全局工具守卫配置已保存").wait_for()

        self.page.goto(BASE + "/settings/device-guards")
        self.page.wait_for_url("**/nexusdock")
        self.page.get_by_role("heading", name="远程设备", exact=True).wait_for()

        # 2. 远程设备详情面板承载所选设备的布尔开关，并与全局配置档位联动展示
        self.page.get_by_role("button", name=re.compile("MacBook Pro")).click()
        guard_panel = self.page.locator('[data-device-guard-row="node-mac"]')
        guard_panel.wait_for()
        expect(guard_panel.get_by_text("守卫已关闭")).to_be_visible()

        guard_switch = guard_panel.get_by_role("switch", name="切换设备安全守卫")
        guard_switch.click()
        expect(guard_panel.get_by_text("已开启")).to_be_visible()
        expect(guard_panel.get_by_text("严格模式")).to_be_visible()

        guard_switch.click()
        expect(guard_panel.get_by_text("守卫已关闭")).to_be_visible()

    def test_tool_approval_resolves_into_compact_pill_without_fake_user_comment(self):
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        card = self.page.locator('[data-tool-approval-card]').first
        card.wait_for()
        expect(card).to_have_attribute("data-approval-status", "pending")
        expect(card.get_by_role("button", name="允许本次执行")).to_be_visible()
        expect(card.get_by_role("button", name="本卡片允许 RN Server")).to_be_visible()
        expect(card.get_by_role("button", name="拒绝并补充说明")).to_be_visible()
        # 默认折叠 JSON 参数，不占满对话流
        self.assertEqual(card.locator("pre").count(), 0)

        card.get_by_role("button", name="允许本次执行").click()
        expect(card).to_have_attribute("data-approval-status", "approved")
        expect(card.get_by_text("已允许执行")).to_be_visible()
        # 确认后收起为单行胶囊，不保留操作按钮，也不在对话时间线伪造「工具审批通过」人类消息气泡
        self.assertEqual(card.get_by_role("button", name="允许本次执行").count(), 0)
        self.assertEqual(self.page.get_by_text("工具审批通过").count(), 0)

        # 按需点击胶囊仍可展开查看当时的风险原因，并可再次收起
        card.get_by_role("button").first.click()
        expect(card.get_by_text("拦截原因与风险说明")).to_be_visible()
        card.get_by_role("button", name="收起详情").click()
        self.assertEqual(card.get_by_text("拦截原因与风险说明").count(), 0)


    def test_pending_tool_approval_card_appears_in_focus_list_and_clears_on_resolve(self):
        original_cards = self.page.request.get(BASE + "/api/v1/projects/demo-project/cards").json()
        original_detail = self.page.request.get(BASE + "/api/v1/cards/todo-1").json()

        # 过滤此前用例可能按需创建的已置顶主聊天卡片，保持当前焦点仅验证 todo-1 的待确认进出
        cards = [
            c
            for c in copy.deepcopy(original_cards)
            if not c.get("main_chat")
        ]
        target = next(c for c in cards if c["id"] == "todo-1")
        target.pop("current_attempt_status", None)
        target["todo_state"] = "todo"
        target["pending_tool_approval_count"] = 1

        detail = copy.deepcopy(original_detail)
        detail["card"] = copy.deepcopy(target)
        detail["current_attempt"] = None

        resolved_state = {"done": False}

        def list_cards(route):
            payload = copy.deepcopy(cards)
            item = next(c for c in payload if c["id"] == "todo-1")
            item["pending_tool_approval_count"] = 0 if resolved_state["done"] else 1
            route.fulfill(json=payload)

        def get_detail(route):
            payload = copy.deepcopy(detail)
            if resolved_state["done"]:
                payload["card"]["pending_tool_approval_count"] = 0
                for ev in payload["timeline"]:
                    if ev.get("tool_approval"):
                        ev["tool_approval"]["status"] = "approved"
            route.fulfill(json=payload)

        def resolve_approval(route):
            resolved_state["done"] = True
            route.fulfill(json={
                "approval": {
                    "id": "approval-demo-1",
                    "tool_name": "exec_command",
                    "arguments": {"node_id": "node-rn", "cmd": "docker restart nginx-proxy"},
                    "risk_level": "high",
                    "reversible": False,
                    "reason": "重启容器并删除历史日志",
                    "status": "approved",
                    "created_at": target["created_at"],
                },
                "turn_id": "turn-demo",
                "event_id": "event-resolved-1",
            })

        self.page.route("**/api/v1/projects/demo-project/cards", list_cards)
        self.page.route("**/api/v1/cards/todo-1", get_detail)
        self.page.route("**/api/v1/cards/todo-1/tool-approvals/*/resolve", resolve_approval)
        self.page.route("**/api/v1/cards/todo-1/stream", lambda route: route.fulfill(
            content_type="text/event-stream", body=": connected\n\n"
        ))

        self.page.goto(BASE + "/chat")
        # 概要从聊天首页移到独立工作台后，聊天首页直接展示焦点列表。
        focus = self.page.locator('div[aria-label="当前焦点"]')
        focus.wait_for()
        expect(focus.get_by_text("1 待确认")).to_be_visible()
        expect(focus.get_by_text("待确认", exact=True)).to_be_visible()
        expect(focus.get_by_label("等待人工确认")).to_be_visible()

        # 打开快速切换弹窗，确认焦点 Tab 中也显示待确认统计与徽标
        focus.get_by_role("button", name=re.compile("全部")).click()
        switcher = self.page.get_by_role("dialog")
        switcher.wait_for()
        expect(switcher.get_by_text("1 待确认")).to_be_visible()
        expect(switcher.get_by_text("待确认", exact=True)).to_be_visible()
        switcher.get_by_role("button", name=re.compile("检查 RN 服务器异常日志")).click()

        self.page.wait_for_url("**/cards/demo-project/todo-1")
        card = self.page.locator('[data-tool-approval-card]').first
        card.wait_for()
        card.get_by_role("button", name="允许本次执行").click()
        expect(card).to_have_attribute("data-approval-status", "approved")

        # 处理完审批返回首页，卡片从当前焦点列表中退出
        self.page.goto(BASE + "/chat")
        self.page.get_by_role("heading", name="今天想推进什么？").wait_for()
        expect(self.page.locator('div[aria-label="当前焦点"]')).to_have_count(0)

    def test_mobile_models_settings_and_device_guard_no_horizontal_overflow(self):
        long_model = "claude-opus-4-5-20251101-extended-thinking-very-long-model-identifier-v2"
        long_url = "https://very-long-custom-llm-gateway-endpoint.internal.example.com/v1/openai"

        def assert_no_overflow(page, label):
            report = page.evaluate(
                """() => {
                    const vw = window.innerWidth;
                    const doc = document.documentElement;
                    const main = document.querySelector('main');
                    const overflowEls = [];
                    for (const el of document.querySelectorAll('*')) {
                        const rect = el.getBoundingClientRect();
                        if (rect.width > 0 && rect.right > vw + 1) {
                            overflowEls.push(el.tagName + ':' + String(el.className).slice(0, 48));
                        }
                    }
                    const dlg = document.querySelector('[role=dialog], [role=alertdialog]');
                    let dlgOverflow = false;
                    if (dlg) {
                        const dr = dlg.getBoundingClientRect();
                        dlgOverflow = dlg.scrollWidth > dlg.clientWidth + 1 || dr.right > vw + 1;
                        for (const el of dlg.querySelectorAll('*')) {
                            const rect = el.getBoundingClientRect();
                            if (rect.width > 0 && rect.right > dr.right + 1) {
                                dlgOverflow = true;
                            }
                        }
                    }
                    return {
                        docOverflow: doc.scrollWidth > doc.clientWidth,
                        mainOverflow: main ? main.scrollWidth > main.clientWidth : false,
                        overflowEls: overflowEls.slice(0, 5),
                        dlgOverflow,
                    };
                }"""
            )
            self.assertFalse(report["docOverflow"], f"{label}: doc horizontal overflow: {report}")
            self.assertFalse(report["mainOverflow"], f"{label}: main horizontal overflow: {report}")
            self.assertEqual(report["overflowEls"], [], f"{label}: elements exceed viewport: {report}")
            self.assertFalse(report["dlgOverflow"], f"{label}: dialog horizontal overflow: {report}")

        for width, height in ((375, 812), (390, 844)):
            ctx = self.browser.new_context(viewport={"width": width, "height": height})
            try:
                page = ctx.new_page()
                page.on("pageerror", lambda error: self.errors.append(str(error)))
                page.route(
                    "**/api/v1/agent/settings",
                    lambda route: route.fulfill(
                        status=200,
                        content_type="application/json",
                        body=json.dumps(
                            {
                                "api_credentials": [
                                    {
                                        "id": "cred-1",
                                        "name": "Production OpenAI Compatible Gateway Ultra",
                                        "base_url": long_url,
                                        "api_key_env": "",
                                        "api_key_configured": True,
                                    },
                                    {
                                        "id": "cred-2",
                                        "name": "Secondary Gateway",
                                        "base_url": "https://secondary.example.com/v1",
                                        "api_key_env": "",
                                        "api_key_configured": True,
                                    },
                                ],
                                "routes": [
                                    {
                                        "id": "r-1",
                                        "enabled": True,
                                        "provider_type": "openai_compatible",
                                        "credential_id": "",
                                        "api_credential_id": "cred-1",
                                        "api_credential_name": "Production OpenAI Compatible Gateway Ultra",
                                        "provider_base_url": long_url,
                                        "model": long_model,
                                        "base_model": long_model + "-base",
                                        "api_key_configured": True,
                                        "context_window_tokens": 200000,
                                        "max_input_tokens": 180000,
                                        "max_output_tokens": 32000,
                                        "limits_source": "provider",
                                    },
                                    {
                                        "id": "r-2",
                                        "enabled": True,
                                        "provider_type": "chatgpt",
                                        "credential_id": "acc-1",
                                        "provider_base_url": "",
                                        "model": "gpt-5.4-codex-max-reasoning-high",
                                        "limits_source": "registry",
                                    },
                                ],
                                "system_instructions": "test",
                            }
                        ),
                    )
                    if route.request.method == "GET"
                    else route.continue_(),
                )
                page.route(
                    "**/api/v1/agent/model-auth",
                    lambda route: route.fulfill(
                        status=200,
                        content_type="application/json",
                        body=json.dumps(
                            [
                                {
                                    "provider": "chatgpt",
                                    "available": True,
                                    "connected": True,
                                    "accounts": [
                                        {
                                            "id": "acc-1",
                                            "display_label": "very.long.enterprise.developer.account@subdomain.example.com",
                                        }
                                    ],
                                },
                                {
                                    "provider": "grok",
                                    "available": True,
                                    "connected": False,
                                    "accounts": [],
                                },
                            ]
                        ),
                    ),
                )
                models_json = json.dumps(
                    [
                        {"id": "gpt-5.4-codex-max-reasoning-high", "name": "gpt-5.4-codex-max-reasoning-high"},
                        {"id": long_model, "name": long_model},
                    ]
                )
                page.route("**/api/v1/agent/models*", lambda route: route.fulfill(status=200, content_type="application/json", body=models_json))
                page.route("**/api/v1/agent/provider-models", lambda route: route.fulfill(status=200, content_type="application/json", body=models_json))
                page.route(
                    "**/api/v1/agent/nexusdock/fleet*",
                    lambda route: route.fulfill(
                        status=200,
                        content_type="application/json",
                        body=json.dumps(
                            {
                                "available": True,
                                "connected": True,
                                "devices": [
                                    {
                                        "id": "node-long-1",
                                        "name": "Very-Long-Device-Hostname-Without-Spaces.corp.internal.example.com",
                                        "online": True,
                                        "os": "linux",
                                        "arch": "amd64",
                                        "agent_version": "1.1.1",
                                        "error": "https://very-long-error-url-without-spaces.example.com/diagnostic/path",
                                        "capabilities": ["very_long_capability_name_that_must_wrap_cleanly_on_mobile_viewports"],
                                        "skills": [{"name": "very-long-skill-name-without-spaces-abcdefghijklmnopqrstuvwxyz", "description": "https://example.com/long/unbroken/skill/url", "source_type": "managed"}],
                                        "dynamic_mcp": [{"name": "very-long-mcp-name", "display_name": "very-long-mcp-display-name-without-spaces-abcdefghijklmnopqrstuvwxyz", "description": "https://example.com/long/unbroken/mcp/url", "status": "active", "tool_count": 12}],
                                    }
                                ],
                            }
                        ),
                    ),
                )
                page.route(
                    "**/api/v1/agent/device-tool-guards",
                    lambda route: route.fulfill(
                        status=200,
                        content_type="application/json",
                        body=json.dumps(
                            [
                                {
                                    "id": "g1",
                                    "device_node_id": "node-long-1",
                                    "device_name": "Very-Long-Device-Hostname-Without-Spaces.corp.internal.example.com",
                                    "enabled": True,
                                }
                            ]
                        ),
                    ),
                )

                page.goto(BASE + "/settings/models")
                page.get_by_role("heading", name="模型账号与服务").wait_for()
                page.get_by_role("button", name="编辑容量").first.click()
                assert_no_overflow(page, f"settings/models {width}x{height}")

                page.get_by_role("button", name="查看可用模型").first.click()
                dlg = page.get_by_role("dialog", name="配置服务商接口")
                dlg.wait_for()
                dlg.get_by_role("button", name="查看可用模型").click()
                dlg.get_by_text(long_model).first.wait_for()
                assert_no_overflow(page, f"settings/models modal {width}x{height}")
                dlg.get_by_role("button", name="完成", exact=True).click()
                dlg.wait_for(state="hidden")

                page.goto(BASE + "/nexusdock")
                page.locator('[data-device-guard-row="node-long-1"]').wait_for()
                page.get_by_role("button", name="Skill 技能清单").click()
                page.get_by_role("button", name="动态 MCP 服务").click()
                page.get_by_role("button", name="内置底层能力").click()
                assert_no_overflow(page, f"nexusdock {width}x{height}")

                page.goto(BASE + "/settings/tool-guard")
                page.get_by_role("heading", name="工作区全局工具守卫").wait_for()
                assert_no_overflow(page, f"settings/tool-guard {width}x{height}")
            finally:
                ctx.close()

    def test_main_chat_dock_peek_shows_source_title_and_navigates(self):
        def dispatch_card_message(page, detail):
            page.evaluate(
                """(payload) => {
                    window.dispatchEvent(new CustomEvent("cycledock:card-message", { detail: payload }));
                }""",
                detail,
            )

        for width, height in [(1280, 860), (390, 844)]:
            ctx = self.browser.new_context(viewport={"width": width, "height": height})
            page = ctx.new_page()
            errors = []
            page.on("pageerror", lambda error: errors.append(str(error)))
            try:
                page.goto(BASE + "/board")
                trigger = page.get_by_role("button", name="打开主聊天")
                trigger.wait_for()
                # 确保当前项目主聊天卡片已创建并加载 mainCardID
                trigger.click()
                dock_window = page.locator('section[aria-label="主聊天"]')
                dock_window.wait_for()
                page.get_by_role("button", name="关闭主聊天").click()
                dock_window.wait_for(state="hidden")

                # 1. 其他待办卡片：展示来源标题并点击直达 /cards/...
                dispatch_card_message(
                    page,
                    {
                        "id": "todo-1",
                        "project_id": "demo-project",
                        "kind": "todo",
                        "title": "检查 RN 服务器异常日志",
                        "revision": "rev-peek-todo",
                        "event_sequence": "201",
                        "message_preview": "已定位到 3 条容器重启日志，请查看详情",
                        "body": "已定位到 3 条容器重启日志，请查看详情",
                        "attempt_status": "completed",
                        "viewing": False,
                        "notifications_muted": False,
                    },
                )
                todo_peek = page.get_by_role(
                    "button", name=re.compile("已定位到 3 条容器重启日志，请查看详情")
                )
                todo_peek.wait_for()
                expect(todo_peek).to_contain_text("检查 RN 服务器异常日志")
                todo_peek.click()
                page.wait_for_url("**/cards/demo-project/todo-1")
                expect(dock_window).to_be_hidden()

                # 2. 其他定时任务卡片（静音但待审批）：审批穿透静音，展示来源标题并直达 /plans/...
                dispatch_card_message(
                    page,
                    {
                        "id": "ongoing-1",
                        "project_id": "demo-project",
                        "kind": "ongoing",
                        "title": "每天检查服务器健康",
                        "revision": "rev-peek-plan",
                        "event_sequence": "202",
                        "message_preview": "等待人工审批：执行重启 Nginx 容器操作",
                        "body": "等待人工审批：执行重启 Nginx 容器操作",
                        "notification_kind": "tool_approval",
                        "attempt_status": "running",
                        "viewing": False,
                        "notifications_muted": True,
                    },
                )
                plan_peek = page.get_by_role(
                    "button", name=re.compile("等待人工审批：执行重启 Nginx 容器操作")
                )
                plan_peek.wait_for()
                expect(plan_peek).to_contain_text("每天检查服务器健康")
                plan_peek.click()
                page.wait_for_url("**/plans/demo-project/ongoing-1")
                expect(dock_window).to_be_hidden()

                # 3. 其他讨论卡片：展示来源标题并直达 /chat/...
                dispatch_card_message(
                    page,
                    {
                        "id": "discussion-1",
                        "project_id": "demo-project",
                        "kind": "discussion",
                        "title": "讨论服务器巡检计划",
                        "revision": "rev-peek-disc",
                        "event_sequence": "203",
                        "message_preview": "建议补充磁盘空间与证书到期检查",
                        "body": "建议补充磁盘空间与证书到期检查",
                        "attempt_status": "completed",
                        "viewing": False,
                        "notifications_muted": False,
                    },
                )
                disc_peek = page.get_by_role(
                    "button", name=re.compile("建议补充磁盘空间与证书到期检查")
                )
                disc_peek.wait_for()
                expect(disc_peek).to_contain_text("讨论服务器巡检计划")
                disc_peek.click()
                page.wait_for_url("**/chat/demo-project/discussion-1")
                expect(dock_window).to_be_hidden()

                # 4. 主聊天消息：保持轻量不重复展示“主聊天”标题，点击展开主聊天浮窗且停留在原页面
                dispatch_card_message(
                    page,
                    {
                        "id": "main-demo-project",
                        "project_id": "demo-project",
                        "kind": "discussion",
                        "title": "主聊天",
                        "revision": "rev-peek-main",
                        "event_sequence": "204",
                        "message_preview": "主聊天已汇总今日全部任务进展",
                        "body": "主聊天已汇总今日全部任务进展",
                        "attempt_status": "completed",
                        "viewing": False,
                        "notifications_muted": False,
                    },
                )
                main_peek = page.get_by_role(
                    "button", name="主聊天已汇总今日全部任务进展", exact=True
                )
                main_peek.wait_for()
                main_peek.click()
                dock_window.wait_for()
                self.assertIn("/chat/demo-project/discussion-1", page.url)
                self.assertEqual(errors, [], f"Browser JS errors at {width}x{height}")
            finally:
                ctx.close()

    def test_prefers_reduced_motion_prevents_infinite_animation_flicker(self):
        # 分别验证 reduce 与 no-preference 两种媒体模式，防止无限动画在减少动态效果下以 0.01ms 高频闪烁或错峰相位归零。
        def inspect_dots(page):
            return page.evaluate(
                """() => {
                    const status = document.querySelector('[role="status"][aria-label="正在思考并生成回复"]');
                    const dots = status ? Array.from(status.querySelectorAll('span')) : [];
                    return dots.map((el) => {
                        const cs = getComputedStyle(el);
                        const rect = el.getBoundingClientRect();
                        const running = el.getAnimations().filter((a) => a.playState === 'running').length;
                        return {
                            duration: cs.animationDuration,
                            iterationCount: cs.animationIterationCount,
                            delay: cs.animationDelay,
                            opacity: cs.opacity,
                            transform: cs.transform,
                            top: rect.top,
                            width: rect.width,
                            height: rect.height,
                            running,
                        };
                    });
                }"""
            )

        def inspect_running_indicators(page):
            return page.evaluate(
                """() => {
                    const pings = Array.from(document.querySelectorAll('.animate-ping')).map((el) => {
                        const cs = getComputedStyle(el);
                        return {
                            duration: cs.animationDuration,
                            iterationCount: cs.animationIterationCount,
                            running: el.getAnimations().filter((a) => a.playState === 'running').length,
                        };
                    });
                    const pulses = Array.from(document.querySelectorAll('.animate-pulse')).map((el) => {
                        const cs = getComputedStyle(el);
                        const rect = el.getBoundingClientRect();
                        return {
                            duration: cs.animationDuration,
                            iterationCount: cs.animationIterationCount,
                            opacity: cs.opacity,
                            width: rect.width,
                            height: rect.height,
                            running: el.getAnimations().filter((a) => a.playState === 'running').length,
                        };
                    });
                    const solidDots = Array.from(
                        document.querySelectorAll('[aria-label="Agent 正在回答…"] .bg-emerald-500')
                    ).map((el) => {
                        const cs = getComputedStyle(el);
                        const rect = el.getBoundingClientRect();
                        return {
                            opacity: cs.opacity,
                            width: rect.width,
                            height: rect.height,
                        };
                    });
                    return { pings, pulses, solidDots };
                }"""
            )

        # 1. prefers-reduced-motion: reduce
        reduce_ctx = self.browser.new_context(
            viewport={"width": 1280, "height": 860},
            reduced_motion="reduce",
        )
        try:
            page = reduce_ctx.new_page()
            errors = []
            page.on("pageerror", lambda error: errors.append(str(error)))
            page.route(
                "**/api/v1/cards/todo-1/stream",
                lambda route: route.fulfill(
                    status=200,
                    content_type="text/event-stream",
                    body=": keepalive\n\n",
                ),
            )
            page.goto(BASE + "/cards/demo-project/todo-1")
            page.get_by_role("status", name="正在思考并生成回复").first.wait_for()
            page.wait_for_timeout(80)

            dots = inspect_dots(page)
            self.assertEqual(len(dots), 3)
            self.assertEqual([d["delay"] for d in dots], ["-0.32s", "-0.16s", "0s"])
            for d in dots:
                self.assertEqual(d["iterationCount"], "infinite")
                self.assertEqual(d["duration"], "1s")
                self.assertGreaterEqual(d["running"], 1)
                self.assertEqual(d["opacity"], "1")
                self.assertGreater(d["width"], 0)
                self.assertGreater(d["height"], 0)
            # 跨帧检查：三个等待点在 reduce 模式下仍保持错峰跳动（既不完全静止也不三点同步抖动）
            staggered_observed = False
            for _ in range(5):
                tops = [d["top"] for d in inspect_dots(page)]
                if max(tops) - min(tops) > 0.05:
                    staggered_observed = True
                    break
                page.wait_for_timeout(50)
            self.assertTrue(
                staggered_observed,
                "Expected loading dots to keep staggered bounce under reduced motion",
            )

            indicators = inspect_running_indicators(page)
            self.assertGreater(len(indicators["pings"]), 0)
            for p in indicators["pings"]:
                self.assertEqual(p["iterationCount"], "1")
                self.assertEqual(p["running"], 0)
            visible_solid_dots = [
                sd for sd in indicators["solidDots"] if sd["width"] > 0 and sd["height"] > 0
            ]
            self.assertGreater(len(visible_solid_dots), 0)
            for sd in visible_solid_dots:
                self.assertEqual(sd["opacity"], "1")

            # 检查 /nexusdock 页 animate-pulse / animate-ping 绿点静止且清晰可见
            page.goto(BASE + "/nexusdock")
            page.get_by_role("heading", name="远程设备").wait_for()
            page.locator(".animate-pulse").first.wait_for()
            page.wait_for_timeout(80)
            nexus_indicators = inspect_running_indicators(page)
            visible_pulses = [
                pu for pu in nexus_indicators["pulses"] if pu["width"] > 0 and pu["height"] > 0
            ]
            self.assertGreater(len(visible_pulses), 0)
            for pu in nexus_indicators["pulses"]:
                self.assertEqual(pu["iterationCount"], "1")
                self.assertEqual(pu["running"], 0)
                self.assertEqual(pu["opacity"], "1")

            # 检查 /chat 页 tw-animate-css Dialog 在 reduce 模式下正常显示与卸载
            page.goto(BASE + "/chat")
            page.get_by_role("heading", name="今天想推进什么？").wait_for()
            page.get_by_role("button", name=re.compile("讨论服务器巡检计划")).first.click()
            page.wait_for_url("**/chat/demo-project/discussion-1")
            sidebar = page.locator('aside[aria-label="讨论列表"]:visible')
            sidebar.wait_for()
            row = sidebar.locator('button[aria-current="page"]').locator("..")
            row.hover()
            row.get_by_role("button", name="更多操作").click()
            page.get_by_role("menu").get_by_role("menuitem", name="编辑信息").click()
            dialog = page.get_by_role("dialog", name="编辑讨论信息")
            dialog.wait_for()
            expect(dialog).to_have_css("opacity", "1")
            page.keyboard.press("Escape")
            dialog.wait_for(state="hidden")
            self.assertEqual(errors, [], "Browser JS errors in reduced_motion=reduce")
        finally:
            reduce_ctx.close()

        # 2. prefers-reduced-motion: no-preference
        normal_ctx = self.browser.new_context(
            viewport={"width": 1280, "height": 860},
            reduced_motion="no-preference",
        )
        try:
            page = normal_ctx.new_page()
            errors = []
            page.on("pageerror", lambda error: errors.append(str(error)))
            page.route(
                "**/api/v1/cards/todo-1/stream",
                lambda route: route.fulfill(
                    status=200,
                    content_type="text/event-stream",
                    body=": keepalive\n\n",
                ),
            )
            page.goto(BASE + "/cards/demo-project/todo-1")
            page.get_by_role("status", name="正在思考并生成回复").first.wait_for()
            page.wait_for_timeout(80)

            dots = inspect_dots(page)
            self.assertEqual(len(dots), 3)
            self.assertEqual([d["delay"] for d in dots], ["-0.32s", "-0.16s", "0s"])
            for d in dots:
                self.assertEqual(d["iterationCount"], "infinite")
                self.assertEqual(d["duration"], "1s")
                self.assertGreaterEqual(d["running"], 1)

            indicators = inspect_running_indicators(page)
            self.assertGreater(len(indicators["pings"]), 0)
            for p in indicators["pings"]:
                self.assertEqual(p["iterationCount"], "infinite")
                self.assertEqual(p["duration"], "1s")
            self.assertEqual(errors, [], "Browser JS errors in reduced_motion=no-preference")
        finally:
            normal_ctx.close()

    def test_quick_switcher_desktop_keyboard_navigation_and_mobile_layout(self):
        mock_cards = [
            {
                "id": "discussion-1",
                "project_id": "demo-project",
                "kind": "discussion",
                "title": "讨论服务器巡检计划",
                "description": "决定每天的检查范围和告警方式。",
                "discussion_state": "active",
                "pinned_at": "2026-11-29T08:00:00Z",
                "created_at": "2026-11-29T08:00:00Z",
                "updated_at": "2026-11-29T10:00:00Z",
            },
            {
                "id": "todo-1",
                "project_id": "demo-project",
                "kind": "todo",
                "source_discussion_id": "discussion-1",
                "title": "检查 RN 服务器异常日志",
                "description": "重点检查最近24小时的 Docker 和系统错误日志",
                "todo_state": "working",
                "current_attempt_status": "running",
                "pending_tool_approval_count": 1,
                "created_at": "2026-11-29T08:00:00Z",
                "updated_at": "2026-11-29T09:50:00Z",
            },
            {
                "id": "ongoing-1",
                "project_id": "demo-project",
                "kind": "ongoing",
                "source_discussion_id": "discussion-1",
                "title": "每天检查服务器健康",
                "description": "CPU、内存、容器运行状态",
                "ongoing_state": "active",
                "health": "warning",
                "created_at": "2026-11-29T08:00:00Z",
                "updated_at": "2026-11-29T09:40:00Z",
            },
        ]
        # 补充多张正在进行中的卡片，验证长列表键盘导航时自动滚动
        for idx in range(2, 12):
            mock_cards.append(
                {
                    "id": f"todo-extra-{idx}",
                    "project_id": "demo-project",
                    "kind": "todo",
                    "title": f"待处理任务 #{idx}",
                    "description": f"用于验证键盘导航与滚动定位的第 {idx} 张卡片",
                    "todo_state": "working",
                    "created_at": "2026-11-29T07:00:00Z",
                    "updated_at": f"2026-11-29T09:{30 - idx:02d}:00Z",
                }
            )

        # 有本人发言记录，「最近」才有内容可检查：旧实现此时会在标签上显示条数
        mock_recent_chats = [
            {
                "card_id": "todo-1",
                "message_id": "event-9",
                "sequence": 2,
                "preview": "先检查上一轮日志。",
                "occurred_at": "2026-11-29T09:50:00Z",
            },
            {
                "card_id": "discussion-1",
                "message_id": "event-recent-discussion-1",
                "sequence": 1,
                "preview": "先按天跑巡检。",
                "occurred_at": "2026-11-29T08:30:00Z",
            },
        ]

        def mock_switcher(page):
            page.route(
                "**/api/v1/projects/demo-project/recent-chats",
                lambda route: route.fulfill(json=mock_recent_chats),
            )
            page.route(
                "**/api/v1/projects/demo-project/cards",
                lambda route: route.fulfill(json=mock_cards),
            )

        def check_tabs(panel, recent_label="最近", other_labels=None):
            expect(panel.locator("[data-switcher-card-row]")).to_have_count(2)
            recent = panel.locator('[data-switcher-tab="recent"]')
            expect(recent).to_have_text(recent_label)
            expect(recent).to_have_accessible_name(recent_label)
            box = recent.bounding_box()
            self.assertIsNotNone(box)
            self.assertGreaterEqual(box["width"], 24)
            self.assertGreaterEqual(box["height"], 24)
            expect(recent.locator("svg")).to_have_count(1)
            expect(recent.locator(":scope > *")).to_have_count(2)  # 只有图标和名称
            for tab, text in (other_labels or [
                ("focus", "焦点13"), ("discussion", "讨论1"),
                ("ongoing", "定时任务1"), ("working", "进行中11"),
            ]):
                expect(panel.locator(f'[data-switcher-tab="{tab}"]')).to_have_text(text)

        mock_switcher(self.page)
        self.page.goto(BASE + "/chat")
        self.page.get_by_role("heading", name="今天想推进什么？").wait_for()

        # 1. 桌面端 Ctrl+K 打开：搜索框自动聚焦、底部快捷键提示可见、首项默认高亮
        self.page.keyboard.press("Control+k")
        switcher = self.page.get_by_role("dialog")
        switcher.wait_for()

        search_input = switcher.get_by_label("搜索卡片标题或描述...")
        expect(search_input).to_be_focused()
        # 「最近」只显示图标与名称，有内容也不带数字角标；其他标签计数照旧
        expect(switcher.locator('[data-switcher-tab="recent"]')).to_have_text(
            "最近"
        )
        hints = switcher.locator('[data-switcher-keyboard-hints="true"]')
        expect(hints).to_be_visible()
        expect(hints).to_contain_text("选择")
        expect(hints).to_contain_text("切换分组")
        expect(hints).to_contain_text("打开")
        expect(hints).to_contain_text("关闭")

        rows = switcher.locator("[data-switcher-card-row]")
        first_id = rows.nth(0).get_attribute("data-switcher-card-row")
        second_id = rows.nth(1).get_attribute("data-switcher-card-row")
        last_id = rows.last.get_attribute("data-switcher-card-row")
        self.assertEqual(rows.nth(0).get_attribute("data-highlighted"), "true")

        # 2. ↑ / ↓ 循环移动高亮并自动滚动到可视区
        self.page.keyboard.press("ArrowDown")
        self.assertEqual(
            switcher.locator('[data-highlighted="true"]').get_attribute(
                "data-switcher-card-row"
            ),
            second_id,
        )
        self.page.keyboard.press("ArrowUp")
        self.assertEqual(
            switcher.locator('[data-highlighted="true"]').get_attribute(
                "data-switcher-card-row"
            ),
            first_id,
        )
        # 首项按 ↑ 循环回到末项，并触发滚动容器向下滚动
        self.page.keyboard.press("ArrowUp")
        self.assertEqual(
            switcher.locator('[data-highlighted="true"]').get_attribute(
                "data-switcher-card-row"
            ),
            last_id,
        )
        scroll_top = switcher.locator(".overflow-y-auto").first.evaluate(
            "el => el.scrollTop"
        )
        self.assertGreater(scroll_top, 0)

        # 3. 搜索框为空时 ← / → 循环切换顶部 Tab，并重置高亮到新 Tab 首项
        # 顶部顺序固定为 焦点 → 最近 → 讨论 → 定时：先在「最近」停一拍，
        # 本人最后发言最新的 todo-1 排在首项并高亮。
        self.page.keyboard.press("ArrowRight")
        expect(switcher.locator('[data-switcher-tab="recent"]')).to_have_attribute(
            "data-state", "active"
        )
        expect(
            switcher.locator('[data-switcher-card-row="todo-1"]')
        ).to_have_attribute("data-highlighted", "true")
        check_tabs(switcher)

        self.page.keyboard.press("ArrowRight")
        expect(switcher.locator('[data-switcher-tab="discussion"]')).to_have_attribute(
            "data-state", "active"
        )
        expect(
            switcher.locator('[data-switcher-card-row="discussion-1"]')
        ).to_have_attribute("data-highlighted", "true")

        self.page.keyboard.press("ArrowRight")
        expect(switcher.locator('[data-switcher-tab="ongoing"]')).to_have_attribute(
            "data-state", "active"
        )
        expect(
            switcher.locator('[data-switcher-card-row="ongoing-1"]')
        ).to_have_attribute("data-highlighted", "true")

        self.page.keyboard.press("ArrowLeft")
        self.page.keyboard.press("ArrowLeft")
        self.page.keyboard.press("ArrowLeft")
        expect(switcher.locator('[data-switcher-tab="focus"]')).to_have_attribute(
            "data-state", "active"
        )

        # 4. 输入关键词时 ← / → 不切换 Tab，且输入法组词态 Enter 不误跳转
        search_input.fill("检查 RN")
        self.page.keyboard.press("ArrowRight")
        expect(switcher.locator('[data-switcher-tab="focus"]')).to_have_attribute(
            "data-state", "active"
        )
        search_input.evaluate(
            """el => el.dispatchEvent(new KeyboardEvent('keydown', {
                key: 'Enter',
                isComposing: true,
                bubbles: true,
                cancelable: true
            }))"""
        )
        expect(switcher).to_be_visible()

        # 5. 非组词态 Enter 直接跳转到当前高亮卡片并关闭面板
        self.page.keyboard.press("Enter")
        self.page.wait_for_url("**/cards/demo-project/todo-1")
        switcher.wait_for(state="hidden")

        # 6. 移动端视图：不自动聚焦搜索框、隐藏底部快捷键提示且无横向溢出
        mobile_ctx = self.browser.new_context(
            viewport={"width": 390, "height": 844},
        )
        try:
            mpage = mobile_ctx.new_page()
            merrors = []
            mpage.on("pageerror", lambda error: merrors.append(str(error)))
            mock_switcher(mpage)
            mpage.goto(BASE + "/chat")
            mpage.get_by_role("heading", name="今天想推进什么？").wait_for()
            mpage.locator('button[aria-label="快速切换卡片 (⌘K)"]:visible').first.click()
            mswitcher = mpage.get_by_role("dialog")
            mswitcher.wait_for()
            mpage.wait_for_timeout(120)

            msearch = mswitcher.get_by_label("搜索卡片标题或描述...")
            expect(msearch).not_to_be_focused()
            expect(
                mswitcher.locator('[data-switcher-keyboard-hints="true"]')
            ).not_to_be_visible()
            mswitcher.locator('[data-switcher-tab="recent"]').click()
            check_tabs(mswitcher)
            overflow = mswitcher.evaluate(
                "el => el.scrollWidth > el.clientWidth + 1"
            )
            self.assertFalse(overflow)
            # 点选「最近」的行：核对实际高亮的消息 ID，滚动位置不在此断言范围内
            mswitcher.locator('[data-switcher-card-row="todo-1"]').click()
            mpage.wait_for_url("**/cards/demo-project/todo-1")
            expect(mpage.locator("#event-event-9")).to_have_class(
                re.compile(r"quote-jump-highlight")
            )
            self.assertEqual(merrors, [], "Browser JS errors on mobile quick switcher")
        finally:
            mobile_ctx.close()

        # 7. 英文界面：「最近」显示为 Recent，无障碍名称一致、无数量，点选仍定位原消息
        en_ctx = self.browser.new_context(
            viewport={"width": 1280, "height": 860},
        )
        try:
            epage = en_ctx.new_page()
            eerrors = []
            epage.on("pageerror", lambda error: eerrors.append(str(error)))
            epage.add_init_script(
                "localStorage.setItem('cycledock.language', 'en')"
            )
            mock_switcher(epage)
            epage.goto(BASE + "/chat")
            epage.get_by_role(
                "heading", name="What would you like to move forward today?"
            ).wait_for()
            epage.keyboard.press("Control+k")
            eswitcher = epage.get_by_role("dialog")
            eswitcher.wait_for()
            eswitcher.locator('[data-switcher-tab="recent"]').click()
            check_tabs(
                eswitcher,
                "Recent",
                [
                    ("focus", "Focus13"),
                    ("discussion", "Discussion1"),
                    ("ongoing", "Scheduled tasks1"),
                    ("working", "Working11"),
                ],
            )
            eswitcher.locator('[data-switcher-card-row="todo-1"]').click()
            epage.wait_for_url("**/cards/demo-project/todo-1")
            expect(epage.locator("#event-event-9")).to_have_class(
                re.compile(r"quote-jump-highlight")
            )
            self.assertEqual(eerrors, [], "Browser JS errors on English quick switcher")
        finally:
            en_ctx.close()

    def test_card_builtin_agent_switch_flow(self):
        # 创建独立待办卡验证单卡开关，避免污染共享的 todo-1 夹具状态。
        created = self.page.request.post(
            BASE + "/api/v1/projects/demo-project/todos",
            data={
                "title": "单卡内置开关验证卡",
                "description": "用于端到端验证卡片级内置 Cycle Agent 开关",
                "auto_start": False,
            },
        )
        self.assertTrue(created.ok, f"create todo failed: {created.status}")
        card_id = created.json()["id"]
        try:
            # 1. 顶部不再提供快捷开关，详情抽屉仍保留开关并默认开启。
            self.page.goto(BASE + f"/cards/demo-project/{card_id}")
            device_button = self.page.get_by_role("button", name="设备在线列表")
            device_button.click()
            expect(self.page.get_by_role("menu", name="设备在线列表")).to_be_visible()
            self.page.keyboard.press("Escape")
            self.card_details_button().click()
            expect(self.page.get_by_test_id("card-header-builtin-agent-control")).to_have_count(0)
            # 卡片设置默认折叠，推送通知保持原样独立展示；展开后开关才出现。
            settings_toggle = self.page.get_by_test_id("card-detail-settings-toggle")
            expect(settings_toggle).to_have_attribute("aria-expanded", "false")
            expect(self.page.get_by_test_id("card-detail-builtin-agent-switch")).to_have_count(0)
            expect(self.page.get_by_role("switch", name="静音通知")).to_be_visible()
            settings_toggle.click()
            expect(settings_toggle).to_have_attribute("aria-expanded", "true")
            detail_switch = self.page.get_by_test_id("card-detail-builtin-agent-switch")
            expect(detail_switch).to_have_attribute("aria-checked", "true")
            expect(detail_switch).to_be_enabled()

            # 2. 关闭单卡开关：卡片头部与左侧列表出现外部认领标识，输入框出现非阻塞排队提示
            with self.page.expect_response(f"**/api/v1/cards/{card_id}/builtin-agent"):
                detail_switch.click()
            expect(detail_switch).to_have_attribute("aria-checked", "false")
            self.card_details_button().click()
            expect(self.page.get_by_test_id("card-header-external-badge")).to_be_visible()
            expect(self.page.get_by_test_id("sidebar-external-badge").first).to_be_visible()
            expect(self.page.get_by_test_id("card-builtin-agent-disabled-notice")).to_be_visible()

            # 3. 即使未配置模型路由，单卡关闭时仍允许发送消息进入待处理队列
            self.page.route(
                "**/api/v1/agent/status",
                lambda route: route.fulfill(
                    json={
                        "model_configured": False,
                        "builtin_agent_enabled": True,
                        "builtin_agent_runtime_enabled": True,
                    }
                ),
            )
            self.page.reload()
            expect(self.page.get_by_test_id("card-builtin-agent-disabled-notice")).to_be_visible()
            composer = self.page.get_by_placeholder("发送消息，继续推进任务…")
            composer.fill("外部 MCP 客户端请认领这条消息")
            send_btn = self.page.get_by_role("button", name="发送", exact=True)
            expect(send_btn).to_be_enabled()
            with self.page.expect_response(f"**/api/v1/cards/{card_id}/comments"):
                send_btn.click()
            self.page.get_by_text("外部 MCP 客户端请认领这条消息", exact=True).first.wait_for()
            self.page.unroute("**/api/v1/agent/status")

            # 4. 切回开启，然后模拟工作区全局关闭：折叠态给出原因，展开后单卡开关置灰禁用且保留单卡偏好（aria-checked="true"）
            self.card_details_button().click()
            expect(settings_toggle).to_have_attribute("aria-expanded", "false")
            settings_toggle.click()
            with self.page.expect_response(f"**/api/v1/cards/{card_id}/builtin-agent"):
                detail_switch.click()
            expect(detail_switch).to_have_attribute("aria-checked", "true")

            self.page.route(
                "**/api/v1/agent/status",
                lambda route: route.fulfill(
                    json={
                        "model_configured": True,
                        "builtin_agent_enabled": False,
                        "builtin_agent_runtime_enabled": True,
                    }
                ),
            )
            self.page.reload()
            self.card_details_button().click()
            status_line = self.page.get_by_test_id("card-detail-builtin-agent-status")
            expect(status_line).to_have_text("工作区已关闭内置 Agent")
            expect(self.page.get_by_test_id("card-detail-builtin-agent-switch")).to_have_count(0)
            settings_toggle = self.page.get_by_test_id("card-detail-settings-toggle")
            settings_toggle.click()
            detail_switch = self.page.get_by_test_id("card-detail-builtin-agent-switch")
            expect(detail_switch).to_be_disabled()
            expect(detail_switch).to_have_attribute("aria-checked", "true")
            self.page.get_by_test_id("card-detail-builtin-agent-row").get_by_text(
                "工作区或服务端已关闭内置 Cycle Agent"
            ).wait_for()
        finally:
            self.page.unroute("**/api/v1/agent/status")
            self.page.request.delete(BASE + f"/api/v1/cards/{card_id}")


    def test_card_detail_settings_keyboard_reset_and_status(self):
        # 卡片设置折叠入口：键盘可展开/收起、实时更新不折回、切卡复位、关闭态保留一行提示，手机抽屉一致。
        created_ids = []

        def create_card(title):
            created = self.page.request.post(
                BASE + "/api/v1/projects/demo-project/todos",
                data={"title": title, "description": "折叠卡片设置验证", "auto_start": False},
            )
            self.assertTrue(created.ok, f"create todo failed: {created.status}")
            card_id = created.json()["id"]
            created_ids.append(card_id)
            return card_id

        card_a = create_card("折叠入口验证卡 A")
        card_b = create_card("折叠入口验证卡 B")
        try:
            self.page.goto(BASE + f"/cards/demo-project/{card_a}")
            self.card_details_button().click()
            toggle = self.page.get_by_test_id("card-detail-settings-toggle")
            expect(toggle).to_have_attribute("aria-expanded", "false")
            expect(self.page.get_by_test_id("card-detail-builtin-agent-switch")).to_have_count(0)
            controls_id = toggle.get_attribute("aria-controls")
            self.assertTrue(controls_id, "toggle 缺少 aria-controls")
            expect(self.page.locator(f'[id="{controls_id}"]')).to_have_count(1)

            # 键盘：Space 展开、Enter 收起，焦点留在折叠入口。
            toggle.focus()
            self.page.keyboard.press("Space")
            expect(toggle).to_have_attribute("aria-expanded", "true")
            detail_switch = self.page.get_by_test_id("card-detail-builtin-agent-switch")
            expect(detail_switch).to_be_visible()
            expect(detail_switch).to_have_attribute("aria-checked", "true")
            self.page.keyboard.press("Tab")
            expect(detail_switch).to_be_focused()
            self.assertEqual(detail_switch.get_attribute("aria-label"), "内置 Cycle Agent")
            self.assertEqual(detail_switch.get_attribute("role"), "switch")
            self.assertTrue(detail_switch.get_attribute("title"))
            toggle.focus()
            self.page.keyboard.press("Enter")
            expect(toggle).to_have_attribute("aria-expanded", "false")
            expect(self.page.get_by_test_id("card-detail-builtin-agent-switch")).to_have_count(0)

            # 展开后触发卡片数据刷新（切换开关会重取详情），已展开状态不被折回。
            toggle.click()
            with self.page.expect_response(f"**/api/v1/cards/{card_a}/builtin-agent"):
                detail_switch.click()
            expect(detail_switch).to_have_attribute("aria-checked", "false")
            expect(toggle).to_have_attribute("aria-expanded", "true")
            expect(detail_switch).to_be_enabled()

            # 收起后显示一行卡级关闭提示；切到另一张卡后重新默认折叠。
            toggle.click()
            expect(self.page.get_by_test_id("card-detail-builtin-agent-status")).to_have_text(
                "内置 Cycle Agent 已关闭"
            )
            expect(self.page.get_by_test_id("card-detail-builtin-agent-switch")).to_have_count(0)
            toggle.click()
            expect(toggle).to_have_attribute("aria-expanded", "true")
            self.page.get_by_text("折叠入口验证卡 B", exact=True).first.click()
            expect(self.page).to_have_url(BASE + f"/cards/demo-project/{card_b}")
            expect(self.card_details_button()).to_contain_text("折叠入口验证卡 B")
            if not toggle.is_visible():
                self.card_details_button().click()
            expect(toggle).to_have_attribute("aria-expanded", "false")
            expect(detail_switch).to_have_count(0)

            # 手机 390 抽屉：默认折叠，展开后可切换。
            self.page.set_viewport_size({"width": 390, "height": 844})
            self.page.goto(BASE + f"/cards/demo-project/{card_a}")
            self.card_details_button().click()
            toggle = self.page.get_by_test_id("card-detail-settings-toggle")
            expect(toggle).to_have_attribute("aria-expanded", "false")
            expect(self.page.get_by_test_id("card-detail-builtin-agent-status")).to_have_text(
                "内置 Cycle Agent 已关闭"
            )
            toggle.click()
            detail_switch = self.page.get_by_test_id("card-detail-builtin-agent-switch")
            expect(detail_switch).to_be_enabled()
            expect(detail_switch).to_have_attribute("aria-checked", "false")
            with self.page.expect_response(f"**/api/v1/cards/{card_a}/builtin-agent"):
                detail_switch.click()
            expect(detail_switch).to_have_attribute("aria-checked", "true")
        finally:
            self.page.set_viewport_size({"width": 1280, "height": 860})
            for card_id in created_ids:
                self.page.request.delete(BASE + f"/api/v1/cards/{card_id}")

    def test_card_header_markers_moved_next_to_title(self):
        # 右上角独立「任务详情」按钮已移除，状态标记改挂在标题胶囊上。
        self.page.goto(BASE + "/cards/demo-project/todo-1")
        title_button = self.card_details_button()
        title_button.wait_for()
        self.assertEqual(
            self.page.locator('main button[aria-label="任务详情"]:visible').count(),
            0,
        )
        # todo-1 有 2 个 armed 等待项（外部事件等待 + 定时唤醒），数量与语义保持原样
        watchers = title_button.locator('[aria-label="有 2 个挂起等待项"]')
        expect(watchers).to_be_visible()
        self.assertEqual(watchers.inner_text().strip(), "2")
        # 标题胶囊仍能打开详情面板：原按钮的唯一能力没有丢失
        title_button.click()
        self.page.get_by_role("region", name="任务详情", exact=True).wait_for()
        title_button.click()

    def test_card_header_marker_variants(self):
        # 单个挂起项：ongoing-1 只有 1 个 armed 定时唤醒
        self.page.goto(BASE + "/cards/demo-project/ongoing-1")
        title_button = self.card_details_button()
        title_button.wait_for()
        single = title_button.locator('[aria-label="有 1 个挂起等待项"]')
        expect(single).to_be_visible()
        self.assertEqual(single.inner_text().strip(), "1")

        # 没有标记：讨论卡既无挂起等待也无白名单，标题胶囊内不出现状态标记
        self.page.goto(BASE + "/cards/demo-project/discussion-1")
        title_button = self.card_details_button()
        title_button.wait_for()
        self.assertEqual(title_button.locator('[aria-label^="有 "]').count(), 0)
        self.assertEqual(
            title_button.locator('[data-testid$="header-whitelist-badge"]').count(), 0
        )

    def test_card_header_markers_survive_long_title_across_widths(self):
        long_title = "检查 RN 服务器异常日志并逐条比对容器重启次数与内存水位趋势的完整复盘记录"
        original = self.page.request.get(BASE + "/api/v1/cards/todo-1").json()
        detail = copy.deepcopy(original)
        detail["card"]["title"] = long_title * 2

        def card_detail(route):
            route.fulfill(json=copy.deepcopy(detail))

        def tool_whitelists(route):
            route.fulfill(
                json={
                    "whitelists": [
                        {
                            "id": "wl-1",
                            "card_id": "todo-1",
                            "tool_name": "cycledock_read_artifact",
                            "created_at": original["card"]["updated_at"],
                        },
                        {
                            "id": "wl-2",
                            "card_id": "todo-1",
                            "tool_name": "exec_command",
                            "created_at": original["card"]["updated_at"],
                        },
                    ]
                }
            )

        self.page.route("**/api/v1/cards/todo-1", card_detail)
        self.page.route("**/api/v1/cards/todo-1/tool-whitelists", tool_whitelists)
        try:
            for width, height in ((1280, 860), (900, 900), (768, 900), (375, 812)):
                self.page.set_viewport_size({"width": width, "height": height})
                self.page.goto(BASE + "/cards/demo-project/todo-1")
                title_button = self.card_details_button()
                title_button.wait_for()
                # 唤醒与白名单同时出现（进度标记由组件单测覆盖，SSE 步骤无法在此 mock）
                markers = (
                    title_button.locator('[aria-label="有 2 个挂起等待项"]'),
                    title_button.locator(
                        '[data-testid$="header-whitelist-badge"]'
                    ).first,
                )
                capsule = title_button.bounding_box()
                for marker in markers:
                    expect(marker).to_be_visible()
                    box = marker.bounding_box()
                    self.assertLessEqual(
                        box["x"] + box["width"],
                        capsule["x"] + capsule["width"] + 0.5,
                        f"{width}px 下标记被挤出标题胶囊: {box} vs {capsule}",
                    )
                self.assertLessEqual(
                    self.page.evaluate("document.documentElement.scrollWidth"),
                    width,
                    f"{width}px 下出现横向溢出",
                )
                # 长标题让位给标记：标题被截断，而不是把标记挤掉
                title_span = title_button.locator("span.truncate").first
                self.assertGreater(
                    title_span.evaluate("(el) => el.scrollWidth - el.clientWidth"),
                    0,
                    f"{width}px 下长标题未被截断",
                )
        finally:
            self.page.unroute("**/api/v1/cards/todo-1")
            self.page.unroute("**/api/v1/cards/todo-1/tool-whitelists")


    def assert_unique_entry_keys(self):
        """同一条事实不能在两个区块里重复出现：后端在编排与渲染两层都按条目 ID 去重。"""
        keys = self.page.eval_on_selector_all(
            '[data-testid="overview-entry"]',
            "els => els.map(el => el.dataset.key)",
        )
        duplicates = sorted({key for key in keys if keys.count(key) > 1})
        self.assertEqual(duplicates, [], f"重复渲染的事实条目: {duplicates}")

    def set_overview_mode(self, mode):
        response = self.page.request.post(
            BASE + "/api/v1/__fixture/overview-mode", data={"mode": mode}
        )
        self.assertTrue(response.ok, f"设置概要夹具状态失败: {mode}")

    def test_workbench_home_page_is_independent_from_chat(self):
        self.set_overview_mode("mixed")
        # 概要不是默认首页（根路径默认进新建会话，由
        # test_default_home_is_new_session_with_overview_entry 覆盖）。
        # 这里从显式 /overview 入口进入，并继续验证它把当前项目解析进地址栏。
        self.page.goto(BASE + "/overview")
        self.page.wait_for_url("**/overview/demo-project")
        workbench = self.page.get_by_test_id("overview-workbench")
        workbench.wait_for()
        expect(workbench).to_have_attribute("data-state", "ready")
        expect(self.page.get_by_test_id("overview-summary")).to_contain_text(
            "磁盘告警和一条待审批卡着发布，先处理这两件。"
        )
        expect(self.page.get_by_test_id("overview-updated")).to_contain_text("更新于")
        # 独立页面不带聊天输入框，也不是聊天里的标签或弹层。
        self.assertEqual(self.page.locator("textarea").count(), 0)
        self.assertEqual(self.page.get_by_test_id("home-overview").count(), 0)

        # 刷新后仍停在独立工作台，并重新渲染已核实数据。
        self.page.reload()
        workbench = self.page.get_by_test_id("overview-workbench")
        workbench.wait_for()
        expect(workbench).to_have_attribute("data-state", "ready")
        # 「全部」按 AI 编排的布局展示全部事实：异常/待确认/新回复各 1，巡检 2，例行正常 2。
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(7)
        self.assert_unique_entry_keys()

        # 桌面左侧主导航有独立「工作台」入口并高亮当前页。
        nav = self.page.get_by_role("navigation", name="主导航")
        workbench_link = nav.get_by_role("link", name="工作台")
        expect(workbench_link).to_have_attribute("aria-current", "page")

        # 主聊天仍是独立入口，原有焦点与输入框不受影响。
        nav.get_by_role("link", name="聊天").click()
        self.page.wait_for_url("**/chat?project=demo-project")
        self.page.locator('div[aria-label="当前焦点"]').wait_for()
        expect(
            self.page.get_by_role("heading", name="今天想推进什么？", exact=True)
        ).to_be_visible()
        expect(self.page.get_by_test_id("overview-workbench")).to_have_count(0)

        # 从聊天再点回工作台。
        self.page.get_by_role("navigation", name="主导航").get_by_role(
            "link", name="工作台"
        ).click()
        self.page.wait_for_url("**/overview/demo-project")
        expect(self.page.get_by_test_id("overview-workbench")).to_be_visible()

    def refresh_generation(self):
        return self.page.request.get(
            BASE + "/api/v1/__fixture/overview-refresh"
        ).json()["generation"]

    def test_workbench_one_click_card_and_source_round_trip(self):
        self.set_overview_mode("mixed")
        self.page.goto(BASE + "/overview/demo-project")
        workbench = self.page.get_by_test_id("overview-workbench")
        workbench.wait_for()
        entries = self.page.get_by_test_id("overview-entry")
        # 默认「全部」是 AI 编排后的完整事实集：7 条，同一事实不在两个区块里重复出现。
        expect(entries).to_have_count(7)
        self.assert_unique_entry_keys()
        expect(entries.nth(0)).to_have_attribute("data-status", "critical")
        expect(entries.nth(1)).to_have_attribute("data-status", "pending")
        expect(entries.nth(2)).to_have_attribute("data-status", "new_reply")

        # 首屏即可看到最紧急的一条；点一次直接进卡片，中间没有详情侧栏或预览抽屉。
        first_box = entries.nth(0).bounding_box()
        self.assertLess(first_box["y"] + first_box["height"], 860)
        expect(self.page.get_by_test_id("overview-preview")).to_have_count(0)
        expect(self.page.get_by_test_id("overview-preview-panel")).to_have_count(0)
        expect(self.page.get_by_test_id("overview-preview-sheet")).to_have_count(0)
        generation_before = self.refresh_generation()
        entries.nth(0).click()
        self.page.wait_for_url("**/plans/demo-project/ongoing-1")
        # 点事项既不是 AI 刷新也不是确认验收：生成次数一条都不涨。
        self.assertEqual(self.refresh_generation(), generation_before)
        # 返回工作台正常，筛选与全部条目都在。
        self.page.go_back()
        self.page.wait_for_url("**/overview/demo-project")
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(7)

        # 分组联动：切到异常只剩一条，筛选写进 URL（刷新可还原），点条也直接进卡片。
        self.page.locator('[data-testid="overview-group"][data-group="critical"]').click()
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(1)
        expect(
            self.page.locator('[data-testid="overview-group"][data-group="critical"]')
        ).to_have_attribute("aria-current", "true")
        self.assertIn("group=critical", self.page.url)
        self.page.reload()
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(1)
        self.page.get_by_test_id("overview-entry").nth(0).click()
        self.page.wait_for_url("**/plans/demo-project/ongoing-1")
        self.page.go_back()
        self.page.wait_for_url("**/overview/demo-project**")
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(1)

        # 空分组给出空态并能一键跳到例行正常（mixed 夹具里例行正常有 2 条）。
        self.page.locator('[data-testid="overview-group"][data-group="review"]').click()
        expect(self.page.get_by_test_id("overview-empty")).to_be_visible()
        self.page.get_by_role("button", name="看例行正常 (2)").click()
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(2)
        expect(self.page.get_by_test_id("overview-entry").nth(0)).to_contain_text(
            "讨论告警通知渠道"
        )
        self.page.locator('[data-testid="overview-group"][data-group="all"]').click()
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(7)

        # 待确认那条：一次点击进卡片，不再先看一层详情。
        self.page.get_by_test_id("overview-entry").nth(1).click()
        self.page.wait_for_url("**/cards/demo-project/todo-1")
        self.page.go_back()
        self.page.wait_for_url("**/overview/demo-project**")
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(7)

        # 键盘激活同一语义：焦点落在条上回车也是直接进卡片。
        self.page.get_by_test_id("overview-entry").nth(4).focus()
        self.page.keyboard.press("Enter")
        self.page.wait_for_url("**/plans/demo-project/ongoing-2")
        self.page.go_back()
        self.page.wait_for_url("**/overview/demo-project**")
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(7)

        # 搜索结果一致：命中后同样一次点击直达，返回时搜索词与列表都保留。
        self.page.get_by_test_id("overview-search").fill("磁盘")
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(1)
        self.page.get_by_test_id("overview-entry").nth(0).click()
        self.page.wait_for_url("**/plans/demo-project/ongoing-1")
        self.page.go_back()
        self.page.wait_for_url("**/overview/demo-project**")
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(1)
        self.page.get_by_test_id("overview-search").fill("")
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(7)

        # 新回复：整条点击进卡片；卡内「回到原消息」是独立键，不冒泡进整行导航。
        self.page.get_by_test_id("overview-entry").nth(2).click()
        self.page.wait_for_url("**/chat/demo-project/discussion-1")
        self.assertNotIn("event=", self.page.url)
        self.page.go_back()
        self.page.wait_for_url("**/overview/demo-project**")
        self.page.locator(
            '[data-testid="overview-entry-message"][data-key="message:discussion-1"]'
        ).click()
        self.page.wait_for_url("**/chat/demo-project/discussion-1?event=event-2")
        self.page.locator('[data-event-id="event-2"].quote-jump-highlight').wait_for(
            state="attached"
        )
        self.page.go_back()
        self.page.wait_for_url("**/overview/demo-project**")
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(7)
        # 全程没有触发 AI 刷新。
        self.assertEqual(self.refresh_generation(), generation_before)

        # 无卡片目标的事项保持纯展示，点了不乱跳。
        self.set_overview_mode("no_target")
        self.page.goto(BASE + "/overview/demo-project")
        workbench = self.page.get_by_test_id("overview-workbench")
        workbench.wait_for()
        no_target = self.page.locator(
            '[data-testid="overview-entry"][data-key="note:program-1"]'
        )
        expect(no_target).to_have_count(1)
        self.assertIsNone(no_target.evaluate("(el) => el.getAttribute('data-openable')"))
        self.assertEqual(no_target.evaluate("(el) => el.tagName"), "DIV")
        no_target.click()
        self.assertIn("/overview/demo-project", self.page.url)
        expect(self.page.get_by_test_id("overview-workbench")).to_be_visible()
        self.set_overview_mode("mixed")

    def test_workbench_empty_state_and_ai_state_fallbacks(self):
        self.set_overview_mode("clear")
        self.page.goto(BASE + "/overview/demo-project")
        workbench = self.page.get_by_test_id("overview-workbench")
        workbench.wait_for()
        expect(self.page.get_by_test_id("overview-summary")).to_contain_text(
            "巡检都正常，现在没有需要你处理的异常或确认事项。"
        )
        # 没有需要我处理的事：全部事实都是巡检/例行正常，异常、待确认等分组都是 0。
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(3)
        self.assert_unique_entry_keys()
        expect(self.page.locator('[data-testid="overview-group"][data-group="critical"]')).to_contain_text("0")
        expect(self.page.locator('[data-testid="overview-group"][data-group="pending"]')).to_contain_text("0")
        expect(self.page.locator('[data-testid="overview-group"][data-group="review"]')).to_contain_text("0")
        expect(self.page.locator('[data-testid="overview-group"][data-group="routine"]')).to_contain_text("例行正常1")
        # 例行单独可看。
        self.page.locator('[data-testid="overview-group"][data-group="routine"]').click()
        routine_entries = self.page.get_by_test_id("overview-entry")
        expect(routine_entries).to_have_count(1)
        expect(routine_entries.nth(0)).to_contain_text("每天检查服务器健康")

        # 生成中：给出程序核实过的事项与回退说明。
        self.set_overview_mode("generating")
        self.page.goto(BASE + "/overview/demo-project")
        workbench = self.page.get_by_test_id("overview-workbench")
        expect(workbench).to_have_attribute("data-state", "generating")
        expect(self.page.get_by_test_id("overview-status")).to_contain_text(
            "正在整理你的项目近况"
        )
        # 从来没有生成过 AI 概览：只说清还在等，绝不把计数拼成一段“总述”。
        expect(self.page.get_by_test_id("overview-summary")).to_contain_text(
            "正在生成第一版 AI 概览"
        )
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(7)
        self.assert_unique_entry_keys()

        # 失败/未配置模型：状态明说，已核实的异常与待确认不消失。
        for mode, notice, hint in (
            ("failed", "概要生成失败，暂时没有可用的 AI 概览", "AI 概览还没有生成成功"),
            ("no_model", "未配置模型，仅显示已核实的事项", "没有可用的模型配置"),
        ):
            self.set_overview_mode(mode)
            self.page.reload()
            expect(self.page.get_by_test_id("overview-workbench")).to_have_attribute(
                "data-state", mode
            )
            expect(self.page.get_by_test_id("overview-status")).to_contain_text(notice)
            expect(self.page.get_by_test_id("overview-summary")).to_contain_text(hint)
            expect(self.page.get_by_test_id("overview-entry")).to_have_count(7)
            self.assert_unique_entry_keys()
            expect(self.page.get_by_test_id("overview-entry").nth(0)).to_have_attribute(
                "data-status", "critical"
            )
        self.set_overview_mode("mixed")

    def test_workbench_keeps_last_ai_overview_until_new_result_saves(self):
        """已有上一版 AI 概览时，事实变化/刷新中/刷新失败/没有模型都继续展示上一版。"""
        # 刷新中：整页仍是上一版 AI 编排与摘要，状态只说清了「有新变化，正在刷新」。
        self.set_overview_mode("retain_refreshing")
        self.page.goto(BASE + "/overview/demo-project")
        workbench = self.page.get_by_test_id("overview-workbench")
        workbench.wait_for()
        expect(workbench).to_have_attribute("data-state", "outdated")
        expect(workbench).to_have_attribute("data-layout-source", "ai")
        expect(self.page.get_by_test_id("overview-summary")).to_contain_text(
            "上一版 AI 判断：磁盘告警和一条待审批卡着发布，先处理这两件。"
        )
        expect(self.page.get_by_test_id("overview-updated")).to_contain_text("上一版生成于")
        expect(self.page.get_by_test_id("overview-status")).to_contain_text(
            "有新变化，正在刷新"
        )
        # 旧判断不能把新变化藏起来：新出现的异常照样在页面上，分组计数也按当前事实。
        expect(
            self.page.locator('[data-testid="overview-entry"][data-key="ongoing_alert:critical:new"]')
        ).to_have_count(1)
        expect(
            self.page.locator('[data-testid="overview-group"][data-group="critical"]')
        ).to_contain_text("2")
        self.assert_unique_entry_keys()

        # 刷新失败：仍展示上一版，提示写明是「上次 AI 概览」而不是刚刚生成的。
        self.set_overview_mode("retain_failed")
        self.page.reload()
        workbench = self.page.get_by_test_id("overview-workbench")
        workbench.wait_for()
        expect(workbench).to_have_attribute("data-layout-source", "ai")
        expect(self.page.get_by_test_id("overview-summary")).to_contain_text("上一版 AI 判断")
        expect(self.page.get_by_test_id("overview-updated")).to_contain_text("上一版生成于")
        expect(self.page.get_by_test_id("overview-status")).to_contain_text(
            "上次刷新失败，仍显示上次 AI 概览"
        )

        # 没有可用模型：仍展示上一版，不闪回程序默认布局与计数总述。
        self.set_overview_mode("retain_no_model")
        self.page.reload()
        expect(self.page.get_by_test_id("overview-workbench")).to_have_attribute(
            "data-layout-source", "ai"
        )
        expect(self.page.get_by_test_id("overview-summary")).to_contain_text("上一版 AI 判断")
        expect(self.page.get_by_test_id("overview-status")).to_contain_text(
            "未配置模型，无法刷新，仍显示上次 AI 概览"
        )

        # 新结果通过校验并保存后才整体替换。
        self.set_overview_mode("mixed")
        self.page.reload()
        expect(self.page.get_by_test_id("overview-workbench")).to_have_attribute(
            "data-state", "ready"
        )
        expect(self.page.get_by_test_id("overview-summary")).to_contain_text(
            "磁盘告警和一条待审批卡着发布，先处理这两件。"
        )
        expect(self.page.get_by_test_id("overview-updated")).to_contain_text("更新于")

    def test_workbench_background_refresh_updates_frontend(self):
        self.set_overview_mode("generating")
        self.page.goto(BASE + "/overview/demo-project")
        overview = self.page.get_by_test_id("overview-workbench")
        expect(overview).to_have_attribute("data-state", "generating")

        before = self.page.request.get(
            BASE + "/api/v1/__fixture/overview-requests"
        ).json()["count"]
        # 生成态下前端继续轮询；把夹具切到完成态，不刷新页面就应看到新结论。
        self.set_overview_mode("mixed")
        expect(overview).to_have_attribute("data-state", "ready", timeout=15000)
        expect(self.page.get_by_test_id("overview-summary")).to_contain_text(
            "磁盘告警和一条待审批卡着发布，先处理这两件。"
        )
        expect(self.page.get_by_test_id("overview-status")).to_have_count(0)
        after = self.page.request.get(
            BASE + "/api/v1/__fixture/overview-requests"
        ).json()["count"]
        self.assertGreater(after, before, "后台概要轮询没有命中 /overview 接口")

    def test_workbench_narrow_layout_one_click_and_mobile_nav(self):
        self.set_overview_mode("mixed")
        self.page.set_viewport_size({"width": 375, "height": 812})
        self.page.goto(BASE + "/overview/demo-project")
        workbench = self.page.get_by_test_id("overview-workbench")
        workbench.wait_for()
        entries = self.page.get_by_test_id("overview-entry")
        expect(entries).to_have_count(7)
        self.assert_unique_entry_keys()
        # 手机窄屏首屏即可看到最紧急的一条，无横向溢出。
        box = entries.nth(0).bounding_box()
        self.assertLess(box["y"] + box["height"], 812)
        self.assertLessEqual(
            self.page.evaluate("document.documentElement.scrollWidth"), 375
        )
        # 触屏分组筛选可用。
        self.page.locator(
            '[data-testid="overview-group-chip"][data-group="new_reply"]'
        ).click()
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(1)
        # 窄屏不再弹底部预览：轻触事项直接进卡片。
        expect(self.page.get_by_test_id("overview-preview-sheet")).to_have_count(0)
        self.page.get_by_test_id("overview-entry").nth(0).click()
        self.page.wait_for_url("**/chat/demo-project/discussion-1")
        # 返回工作台正常，触屏筛选与条目都保留。
        self.page.go_back()
        self.page.wait_for_url("**/overview/demo-project**")
        expect(self.page.get_by_test_id("overview-workbench")).to_be_visible()
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(1)
        self.page.locator("[data-testid=\"overview-group-chip\"][data-group=\"all\"]").click()
        expect(self.page.get_by_test_id("overview-entry")).to_have_count(7)
        # 手机抽屉里的底部导航也能在工作台与主聊天之间切换。
        self.page.get_by_role("button", name="打开侧栏").click()
        mobile_nav = self.page.get_by_role("navigation", name="工作区导航")
        expect(mobile_nav.get_by_role("link", name="工作台")).to_be_visible()
        mobile_nav.get_by_role("link", name="聊天").click()
        self.page.wait_for_url("**/chat?project=demo-project")
        self.page.locator('div[aria-label="当前焦点"]').wait_for()
        self.page.set_viewport_size({"width": 1280, "height": 860})

if __name__ == "__main__":
    unittest.main(verbosity=2)
