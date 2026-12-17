"""Separate teacher sessions on the same temporary classroom."""
import os
from pathlib import Path
import secrets
from playwright.sync_api import expect


def check_staff(browser, base, password):
    def login(name, secret):
        page = browser.new_page(viewport={'width': 390, 'height': 844})
        page.set_default_timeout(6000)
        page.goto(base + '/admin/login')
        page.fill('#username', name)
        page.fill('#password', secret)
        page.click('form button')
        page.wait_for_url(base + '/admin/workbench')
        return page

    def assign(page, action, username, search=None):
        form = page.locator(f'#collaborative-1 form:has([name=action][value={action}])')
        form.locator('[name=username]').fill(search or username)
        if search:
            form.locator('.team-matches button').filter(has_text=username).click()
            expect(form.locator('[name=username]')).to_have_value(username)
        form.locator('button[type=submit]').click()
        expect(page.locator('#collaborative-1 .team-member').filter(has_text=username)).to_be_visible()

    admin = login('admin', password)
    admin.goto(base + '/admin/team')
    expect(admin.locator('form [name=username]').first).to_be_visible()
    assert admin.evaluate('document.documentElement.scrollWidth <= innerWidth')
    accounts = {name: secrets.token_hex(12) for name in ['lead', 'east', 'west', 'north', 'south', 'center']}
    for name, secret in accounts.items():
        admin.fill('.team-create [name=display_name]', '林老师' if name in ('lead', 'east') else name + '老师')
        admin.fill('.team-create [name=username]', name)
        admin.fill('.team-create [name=password]', secret)
        admin.click('.team-create button')
        expect(admin.locator(f'#teacher-names option[value={name}]')).to_have_count(1)
    admin.click('.team-accounts summary')
    admin.fill('#account-search', '林老师')
    expect(admin.locator('.team-account:visible')).to_have_count(2)
    admin.fill('#account-search', 'EAST')
    expect(admin.locator('.team-account:visible')).to_have_count(1)
    admin.fill('.team-account:visible [name=display_name]', '许老师')
    admin.click('.team-account:visible button:has-text("保存姓名")')
    expect(admin.locator('#teacher-names option[value=east]')).to_contain_text('许老师')
    assign(admin, 'owner', 'lead', '林')
    expect(admin.locator('#collaborative-1 .team-member')).to_contain_text('林老师')
    owner = login('lead', accounts.pop('lead'))
    owner.goto(base + '/admin/team')
    expect(owner.locator('#teacher-names option[value=east]')).to_have_count(0)
    teachers = []
    for name, secret in accounts.items():
        assign(owner, 'assistant', name)
        page = login(name, secret)
        page.goto(base + '/admin/collaborative/upload?campaign=1#teacher-camp')
        page.fill('#teacher-camp textarea', '小组课堂记录 ' + name)
        page.click('#teacher-camp button[type=submit]')
        expect(page.locator('body')).to_contain_text('小组课堂记录 ' + name)
        teachers.append(page)

    if output := os.getenv('SMOKE_SCREENSHOTS'):
        owner.screenshot(path=Path(output) / 'team-mobile.png', full_page=True)
        admin.set_viewport_size({'width': 1360, 'height': 900})
        admin.reload()
        admin.screenshot(path=Path(output) / 'team-desktop.png', full_page=True)
    draft = base + '/admin/collaborative/publish?campaign=1&station=10'
    for page in teachers:
        page.goto(draft)
        expect(page.locator('[value=publish]')).to_have_count(0)
        expect(page.locator('[name=add_asset_id]')).to_have_count(5)
    first, second = teachers[:2]
    first.fill('#d-title', '永坪课堂记录')
    first.locator('[name=add_asset_id]').first.click()
    expect(first.locator('[data-draft-row]')).to_have_count(1)
    second.fill('#d-title', '过期草稿')
    with second.expect_response(lambda r: r.request.method == 'POST' and r.url == draft) as response:
        second.click('[value=save_draft]')
    assert response.value.status == 409
    expect(second.locator('.editor-warning[role=alert]')).to_contain_text('本次操作未生效')
    expect(second.locator('#d-title')).to_have_value('过期草稿')
    owner.goto(draft)
    expect(owner.locator('#d-title')).to_have_value('永坪课堂记录')
    owner.once('dialog', lambda dialog: dialog.accept())
    owner.click('[value=publish]')
    expect(owner.locator('[value=withdraw]')).to_be_visible()
    owner.on('dialog', lambda dialog: dialog.accept())
    owner.click('[value=withdraw]')
    expect(owner.locator('[value=withdraw]')).to_have_count(0)
    owner.goto(base + '/admin/team')
    first.goto(base + '/admin/collaborative/students?campaign=1')
    expect(first.locator('#live-status')).to_have_text('实时更新')
    expect(first.locator('.empty-roster')).to_contain_text('请联系负责人导入名单')
    expect(first.locator('.roster-imports, .downloads')).to_have_count(0)
    member = owner.locator('#collaborative-1 .team-member').filter(has_text='east')
    member.locator('button').click()
    expect(member).to_have_count(0)
    expect(first.get_by_role('alert')).to_contain_text('登录状态或活动权限已变更')
    expect(first.locator('#classroom-list')).to_have_count(0)
    assert first.request.get(draft, max_redirects=0).status == 403
    assert teachers[-1].request.get(draft).status == 200
    admin.set_viewport_size({'width': 390, 'height': 844})
    admin.click('#teacher-menu-toggle')
    admin.click('a[href="/admin/operations"]')
    admin.click('a[href="/admin/operations?tab=audit"]')
    records = admin.locator('.ops ol')
    for event in ['修改教师姓名', '指定负责人', '添加助教', '教师代传素材', '保存草稿', '发布成果', '撤回展示', '移除教师分工']:
        expect(records).to_contain_text(event)
    expect(records).not_to_contain_text('小组课堂记录')
    for width in [360, 1280]:
        admin.set_viewport_size({'width': width, 'height': 820})
        assert admin.evaluate('document.documentElement.scrollWidth <= innerWidth')
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            admin.screenshot(path=Path(output) / f'audit-{width}.png')
    print('Teacher classroom: owner, five assistants, stale draft, publish, withdraw, revocation passed')
