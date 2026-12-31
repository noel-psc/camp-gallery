"""Export each period's ZIP from its works page and check the contents."""
import os
from pathlib import Path
from zipfile import ZipFile

from playwright.sync_api import expect

from teacher_nav import back_to_projects, period_nav


def check_exports(browser, base, password):
    page = browser.new_page(viewport={'width': 360, 'height': 800})
    page.goto(base + '/admin/login')
    page.fill('#username', 'admin')
    page.fill('#password', password)
    page.click('form button')
    page.wait_for_url(base + '/admin/projects')
    page.click('a[href="/admin/sessions/individual/1"]')
    page.get_by_role('link', name='教师管理').click()
    page.fill('#class-name', '一班')
    page.fill('#roster', '001 小禾')
    page.get_by_role('button', name='预览名单').click()
    expect(page.locator('.roster-preview')).to_contain_text('小禾')
    assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
    page.get_by_role('button', name='确认导入名单').click()
    expect(page.locator('tbody')).to_contain_text('小禾')

    history = page.get_by_role('link', name='下载记录')
    rows = page.locator('.exports li')
    for scope, manifest, text in [
        ('activity', '作品清单.csv', '小禾'),
        ('campaign', '素材与成果关联清单.csv', '全营课堂笔记'),
    ]:
        if scope == 'campaign':
            back_to_projects(page)
            page.click('a[href="/admin/sessions/collaborative/1"]')
            page.get_by_role('link', name='教师管理').click()
            page.wait_for_url(base + '/admin/collaborative/inbox?campaign=1&view=stations')
            page.get_by_role('link', name='提交到永坪').click()
            page.fill('#teacher-camp [name=title]', text)
            page.fill('#teacher-camp textarea', '共同记录这次研学。')
            page.click('#teacher-camp button[type=submit]')
            expect(page.locator('.collaborative-media-item')).to_contain_text(text)
        else:
            period_nav(page).get_by_role('link', name='作品', exact=True).click()
        history.click()
        path = f'/admin/exports?{scope}=1'
        page.wait_for_url(base + path)
        expect(page.locator('.exports h1')).to_have_text('本期下载记录')
        expect(rows).to_have_count(0)
        page.get_by_role('button', name='导出资料').click()
        page.wait_for_url(base + path + '#export-*')
        expect(rows).to_have_count(1)
        expect(rows).to_have_attribute('id', page.url.partition('#')[2])
        link = rows.get_by_role('link', name='下载 ZIP')
        expect(link).to_be_visible(timeout=15000)
        file_url = link.get_attribute('href')
        with page.expect_download() as download:
            link.click()
        with ZipFile(download.value.path()) as archive:
            assert archive.testzip() is None
            assert text in archive.read(manifest).decode('utf-8-sig')
            assert ('学生名单.csv' in archive.namelist()) == (scope == 'campaign')
        period_nav(page).get_by_role('link', name='全部作品' if scope == 'campaign' else '作品', exact=True).click()
        history.click()
        expect(rows).to_have_count(1)
        expect(link).to_have_attribute('href', file_url)
        expect(page.get_by_role('button', name='重新导出')).to_be_visible()

    for width in [360, 1280]:
        page.set_viewport_size({'width': width, 'height': 820})
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
        assert page.locator('.exports .page-heading button').evaluate('''button => {
            const range = document.createRange();
            range.selectNodeContents(button);
            return range.getClientRects().length === 1;
        }''')
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'exports-{width}.png', full_page=True)
    page.goto(base + '/admin/operations')
    page.click('a[href="/admin/operations?tab=audit"]')
    page.get_by_role('searchbox').fill('申请导出资料')
    page.get_by_role('combobox', name='按类型筛选').select_option('collaborative')
    expect(page.locator('.ops li:visible')).to_have_count(1)
    expect(page.locator('.ops li:visible')).to_contain_text('小组研学 #1')
    page.get_by_role('button', name='清除筛选').click()
    expect(page.locator('.ops li').filter(has_text='个人创作 #1').filter(has_text='申请导出资料')).to_be_visible()
    page.close()
