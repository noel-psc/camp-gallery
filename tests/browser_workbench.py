import os
from pathlib import Path

from playwright.sync_api import expect


def check_workbench(page, base, password):
    page.goto(base + '/admin/login')
    page.fill('#password', password)
    page.click('form button')
    expect(page.locator('h1')).to_have_text('活动工作台')
    expect(page.locator('.wb-row')).to_have_count(2)
    for width in [1360, 820, 360, 390, 430]:
        page.set_viewport_size({'width': width, 'height': 900})
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth'), width
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'workbench-{width}.png', full_page=True)

    # Exercise both creation forms, including a collision of titles and IDs.
    page.click('.wb-create a:has-text("个人创作")')
    page.fill('#new-title', '同名活动')
    page.fill('#new-deadline', '2000-01-01T12:00')
    page.click('.new-activity button')
    expect(page.locator('#activity')).to_have_value('2')
    page.click('a[href="/admin/workbench"]')
    page.click('.wb-create a:has-text("小组研学")')
    page.fill('#n-title', '同名活动')
    page.fill('#n-deadline', '2099-01-01T12:00')
    page.click('form:has([value="create"]) button')
    expect(page.locator('#hl-campaign-switch')).to_have_value('2')
    page.click('a[href="/admin/workbench"]')
    page.click('.wb-filters a:has-text("已截止")')
    expect(page.locator('#activity-2 h2')).to_have_text('同名活动')
    expect(page.locator('#campaign-2')).to_have_count(0)
    page.click('#activity-2 a:has-text("活动设置")')
    expect(page.locator('article:target h2')).to_have_text('同名活动')
    page.click('a[href="/admin/workbench"]')
    page.click('.wb-filters a:has-text("进行中")')
    expect(page.locator('#activity-2')).to_have_count(0)
    page.click('#campaign-2 a:has-text("学生名单")')
    expect(page.locator('#hl-campaign-switch')).to_have_value('2')
    page.click('a[href="/admin/workbench"]')
    page.click('.wb-filters a:has-text("已归档")')
    expect(page.locator('.wb-empty')).to_be_visible()
    page.click('.wb-empty a')
    expect(page.locator('.wb-row')).to_have_count(4)
