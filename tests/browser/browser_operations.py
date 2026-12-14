"""Isolated operations checks for both teacher rosters."""
import os
from pathlib import Path
from zipfile import ZipFile

from playwright.sync_api import expect


def check_operations(browser, base, password):
    page = browser.new_page(viewport={'width': 1280, 'height': 900})
    page.goto(base + '/admin/login?next=/admin/collaborative')
    page.fill('#username', 'admin')
    page.fill('#password', password)
    page.click('form button')
    page.goto(base + '/admin?activity=1')
    page.fill('#class-name', '一班')
    pasted = '学号\t姓名\n001\t小禾\n002\t小星'
    page.fill('#roster', pasted)
    page.get_by_role('button', name='预览名单').click()
    expect(page.locator('.roster-preview tr').filter(has_text='小星')).to_contain_text('002')
    page.get_by_role('button', name='返回修改').click()
    expect(page.locator('#class-name')).to_have_value('一班')
    expect(page.locator('#roster')).to_have_value(pasted)
    page.get_by_role('button', name='预览名单').click()
    page.get_by_role('button', name='确认导入名单').click()
    page.goto(base + '/admin/collaborative/students?campaign=1')
    page.select_option('#collaborative-source', '1')
    page.click('[value=prefill]')
    draft = page.input_value('#collaborative-roster-text')
    assert '001\t小禾' in draft
    page.fill('#collaborative-roster-text', '班级\t学号\t姓名\t小组号\n' + '\n'.join(line + '1' for line in draft.splitlines()))
    page.get_by_role('button', name='预览名单').click()
    expect(page.locator('.roster-preview')).to_contain_text('小星')
    page.get_by_role('button', name='确认导入名单').click()
    expect(page.locator('tbody')).to_contain_text('小禾')
    page.goto(base + '/admin/collaborative?campaign=1')
    page.click('a[title="查看本组未交名单"]:has-text("0 / 2")')
    expect(page.locator('select[name=submission]')).to_have_value('missing')
    for path in ['/admin?activity=1', '/admin/collaborative/students?campaign=1']:
        page.goto(base + path)
        for width in [390, 1280]:
            page.set_viewport_size({'width': width, 'height': 820})
            filters = page.locator('form:has(select[name=submission])')
            filters.locator('[name=submission]').select_option('missing')
            filters.locator('[name=q]').fill('小星')
            filters.get_by_text('筛选', exact=True).click()
            expect(page.locator('tbody')).to_contain_text('小星')
            expect(page.locator('tbody')).not_to_contain_text('小禾')
            assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
            with page.expect_download() as download:
                page.click('[name=format][value=csv]')
            rows = download.value.path().read_text(encoding='utf-8-sig').splitlines()
            assert len(rows) == 2 and '002,小星' in rows[1] and rows[1].endswith('未提交')
            if output := os.getenv('SMOKE_SCREENSHOTS'):
                page.screenshot(path=Path(output) / f'roster-{width}.png', full_page=True)
            with page.expect_download() as download:
                filters.get_by_role('button', name='下载学生二维码 ZIP').click()
            with ZipFile(download.value.path()) as archive:
                assert archive.namelist() == ['002小星.png']
                assert archive.read('002小星.png').startswith(b'\x89PNG\r\n\x1a\n')
            filters.get_by_text('清除筛选').click()
            expect(page.locator('tbody')).to_contain_text('小禾')
    page.set_viewport_size({'width': 360, 'height': 740})
    page.locator('tbody tr').filter(has_text='小星').get_by_text('代传', exact=True).click()
    expect(page.locator('#collaborative-student-select option:checked')).to_contain_text('002 · 小星')
    page.goto(base + '/admin/activities')
    page.click('#activity-1 .activity-settings summary')
    page.fill('#activity-deadline-1', '2099-01-01T12:00')
    page.click('form:has(#activity-deadline-1) button')
    page.goto(base + '/admin?activity=1')
    space = page.locator('tbody a[href^="/s/"]').first.get_attribute('href')
    page.goto(base + space)
    expect(page.locator('#prompt-tools, script[src*="prompts.js"]')).to_have_count(0)
    page.set_viewport_size({'width': 360, 'height': 740})
    media = page.locator('#file-drop')
    document = page.locator('.file-drop:has(#work-documents)')
    photo = {'name': '研学合影.jpg', 'mimeType': 'image/jpeg', 'buffer': b'x' * 2048}
    page.set_input_files('#work-files', [photo, {**photo, 'name': '小组合影.jpg'}])
    expect(media).to_contain_text('已选 2 个文件', timeout=1200)
    expect(media).to_contain_text('研学合影.jpg')
    expect(media).to_contain_text('4.0 KB')
    expect(media).to_contain_text('尚未上传')
    page.set_input_files('#work-documents', {**photo, 'name': '感想.docx'})
    expect(document).to_contain_text('感想.docx')
    if output := os.getenv('SMOKE_SCREENSHOTS'):
        page.locator('#upload-form').screenshot(path=Path(output) / 'selection.png')
    expect(media).to_contain_text('已选 2 个文件')
    page.set_input_files('#work-files', photo)
    expect(media).to_contain_text('已选 1 个文件')
    page.set_input_files('#work-documents', [])
    expect(document).not_to_contain_text('感想.docx')
    assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
    page.set_input_files('#work-files', {'name': 'unsupported.pdf', 'mimeType': 'application/pdf', 'buffer': b'not an image'})
    page.click('.upload-submit')
    expect(page.locator('#upload-details')).to_contain_text('暂不支持')
    page.set_input_files('#work-files', [])
    expect(media).not_to_contain_text('已选')
    page.fill('#article-text', '我的创作记录')
    page.click('.upload-submit')
    expect(page.locator('.article-text')).to_have_text('我的创作记录')
    page.close()
