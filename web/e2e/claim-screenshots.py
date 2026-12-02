"""认领配色截图：桌面看板亮/暗、桌面卡片详情、移动端详情。

Run: MOCK_PORT=4190 node e2e/mock-server.mjs
     python e2e/claim-screenshots.py http://127.0.0.1:4190

只用于人工核对「内置 Cycle 绿色 / 外部认领青色」的观感，不参与 CI。
外部认领卡片通过拦截 /cards 列表接口注入，避免改动 mock 夹具影响既有测试。
"""
import json
import os
import subprocess
import sys
import time
import urllib.request
from pathlib import Path
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:4190"
OUT = Path(__file__).resolve().parent / "screenshots"
OUT.mkdir(exist_ok=True)

EXTERNAL_CARD = {
    "id": "todo-external",
    "project_id": "demo-project",
    "kind": "todo",
    "source_discussion_id": "discussion-1",
    "title": "外部客户端认领的巡检任务",
    "description": "由 Claude Code 通过 MCP 认领执行，用于核对认领配色。",
    "todo_state": "working",
    "current_attempt_status": "running",
    "current_attempt_started_at": "2026-12-02T19:20:00+08:00",
    "current_attempt_runner_name": "Claude Code",
    "current_attempt_runner_kind": "oauth_client",
    "created_at": "2026-12-02T18:00:00+08:00",
    "updated_at": "2026-12-02T19:20:00+08:00",
}


def inject_external_card(route):
    # 卡片列表接口直接返回数组（不是 {data: [...]}），这里追加一张外部认领卡再原样回写。
    response = route.fetch()
    payload = response.json()
    if isinstance(payload, list):
        payload.append(EXTERNAL_CARD)
        route.fulfill(response=response, json=payload)
    else:
        route.fulfill(response=response)


def inject_external_detail(route):
    # 详情接口 /api/v1/cards/{id} 返回 {card, timeline, current_attempt, ...}。
    # 只覆盖认领相关字段，保留原卡片 id 与标题，避免和地址栏里的卡片对不上。
    if "text/event-stream" in (route.request.headers.get("accept") or ""):
        route.continue_()
        return
    response = route.fetch()
    payload = response.json()
    if isinstance(payload, dict) and isinstance(payload.get("card"), dict):
        card = payload["card"]
        card.update(
            {
                "todo_state": "working",
                "current_attempt_status": "running",
                "current_attempt_started_at": EXTERNAL_CARD["current_attempt_started_at"],
                "current_attempt_runner_name": EXTERNAL_CARD["current_attempt_runner_name"],
                "current_attempt_runner_kind": EXTERNAL_CARD["current_attempt_runner_kind"],
            }
        )
        attempt = payload.get("current_attempt")
        if isinstance(attempt, dict):
            attempt["status"] = "running"
            attempt["started_at"] = EXTERNAL_CARD["current_attempt_started_at"]
        route.fulfill(response=response, json=payload)
    else:
        route.fulfill(response=response)


def open_details(page):
    """打开「任务详情」面板：桌面是右侧栏，移动端是抽屉；窄屏按钮文字被隐藏，只能靠 aria-label 定位。"""
    buttons = page.locator('button[aria-label="任务详情"], button:has-text("任务详情")')
    for index in range(buttons.count()):
        button = buttons.nth(index)
        if button.is_visible():
            button.click(timeout=5000)
            page.wait_for_timeout(900)
            return
    print("no visible details button, screenshot keeps default layout")


def shoot(page, url, path, theme=None, viewport=None, details=False):
    if viewport:
        page.set_viewport_size(viewport)
    page.goto(BASE + url)
    page.wait_for_load_state("networkidle")
    if theme:
        # 主题由 preferences.ts 统一管理：localStorage 存 cycledock.theme，暗色落在 data-theme 上。
        page.evaluate(
            """(theme) => {
                localStorage.setItem('cycledock.theme', theme);
                document.documentElement.dataset.theme = theme;
            }""",
            theme,
        )
        page.reload()
        page.wait_for_load_state("networkidle")
    page.wait_for_timeout(1200)
    if details:
        open_details(page)
    target = OUT / path
    page.screenshot(path=str(target), full_page=False)
    print("saved", target, "data-theme=", page.evaluate("document.documentElement.dataset.theme"))


def start_mock():
    """自己拉起 mock 服务并等它可访问，退出时由调用方负责结束，避免依赖外层后台进程存活。"""
    env = dict(os.environ, MOCK_PORT=urlparse(BASE).port and str(urlparse(BASE).port) or "4190")
    proc = subprocess.Popen(
        ["node", "e2e/mock-server.mjs"],
        cwd=str(Path(__file__).resolve().parent.parent),
        env=env,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    for _ in range(60):
        time.sleep(0.5)
        try:
            with urllib.request.urlopen(BASE + "/api/v1/me", timeout=2) as resp:
                if resp.status == 200:
                    print("mock server ready:", BASE)
                    return proc
        except Exception:
            continue
    proc.terminate()
    raise RuntimeError("mock server did not become ready: " + BASE)


def main():
    server = start_mock()
    try:
        run()
    finally:
        server.terminate()
        server.wait(timeout=10)


def run():
    base = BASE
    with sync_playwright() as engine:
        browser = engine.chromium.launch(headless=True)
        context = browser.new_context(viewport={"width": 1440, "height": 900})
        page = context.new_page()
        page.route("**/api/v1/projects/*/cards", inject_external_card)
        page.route("**/api/v1/cards/*", inject_external_detail)

        shoot(page, "/board/demo-project", "board-light.png")
        shoot(page, "/board/demo-project", "board-dark.png", theme="dark")
        shoot(page, "/cards/demo-project/todo-1", "card-detail-light.png", theme="light", details=True)
        shoot(
            page,
            "/cards/demo-project/todo-1",
            "card-detail-mobile-light.png",
            theme="light",
            viewport={"width": 390, "height": 844},
            details=True,
        )

        # 自证：外部认领用青色、内置用绿色，且页面里没有认领相关的紫色残留
        page.set_viewport_size({"width": 1440, "height": 900})
        page.goto(base + "/board/demo-project")
        page.wait_for_load_state("networkidle")
        page.wait_for_timeout(800)
        html = page.content()
        print(
            "cyan elements:",
            page.evaluate("document.querySelectorAll('[class*=cyan]').length"),
        )
        print("violet in page html:", html.count("violet"))
        print("external card present:", "外部客户端认领的巡检任务" in html)

        browser.close()


if __name__ == "__main__":
    main()
