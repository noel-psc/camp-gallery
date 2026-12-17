"""Queued ZIP export coverage through the teacher download center."""
import os
from pathlib import Path
from zipfile import ZipFile

from playwright.sync_api import expect


def check_exports(browser, base, password):
    page = browser.new_page(viewport={'width': 360, 'height': 800})
    page.goto(base + '/admin/login')
    page.fill('#username', 'admin')
    page.fill('#password', password)
    page.click('form button')
    expect(page.locator('h1')).to_have_text('活动工作台')
    page.click('#activity-1 a:has-text("学生名单")')
    page.fill('#class-name', '一班')
    page.fill('#roster', '001 小禾')
    page.get_by_role('button', name='预览名单').click()
    expect(page.locator('.roster-preview')).to_contain_text('小禾')
    assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
    page.get_by_role('button', name='确认导入名单').click()
    expect(page.locator('tbody')).to_contain_text('小禾')
    page.goto(base + '/admin/collaborative/upload?campaign=1#teacher-camp')
    page.fill('#teacher-camp [name=title]', '全营课堂笔记')
    page.fill('#teacher-camp textarea', '共同记录这次研学。')
    page.click('#teacher-camp button[type=submit]')
    expect(page.locator('.collaborative-media-item')).to_contain_text('全营课堂笔记')

    for period, label, manifest, text in [
        ('activity-1', '个人创作 #1', '作品清单.csv', '小禾'),
        ('campaign-1', '小组研学 #1', '素材与成果关联清单.csv', '全营课堂笔记'),
    ]:
        page.goto(base + '/admin/workbench')
        page.click(f'#{period} a:has-text("进入本期")')
        page.click(f'#{period} button:has-text("导出资料")')
        assert page.url.endswith('#desk-export')
        link = page.locator('#desk-export a:has-text("下载 ZIP")')
        expect(link).to_be_visible(timeout=15000)
        with page.expect_download() as download:
            link.click()
        with ZipFile(download.value.path()) as archive:
            assert archive.testzip() is None
            assert text in archive.read(manifest).decode('utf-8-sig')
            assert ('学生名单.csv' in archive.namelist()) == (period == 'campaign-1')
        page.click('#desk-export a:has-text("下载中心")')
        row = page.locator('.exports li').filter(has_text=label)
        expect(row.get_by_text('下载 ZIP')).to_be_visible()

    page.get_by_role('button', name='需重新导出').click()
    expect(page.locator('.exports')).to_contain_text('没有符合条件的导出记录')
    page.get_by_role('button', name='可下载').click()
    for label in ('个人创作 #1', '小组研学 #1'):
        expect(page.locator('.exports li').filter(has_text=label).get_by_text('下载 ZIP')).to_be_visible()

    for width in [360, 1280]:
        page.set_viewport_size({'width': width, 'height': 820})
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
        assert page.locator('.exports .page-heading > a').evaluate('''a => {
            const range = document.createRange();
            range.selectNodeContents(a);
            return range.getClientRects().length === 1;
        }''')
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'exports-{width}.png', full_page=True)
    page.goto(base + '/admin/operations?tab=audit')
    page.get_by_role('searchbox').fill('申请导出资料')
    page.get_by_role('combobox', name='按类型筛选').select_option('collaborative')
    expect(page.locator('.ops li:visible')).to_have_count(1)
    expect(page.locator('.ops li:visible')).to_contain_text('小组研学 #1')
    page.get_by_role('button', name='清除筛选').click()
    expect(page.locator('.ops li').filter(has_text='个人创作 #1').filter(has_text='申请导出资料')).to_be_visible()
    page.close()
