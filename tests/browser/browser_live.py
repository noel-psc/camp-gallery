"""Live counts, stable forms and access changes across teacher and student tabs."""
from playwright.sync_api import expect


def check_live(browser, base, password):
    context = browser.new_context()
    errors, reloads = [], []

    def new_tab():
        page = context.new_page()
        page.on('pageerror', lambda error: errors.append(str(error)))
        return page

    def observe(page, path):
        page.goto(base + path)
        page.on('load', lambda *_: reloads.append(page.url))
        expect(page.locator('#live-status')).to_contain_text('实时更新')
        return page

    teacher = new_tab()
    teacher.goto(base + '/admin/login')
    teacher.fill('#username', 'admin')
    teacher.fill('#password', password)
    teacher.click('form button')
    teacher.wait_for_url(base + '/admin/projects')
    teacher.goto(base + '/admin/activities?activity=1')
    teacher.fill('#activity-deadline-1', '2099-01-01T12:00')
    teacher.get_by_role('button', name='保存设置').click()
    teacher.goto(base + '/admin/collaborative/campaigns?campaign=1')
    teacher.fill('#c-deadline', '2099-01-01T12:00')
    teacher.get_by_role('button', name='保存设置').click()

    # Lose the first subscription. Only a successful reconnect can show the import.
    individual = new_tab()
    stream = base + '/admin/live?activity=1'
    interrupted = []

    def drop_first(route):
        interrupted.append(route.request.method)
        route.abort()

    individual.route(stream, drop_first, times=1)
    observe(individual, '/admin?activity=1')
    assert interrupted == ['GET']
    expect(individual.locator('[data-live-students]')).to_have_text('0')
    teacher.goto(base + '/admin?activity=1')
    teacher.fill('#class-name', '一班')
    teacher.fill('#roster', '001 小禾\n002 小星')
    teacher.get_by_role('button', name='预览名单').click()
    expect(teacher.locator('.roster-preview')).to_contain_text('小星')
    teacher.get_by_role('button', name='确认导入名单').click()
    expect(individual.locator('[data-live-students]')).to_have_text('2')
    expect(individual.locator('[data-live-submitted]')).to_have_text('0')
    tabs = teacher.locator('nav.period-tabs')
    works = observe(new_tab(), tabs.get_by_text('作品', exact=True).get_attribute('href'))
    expect(works.locator('[data-live-works]')).to_have_text('0')
    student = browser.new_page()
    student.on('pageerror', lambda error: errors.append(str(error)))
    student.goto(base + teacher.locator('tbody a[href^="/s/"]').first.get_attribute('href'))
    student.fill('#article-text', '我的活动记录')
    student.click('.upload-submit')
    expect(student.locator('.article-text')).to_have_text('我的活动记录')
    expect(individual.locator('[data-live-submitted]')).to_have_text('1')
    expect(works.locator('[data-live-works]')).to_have_text('1')
    works.close()

    group_path = '/admin/collaborative/students?campaign=1'
    teacher.goto(base + group_path)
    teacher.get_by_text('单独添加学生', exact=True).click()
    teacher.fill('#s-cls', '一班')
    teacher.fill('#s-code', '001')
    teacher.fill('#s-name', '小禾')
    teacher.select_option('#s-grp', '1')
    teacher.get_by_role('button', name='新增学生').click()
    expect(teacher.locator('.students-table tbody')).to_contain_text('小禾')
    roster = observe(new_tab(), group_path)
    groups = roster.locator('.classroom-filters [name=group]')
    expect(groups.locator('option[value="1"]')).to_contain_text('已交 0/1')
    groups.select_option('1')
    roster.locator('.state-tabs button').filter(has_text='未交').click()
    selected = roster.locator('.state-tabs [aria-pressed=true]')
    expect(selected).to_have_text('未交 1')
    inbox = observe(new_tab(), tabs.get_by_text('作品', exact=True).get_attribute('href'))
    editor = observe(new_tab(), tabs.get_by_text('展示', exact=True).get_attribute('href'))
    stations = inbox.locator('select[name=station]')
    objects = editor.locator('.editor-switch [name=station]')
    published = editor.locator('[data-live-groups]')
    expect(published).to_have_text('0 / 9 组已发布')
    expect(stations).to_be_hidden()
    inbox.get_by_text('筛选作品', exact=True).click()
    stations.select_option('1')
    expect(stations.locator('option:checked')).to_contain_text('0 件')
    editor.fill('#d-title', '尚未保存的标题')
    teacher.locator('.student-actions summary').click()
    teacher.locator('.student-edit [name=name]').fill('小禾同学')
    student.goto(base + teacher.locator('a[href^="/m/"]').first.get_attribute('href'))
    student.get_by_role('button', name='写感想').click()
    student.fill('#collaborative-work-body', '从第一站出发。')
    student.get_by_role('button', name='交给老师').click()
    expect(student.locator('.collaborative-flash-success')).to_contain_text('老师已收到')
    expect(stations.locator('option:checked')).to_contain_text('1 件')
    expect(inbox.locator('#editor-refresh')).to_be_visible()
    expect(objects.locator('option[value="1"]')).to_contain_text('1 件')
    expect(teacher.locator('.students-table tbody')).to_contain_text('已交 1 件')
    expect(teacher.locator('.student-edit [name=name]')).to_have_value('小禾同学')
    expect(groups.locator('option[value="1"]')).to_contain_text('已交 1/1')
    expect(selected).to_have_text('未交 0')
    expect(roster.locator('.students-table tbody')).to_contain_text('小禾')
    expect(roster.locator('[name=format]')).to_be_disabled()
    roster.get_by_role('button', name='更新名单').click()
    expect(roster.locator('.students-table')).to_have_count(0)
    expect(roster.locator('.empty-roster')).to_be_visible()

    # Changing a student's group moves personal work, not the teacher's filters.
    roster.get_by_role('button', name='清除筛选').click()
    expect(roster.locator('.students-table tbody')).to_contain_text('小禾')
    teacher.select_option('.student-edit [name=group_no]', '2')
    teacher.click('.student-edit [value=update_student]')
    expect(roster.locator('.students-table tbody')).to_contain_text('小禾同学')
    expect(groups.locator('option[value="2"]')).to_contain_text('已交 1/1')
    expect(stations).to_have_value('1')
    expect(stations.locator('option:checked')).to_contain_text('0 件')
    expect(stations.locator('option[value="2"]')).to_contain_text('1 件')
    tabs.get_by_text('作品', exact=True).click()
    teacher.get_by_role('link', name='教师代传', exact=True).click()
    teacher.get_by_role('link', name='全营上传').click()
    teacher.fill('#teacher-camp textarea', '全营合影说明')
    teacher.click('#teacher-camp button[type=submit]')
    expect(teacher.locator('#editor-results')).to_contain_text('全营合影说明')
    for selector in (stations, objects):
        expect(selector.locator('option[value="10"]')).to_contain_text('1 件')
    expect(groups.locator('option[value="2"]')).to_contain_text('已交 1/1')

    tabs.get_by_text('展示', exact=True).click()
    teacher.select_option('.editor-switch [name=station]', '2')
    teacher.click('.editor-switch button')
    teacher.fill('#d-title', '第二组的研学记录')
    teacher.fill('#d-sum', '小组共同整理')
    teacher.on('dialog', lambda dialog: dialog.accept())
    second = objects.locator('option[value="2"]')
    teacher.click('[value=publish]')
    expect(teacher.locator('#editor-public')).to_contain_text('第1版')
    expect(second).to_contain_text('第1版')
    expect(published).to_have_text('1 / 9 组已发布')
    teacher.fill('#d-sum', '补充学习感想')
    teacher.click('[value=publish]')
    expect(teacher.locator('#editor-public')).to_contain_text('第2版')
    expect(second).to_contain_text('第2版')
    teacher.click('[value=withdraw]')
    expect(teacher.locator('[value=withdraw]')).to_have_count(0)
    expect(second).to_contain_text('未发布')
    expect(published).to_have_text('0 / 9 组已发布')
    expect(objects).to_have_value('1')
    expect(editor.locator('#d-title')).to_have_value('尚未保存的标题')
    expect(individual.locator('[data-live-students]')).to_have_text('2')
    expect(individual.locator('[data-live-submitted]')).to_have_text('1')

    # This tab has private student links but no connected stream to receive logout.
    # A rejected reconnect must remove them just like an in-stream access event.
    tabs.get_by_text('设置', exact=True).click()
    offline = new_tab()
    held = []
    offline.route(stream, lambda route: held.append(route), times=1)
    offline.goto(base + '/admin?activity=1', wait_until='domcontentloaded')
    expect(offline.locator('.students-table tbody')).to_contain_text('小禾')
    teacher.click('#teacher-menu-toggle')
    teacher.get_by_role('button', name='退出', exact=True).click()
    teacher.wait_for_url(base + '/admin/login')
    assert len(held) == 1
    held[0].abort()
    for page in (individual, inbox, editor, roster, offline):
        alert = page.get_by_role('alert')
        expect(alert).to_contain_text('登录状态或活动权限已变更')
        expect(alert.get_by_role('link')).to_have_attribute('href', '/admin/projects')
        expect(page.locator('#classroom-list, .students-table, .editor, #live-status')).to_have_count(0)
    assert not reloads, f'live updates reloaded teacher tabs: {reloads}'
    assert not errors, errors
    student.close()
    context.close()
