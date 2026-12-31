"""Separate teacher sessions on the same temporary classroom."""
import os
from pathlib import Path
import secrets
from playwright.sync_api import expect

from teacher_nav import period_nav, sidebar


def check_staff(browser, base, password):
    def login(name, secret):
        page = browser.new_context(viewport={'width': 390, 'height': 844}).new_page()
        page.set_default_timeout(6000)
        page.goto(base + '/admin/login')
        page.fill('#username', name)
        page.fill('#password', secret)
        page.click('form button')
        page.wait_for_url(base + '/admin/projects')
        return page

    def assign(page, action, username, search=None, kind='collaborative'):
        form = page.locator(f'#{kind}-1 form:has([name=action][value={action}])')
        form.locator('[name=username]').fill(search or username)
        if search:
            form.locator('.team-matches button').filter(has_text=username).click()
            expect(form.locator('[name=username]')).to_have_value(username)
        form.locator('button[type=submit]').click()
        expect(page.locator(f'#{kind}-1 .team-member').filter(has_text=username)).to_be_visible()

    roster = base + '/admin/collaborative/students?campaign=1'
    settings = base + '/admin/collaborative/campaigns?campaign=1'
    team = base + '/admin/team?kind=collaborative&activity_id=1'
    admin = login('admin', password)
    admin.goto(roster)
    period_nav(admin).get_by_role('link', name='设置').click()
    admin.wait_for_url(settings)
    admin.get_by_role('link', name='教师分工').click()
    admin.wait_for_url(team)
    admin.get_by_role('link', name='管理教师账号').click()
    expect(admin.locator('.team-period')).to_have_count(0)
    expect(admin.locator('form [name=username]').first).to_be_visible()
    assert admin.evaluate('document.documentElement.scrollWidth <= innerWidth')
    accounts = {name: secrets.token_hex(12) for name in ['lead', 'east', 'west', 'north', 'south', 'center']}
    for name, secret in accounts.items():
        admin.fill('.team-create [name=display_name]', '林老师' if name in ('lead', 'east') else name + '老师')
        admin.fill('.team-create [name=username]', name)
        admin.fill('.team-create [name=password]', secret)
        admin.click('.team-create button')
        expect(admin.locator(f'.team-account [data-username="{name}"]')).to_have_count(1)
    admin.click('.team-accounts summary')
    admin.fill('#account-search', '林老师')
    expect(admin.locator('.team-account:visible')).to_have_count(2)
    admin.fill('#account-search', 'EAST')
    expect(admin.locator('.team-account:visible')).to_have_count(1)
    admin.fill('.team-account:visible [name=display_name]', '许老师')
    admin.click('.team-account:visible button:has-text("保存姓名")')
    expect(admin.locator('.team-account [data-username="east"]')).to_contain_text('许老师')
    admin.goto(settings)
    admin.get_by_role('link', name='教师分工').click()
    expect(admin.locator('.team-period')).to_have_count(1)
    assign(admin, 'owner', 'lead', '林')
    expect(admin.locator('#collaborative-1 .team-member')).to_contain_text('林老师')
    owner = login('lead', accounts.pop('lead'))
    owner.click('a[href="/admin/sessions/collaborative/1"]')
    owner.get_by_role('link', name='教师管理').click()
    period_nav(owner).get_by_role('link', name='设置').click()
    owner.wait_for_url(team)
    expect(owner.get_by_role('link', name='管理教师账号')).to_have_count(0)
    expect(owner.locator('#teacher-names option[value=east]')).to_have_count(0)
    teachers = []
    for name, secret in accounts.items():
        assign(owner, 'assistant', name)
        page = login(name, secret)
        page.goto(base + '/admin/collaborative/upload?campaign=1#teacher-camp')
        form = page.locator('#teacher-camp form[data-enhanced]')
        form.locator('[name=auto_draft]').uncheck()
        form.locator('textarea').fill('小组课堂记录 ' + name)
        with page.expect_response(lambda r: r.request.method == 'POST' and r.url.endswith('upload?campaign=1&mode=camp')) as upload:
            form.locator('button[type=submit]').click()
        assert upload.value.ok
        page.wait_for_url('**/admin/collaborative/inbox?*')
        expect(page.locator('.collaborative-media-item').filter(has_text='小组课堂记录 ' + name)).to_be_visible()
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
    period_nav(owner).get_by_role('link', name='设置').click()
    first.goto(roster)
    tabs = period_nav(first)
    expect(tabs.get_by_role('link', name='小组成员')).to_be_visible()
    expect(tabs.get_by_role('link', name='设置')).to_have_count(0)
    expect(sidebar(first).get_by_role('link', name='教师团队')).to_have_count(0)
    expect(sidebar(first).get_by_role('link', name='系统运维')).to_have_count(0)
    first.keyboard.press('Escape')
    for url in [team, settings, base + '/admin/collaborative/groups?campaign=1', base + '/admin/collaborative/stations?campaign=1']:
        assert first.request.get(url, max_redirects=0).status == 403
    expect(first.locator('#live-status')).to_have_text('实时更新')
    expect(first.locator('.empty-roster')).to_contain_text('本期还没有小组成员')
    expect(first.locator('.roster-imports, .downloads')).to_have_count(0)
    member = owner.locator('#collaborative-1 .team-member').filter(has_text='east')
    member.locator('button').click()
    expect(member).to_have_count(0)
    expect(first.get_by_role('alert')).to_contain_text('登录状态或活动权限已变更')
    expect(first.locator('#classroom-list')).to_have_count(0)
    assert first.request.get(draft, max_redirects=0).status == 403
    assert teachers[-1].request.get(draft).status == 200
    admin.set_viewport_size({'width': 390, 'height': 844})
    admin.goto(base + '/admin/operations')
    admin.click('a[href="/admin/operations?tab=audit"]')
    records = admin.locator('.ops ol')
    for event in ['修改教师姓名', '指定负责人', '添加助教', '提交站点作品', '保存草稿', '发布成果', '撤回展示', '移除教师分工']:
        expect(records).to_contain_text(event)
    expect(records).not_to_contain_text('小组课堂记录')
    for width in [360, 1280]:
        admin.set_viewport_size({'width': width, 'height': 820})
        assert admin.evaluate('document.documentElement.scrollWidth <= innerWidth')
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            admin.screenshot(path=Path(output) / f'audit-{width}.png')
    admin.goto(base + '/admin/team?kind=individual&activity_id=1')
    assign(admin, 'owner', 'lead', '林', kind='individual')
    check_roster_conflicts(admin, owner, base, roster)
    print('Teacher classroom: owner, five assistants, stale draft, publish, withdraw, revocation and roster conflicts passed')


def check_source_draft(owner, roster):
    owner.goto(roster)
    source = owner.locator('#collaborative-source')
    expect(source).to_be_visible()
    expect(source).to_have_value('')
    source.select_option('1')
    owner.get_by_role('button', name='带入名单草稿').click()
    draft = owner.locator('#collaborative-roster-text')
    rows = draft.input_value().splitlines()
    assert len(rows) == 10 and all(row.endswith('\t') for row in rows)
    assert rows[0] == '一班\t000\t小川\t' and rows[-1] == '二班\tA-101\t小叶新名\t'
    boxes = owner.locator('#roster-groups input')
    expect(boxes).to_have_count(10)
    expect(boxes.first).to_have_value('')
    assert owner.evaluate('document.documentElement.scrollWidth <= innerWidth')

    def paste(column):
        boxes.first.evaluate('''(input, text) => {
            const data = new DataTransfer();
            data.setData('text/plain', text);
            input.dispatchEvent(new ClipboardEvent('paste', {clipboardData: data, bubbles: true, cancelable: true}));
        }''', column)

    paste('1\n2')
    expect(owner.locator('#roster-groups [role=alert]')).to_contain_text('未改动')
    paste('1\n0\n' + '2\n' * 8)
    expect(owner.locator('#roster-groups [role=alert]')).to_contain_text('第 2 行')
    assert draft.input_value().splitlines() == rows
    groups = ['2', '', '1', '2', '2', '1', '1', '2', '1', '2']
    paste('\r\n'.join(groups) + '\r\n')
    expect(boxes.first).to_have_value('2')
    expect(boxes.nth(1)).to_have_value('')
    expect(boxes.nth(2)).to_have_value('1')
    boxes.nth(1).fill('1')
    boxes.nth(1).press('Enter')
    expect(boxes.nth(2)).to_be_focused()
    groups[1] = '1'
    filled = [row + group for row, group in zip(rows, groups)]
    assert draft.input_value().splitlines() == filled
    expect(owner.locator('.students-table')).to_have_count(0)
    owner.get_by_role('button', name='预览名单').click()
    expect(owner.locator('.roster-preview tbody tr').first).to_contain_text('第2组')
    owner.get_by_role('button', name='返回修改').click()
    expect(boxes.nth(1)).to_have_value('1')
    assert draft.input_value().splitlines() == filled
    owner.get_by_role('link', name='放弃草稿').click()
    expect(owner.locator('.empty-roster')).to_be_visible()


def check_roster_conflicts(admin, owner, base, roster):
    individual = base + '/admin?activity=1'
    admin.goto(individual)
    admin.fill('#class-name', '一班')
    admin.fill('#roster', '000 小川\n' + '\n'.join(f'{i:03} 小叶{i}' for i in range(1, 10)))
    admin.get_by_role('button', name='预览名单').click()
    admin.get_by_role('button', name='确认导入名单').click()
    child = admin.locator('.students-table tr').filter(has_text='小叶1')
    space = child.locator('a[href^="/s/"]').first.get_attribute('href')
    owner.goto(individual)
    owner.fill('#search', '小叶')
    owner.select_option('#students [name=class]', '一班')
    owner.select_option('#students [name=submission]', 'missing')
    owner.get_by_role('button', name='筛选', exact=True).click()
    expect(owner.locator('#live-status')).to_contain_text('实时更新')
    expect(owner.locator('.students-table tbody tr')).to_have_count(9)

    # The second preview has a working HTTP connection but no live events.
    # Both must be safe even if the change comes after every image loaded.
    delayed = owner.context.new_page()
    held = []
    delayed.route(base + '/admin/live?activity=1', lambda route: held.append(route), times=1)
    delayed.goto(owner.url, wait_until='domcontentloaded')
    for page in (owner, delayed):
        expect(page.locator('.downloads [aria-expanded]')).to_have_count(1)
        page.get_by_text('导出与打印', exact=True).click()
        page.get_by_role('button', name='打印个人码').click()
        sheet = page.locator('.roster-print[data-ready=true]')
        expect(sheet.locator('figure')).to_have_count(9)
        expect(sheet.locator('figcaption').first).to_contain_text('001')
        expect(sheet).not_to_contain_text('小川')
    assert len(held) == 1
    child.get_by_text('修改信息', exact=True).click()
    admin.fill('#student-name', '小叶新名')
    admin.fill('#student-number', 'A-101')
    admin.fill('#student-class', '二班')
    admin.get_by_role('button', name='保存信息').click()
    expect(admin.locator('.students-table tr').filter(has_text='小叶新名').locator('a[href^="/s/"]').first).to_have_attribute('href', space)
    expect(owner.locator('[data-live-students]')).to_have_text('10')
    expect(owner.locator('#individual-filters strong[role=status]')).to_contain_text('请更新名单')
    expect(owner.locator('.roster-print')).to_have_count(0)
    expect(owner.locator('[name=format]')).to_be_disabled()
    expect(owner.locator('#search')).to_have_value('小叶')
    expect(owner.locator('#students [name=class]')).to_have_value('一班')
    expect(owner.locator('#students [name=submission]')).to_have_value('missing')
    with delayed.expect_response(lambda r: r.request.method == 'HEAD' and 'view=roster' in r.url) as check:
        delayed.get_by_role('button', name='打印这 9 人的二维码').click()
    assert check.value.status == 409
    expect(delayed.locator('.downloads [role=alert]')).to_contain_text('请更新名单')
    expect(delayed.locator('.roster-print')).to_have_count(0)
    held[0].abort()
    delayed.close()
    owner.get_by_role('button', name='更新名单', exact=True).click()
    expect(owner.locator('.students-table tbody tr')).to_have_count(8)
    expect(owner.locator('.students-table')).not_to_contain_text('001')

    check_source_draft(owner, roster)
    admin.goto(roster)
    admin.get_by_text('添加成员', exact=True).click()
    admin.fill('#s-cls', '一班')
    admin.fill('#s-code', '001')
    admin.fill('#s-name', '小川')
    admin.select_option('#s-grp', '1')
    admin.get_by_role('button', name='新增成员').click()
    expect(admin.locator('.students-table tbody')).to_contain_text('小川')
    owner.goto(roster + '&group=1')
    expect(owner.locator('#live-status')).to_have_text('实时更新')
    owner.locator('.student-actions summary').click()
    owner.fill('.student-edit [name=name]', '未保存的改名')
    admin.locator('.student-actions summary').click()
    admin.select_option('.student-edit [name=group_no]', '2')
    admin.click('.student-edit [value=update_student]')
    expect(owner.locator('.student-edit [role=alert]')).to_contain_text('请先更新名单')
    expect(owner.locator('.student-edit [name=name]')).to_have_value('未保存的改名')
    expect(owner.locator('.student-edit [value=update_student]')).to_be_disabled()
    owner.get_by_role('button', name='更新名单').click()
    expect(owner.locator('.students-table')).to_have_count(0)
    expect(owner.locator('.classroom-filters [name=group]')).to_have_value('1')
    owner.select_option('.classroom-filters [name=group]', '2')
    expect(owner.locator('.students-table tbody')).to_contain_text('小川')
    owner.locator('.student-actions summary').click()
    expect(owner.locator('.student-edit [name=group_no]')).to_have_value('2')
