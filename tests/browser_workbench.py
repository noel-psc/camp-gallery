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
    expect(page.locator('#project-form [name=kind]')).to_have_value('collaborative')
    page.fill('#project-form [name=title]', '同名活动')
    page.fill('#project-form [name=groups]', '2')
    page.fill('#project-form [name=stations]', '5')
    page.click('#project-form button')
    form = page.locator('#session-form')
    expect(form.locator('[name=groups]')).to_have_value('2')
    form.locator('[name=title]').fill('同名活动')
    form.locator('[name=school]').fill('示例小学')
    form.locator('[name=held_on]').fill('2027-01-15')
    form.locator('[name=capacity]').fill('24')
    form.locator('[name=deadline]').fill('2099-01-01T12:00')
    form.locator('button').click()
    expect(page.locator('.period-line')).to_have_count(1)
    page.click('a[href="/admin/workbench"]')
    page.click('.wb-filters a:has-text("已截止")')
    expect(page.locator('#activity-2 h2')).to_have_text('同名活动')
    expect(page.locator('#campaign-2')).to_have_count(0)
    page.click('#activity-2 a:has-text("活动设置")')
    expect(page.locator('article:target h2')).to_have_text('同名活动')
    page.click('a[href="/admin/workbench"]')
    page.click('.wb-filters a:has-text("进行中")')
    expect(page.locator('#activity-2')).to_have_count(0)
    expect(page.locator('#campaign-2 [data-live-groups]')).to_have_text('已发布 0 / 2 组')
    page.click('#campaign-2 a:has-text("学生名单")')
    expect(page.locator('#collaborative-campaign-switch')).to_have_value('2')
    page.click('a[href="/admin/workbench"]')
    page.click('.wb-filters a:has-text("已归档")')
    expect(page.locator('.wb-empty')).to_be_visible()
    page.click('.wb-empty a')
    expect(page.locator('.wb-row')).to_have_count(4)

    page.click('.wb-create a[href="/admin/projects"]')
    page.fill('#project-form [name=title]', '纸艺体验课')
    page.fill('#project-form [name=task]', '设计一张书签')
    page.click('#project-form button')
    expect(page.locator('h1')).to_have_text('纸艺体验课')
    for period in (1, 2):
        form = page.locator('#session-form')
        expect(form.locator('h2')).to_have_text(f'开设第{period}期')
        form.locator('[name=school]').fill('示例小学')
        form.locator('[name=held_on]').fill(f'2027-0{period}-15')
        form.locator('[name=capacity]').fill('81')
        form.locator('[name=deadline]').fill('2099-01-01T12:00')

        form.locator('button').click()
        expect(page.locator('.period-line')).to_have_count(period)
    expect(page.locator('.project-layout')).to_contain_text('共 2 期，已登记 1 所学校')
    expect(page.get_by_role('link', name='编辑本期网页')).to_have_count(0)
    expect(page.get_by_label('本期网页')).to_have_count(0)
    for width in (360, 1280):
        page.set_viewport_size({'width': width, 'height': 900})
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'projects-{width}.png', full_page=True)
    page.get_by_role('link', name='项目资料').click()
    expect(page.locator('h1')).to_contain_text('共享资料')
    page.select_option('#material-category', 'map')
    page.set_input_files('#material-file', {'name': '路线.geojson', 'mimeType': 'application/geo+json',
                                          'buffer': b'{"type":"FeatureCollection","features":[]}'})
    page.click('.materials-upload button')
    expect(page.locator('.materials')).to_contain_text('路线.geojson')
