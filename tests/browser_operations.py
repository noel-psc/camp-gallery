"""Isolated operations checks for both teacher rosters."""
from playwright.sync_api import expect


def check_operations(browser, base, password):
    page = browser.new_page(viewport={'width': 1280, 'height': 900})
    page.goto(base + '/admin/login?next=/admin/hl')
    page.fill('#password', password)
    page.click('form button')
    page.goto(base + '/admin?activity=1')
    page.fill('#class-name', '一班')
    page.fill('#roster', '001 小禾\n002 小星')
    page.click('form:has(#roster) button')
    page.goto(base + '/admin/hl/students?campaign=1')
    page.select_option('#hl-source', '1')
    page.click('[value=prefill]')
    draft = page.input_value('#hl-roster-text')
    assert '001\t小禾' in draft
    page.fill('#hl-roster-text', '\n'.join(line + '1' for line in draft.splitlines()))
    page.click('[value=preview]')
    page.click('[value=commit]')
    expect(page.locator('tbody')).to_contain_text('小禾')
    page.goto(base + '/admin/hl?campaign=1')
    page.click('a[title="查看本组未交名单"]:has-text("0 / 2")')
    expect(page.locator('select[name=submission]')).to_have_value('missing')
    for path in ['/admin?activity=1', '/admin/hl/students?campaign=1']:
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
    page.close()
