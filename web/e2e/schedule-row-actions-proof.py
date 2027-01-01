"""从 web/ 运行 python e2e/schedule-row-actions-proof.py，使用同一份 dist 与独立模拟数据。"""
import os
import re
import subprocess
from contextlib import contextmanager
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

OUT = Path(__file__).resolve().parents[1] / 'browser-proof'
CARD = '/api/v1/cards/ongoing-1'
PROJECT = '/api/v1/projects/demo-project/schedules'
DETAIL = '/plans/demo-project/ongoing-1'


@contextmanager
def fixture(variant):
    # 每次都由本脚本起独立的本地服务，不能把写入请求发到现有环境。
    with subprocess.Popen(
        ['node', 'e2e/mock-server.mjs'], stdout=subprocess.PIPE, text=True,
        env={**os.environ, 'MOCK_PORT': '0', 'MOCK_SCHEDULE_VARIANT': variant},
    ) as server:
        try:
            line = server.stdout.readline().strip()
            match = re.fullmatch(r'CycleDock smoke fixture: (http://127\.0\.0\.1:\d+)', line)
            if not match:
                raise RuntimeError(f'隔离服务启动失败: {line}')
            yield match[1]
        finally:
            server.terminate()


def open_section(page):
    page.locator('main [data-testid="card-header-title-button"]:visible').first.click()
    section = page.get_by_role('heading', name='定时触发', exact=True).locator('xpath=ancestor::section[1]')
    expect(section.get_by_role('button', name='新增日程')).to_be_visible()
    return section


def shot(page, target, device, name):
    target.evaluate("el => el.scrollIntoView({block:'center'})")
    page.screenshot(path=OUT / f'schedule-row-{device}-{name}.png', animations='disabled')


def check_rows(section, clocks):
    rows = section.get_by_test_id('schedule-row')
    expect(rows).to_have_count(len(clocks))
    expect(section).not_to_contain_text(re.compile('每天 11:00|已停用|上次执行失败'))
    expect(section.get_by_role('button', name=re.compile('暂停|启用|恢复'))).to_have_count(0)
    expect(section.get_by_role('button', name='编辑', exact=True)).to_have_count(len(clocks))
    expect(section.get_by_role('button', name='删除日程')).to_have_count(len(clocks))
    for clock in clocks:
        row = rows.filter(has_text=f'每天 {clock}')
        expect(row).to_have_count(1)
        expect(row.locator('button')).to_have_count(2)
    if not clocks:
        expect(section).to_contain_text('暂无定时日程')
        expect(section).not_to_contain_text('下次')
        expect(section.locator('form')).to_have_count(0)
        expect(section.get_by_role('button', name='新增日程')).to_be_visible()


def check_summary(locator, expected):
    expect(locator).to_contain_text(expected)
    expect(locator).not_to_contain_text(re.compile('11:00|已停用|上次执行失败'))
    if expected == '未设置自动执行时间':
        expect(locator).not_to_contain_text(re.compile('下次|每天 [0-9]'))


def edit_and_delete(page, base, section, device):
    def schedules():
        return page.request.get(base + CARD).json()['schedules']

    history = page.request.get(base + CARD).json()['timeline']
    assert history and history[0]['type'] == 'checkin'
    original = schedules()
    assert [item['enabled'] for item in original] == [False, True]
    deleted = []
    page.on('request', lambda req: deleted.append(req.url) if req.method == 'DELETE' else None)
    sidebar = page.locator('aside[aria-label="定时任务列表"]')
    if device == 'desktop':
        check_summary(sidebar, '每天 19:00')
    for action, clock in [('编辑', '20:30'), ('新增日程', '08:45')]:
        section.get_by_role('button', name=action, exact=True).click()
        form = section.locator('form')
        expect(form.locator('[role=switch],input[type=checkbox]')).to_have_count(0)
        expect(form).not_to_contain_text(re.compile('启用|恢复'))
        form.locator('input[type=time]').fill(clock)
        if action == '编辑':
            shot(page, form, device, 'edit-form')
        form.get_by_role('button', name='保存', exact=True).click()
        expect(form).to_have_count(0)
        changed = section.get_by_test_id('schedule-row').filter(has_text=f'每天 {clock}')
        expect(changed).to_contain_text(re.compile(rf'下次 .*{clock}:00'))
        check_rows(section, ['20:30'] if action == '编辑' else ['20:30', '08:45'])
    before = schedules()
    assert before[0] == original[0] and [s['enabled'] for s in before] == [False, True, True]
    assert before[1]['id'] == 'schedule-demo' and before[1]['hour'] == 20
    dialog = page.get_by_role('alertdialog')
    for clock, item in [('08:45', before[2]), ('20:30', before[1])]:
        remove = section.get_by_test_id('schedule-row').filter(has_text=f'每天 {clock}').get_by_role('button', name='删除日程')
        remove.click()
        expect(dialog).to_contain_text('已产生的执行记录仍保留在时间线中')
        if clock == '08:45':
            shot(page, dialog, device, 'delete-confirm')
            dialog.get_by_role('button', name='取消').click()
            expect(dialog).to_be_hidden()
            assert not deleted and schedules() == before
            remove.click()
        dialog.get_by_role('button', name='确认删除').click()
        expect(dialog).to_be_hidden()
        expect(page.get_by_text('日程已移除，历史执行记录保留在时间线中').last).to_be_visible()
        assert deleted[-1] == base + CARD + '/schedules/' + item['id']
        if clock == '08:45':
            check_rows(section, ['20:30'])
            assert schedules() == before[:2]
            if device == 'desktop':
                check_summary(sidebar, '每天 20:30')
                expect(sidebar).not_to_contain_text('08:45')
    check_rows(section, [])
    assert len(deleted) == 2 and schedules() == [original[0]]
    if device == 'desktop':
        check_summary(sidebar, '未设置自动执行时间')
    page.reload()
    assert page.request.get(base + CARD).json()['timeline'] == history
    section = open_section(page)
    check_rows(section, [])
    shot(page, section, device, 'after-delete')
    page.goto(base + '/plans/demo-project')
    check_summary(page.get_by_role('button', name=re.compile('每天检查服务器健康')).last, '未设置自动执行时间')


def run(page, base, variant, device):
    page.set_default_timeout(8000)
    page.add_locator_handler(page.get_by_role('button', name='暂不开启'), lambda button: button.click())
    page.goto(base + DETAIL)
    section = open_section(page)
    if variant == 'all-off':
        data = page.request.get(base + PROJECT).json()
        assert len(data) == 1 and not data[0]['enabled']
        check_rows(section, [])
        shot(page, section, device, 'empty')
        return
    check_rows(section, ['19:00'])
    row = section.get_by_test_id('schedule-row')
    expect(row).to_contain_text('Asia/Shanghai')
    if variant == 'paused':
        expect(section.get_by_test_id('schedule-card-state')).to_contain_text('整张定时任务已暂停')
        expect(row).not_to_contain_text(re.compile('下次|已暂停'))
        shot(page, section, device, 'paused')
        page.get_by_role('button', name='切换任务状态').last.click()
        page.get_by_role('menuitem', name='运行中').click()
        expect(section.get_by_test_id('schedule-card-state')).to_have_count(0)
        check_rows(section, ['19:00'])
        expect(row).to_contain_text('下次')
        return
    expect(row).to_contain_text(re.compile(r'下次 .*19:00:00'))
    shot(page, section, device, 'list')
    edit_and_delete(page, base, section, device)


if __name__ == '__main__':
    with sync_playwright() as pw:
        browser = pw.chromium.launch()
        for device, width, height in [('desktop', 1280, 860), ('narrow', 390, 884)]:
            for variant in ['legacy-off', 'all-off', 'paused']:
                with fixture(variant) as base:
                    page = browser.new_page(viewport={'width': width, 'height': height}, timezone_id='Asia/Shanghai', locale='zh-CN')
                    try:
                        run(page, base, variant, device)
                        print('PASS', device, variant, flush=True)
                    finally:
                        page.close()
        browser.close()
