from base64 import b64decode
import json
from pathlib import Path

from jsonschema import validate

from playwright.sync_api import expect

from browser_exhibit import fixtures


PNG = b64decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=')


def check_upload(browser, base, password):
    schemas = json.loads((Path(__file__).parents[2] / 'docs/openapi.json').read_text())['components']['schemas']
    teacher = browser.new_page()
    teacher.goto(base + '/admin/login?next=/admin/collaborative')
    teacher.fill('#username', 'admin')
    teacher.fill('#password', password)
    teacher.click('form button')
    from browser_courses import create_student_course
    create_student_course(teacher, base)
    settings = base + '/admin/collaborative/campaigns?campaign=2'
    teacher.goto(settings)
    teacher.fill('#c-deadline', '2099-01-01T12:00')
    teacher.click('#course-limits > summary')
    teacher.fill('#l-si', '1')
    teacher.get_by_role('button', name='保存设置').click()
    teacher.goto(base + '/admin/collaborative/students?campaign=2')
    teacher.get_by_text('单独添加学生', exact=True).click()
    teacher.fill('#s-cls', '测试班')
    teacher.fill('#s-code', '001')
    teacher.fill('#s-name', '测试同学')
    teacher.get_by_role('button', name='新增学生').click()
    space = base + teacher.locator('a[href^="/m/"]').get_attribute('href')

    student = browser.new_page(has_touch=True, is_mobile=True, viewport={'width': 360, 'height': 800})
    student.set_default_timeout(5000)
    errors = []
    student.on('pageerror', lambda error: errors.append(error))
    student.goto(space)
    task = student.locator('.collaborative-space-task')
    expect(task).to_contain_text('今天的任务')
    expect(task).to_contain_text('2099年')
    expect(task.locator('a')).to_have_count(1)
    assert task.locator('a').get_attribute('href').startswith('/c/')
    for width, height in [(320, 740), (360, 800), (390, 844), (430, 932), (844, 390), (1360, 840)]:
        student.set_viewport_size({'width': width, 'height': height})
        assert student.evaluate('document.documentElement.scrollWidth <= innerWidth')
        if width < height:
            expect(student.locator('.collaborative-space-actions')).to_be_in_viewport()
    student.set_viewport_size({'width': 390, 'height': 844})
    expect(student.get_by_text('每次最多 100 个文件', exact=False)).to_have_count(1)

    sent = []

    def lose_note_response(route):
        sent.append(route.request.headers['x-upload-id'])
        if len(sent) == 2:
            # The server has saved the note, but the client never got its acknowledgement.
            receipt = route.fetch()
            assert receipt.status == 200
            validate(receipt.json(), schemas['Receipt'])
            route.abort()
        else:
            route.continue_()

    student.route('**/m/*/upload', lose_note_response)
    name, mime, data = next(item for item in fixtures(student) if item[1].startswith('video/'))
    student.set_input_files('#collaborative-work-files', {'name': name, 'mimeType': mime, 'buffer': data})
    preview = student.locator('[data-upload-files] video')
    expect(preview).to_be_visible()
    expect(preview).to_have_js_property('controls', True)
    expect(preview).to_have_js_property('autoplay', False)
    expect(preview).to_have_js_property('paused', True)
    assert preview.get_attribute('src').startswith('blob:')
    preview.evaluate('v => v.play()')
    expect(preview).to_have_js_property('paused', False)
    student.get_by_role('button', name=f'移除 {name}').click()
    expect(preview).to_have_count(0)
    student.set_input_files('#collaborative-work-files', {'name': '打不开.mp4', 'mimeType': 'video/mp4', 'buffer': b'broken'})
    expect(student.locator('[data-upload-files]')).to_contain_text('这里播不了这段视频')
    student.get_by_role('button', name='移除 打不开.mp4').click()
    expect(student.locator('[data-upload-files]')).to_be_hidden()
    assert not sent

    photo = {'name': '现场.png', 'mimeType': 'image/png', 'buffer': PNG}
    student.set_input_files('#collaborative-work-photo', photo)
    student.set_input_files('#collaborative-work-files', {**photo, 'name': '副本.png'})
    expect(student.locator('[data-collaborative-detail]')).to_contain_text('1 张图片')
    student.get_by_role('button', name='移除 副本.png').click()
    expect(student.locator('.collaborative-preview-thumb')).to_have_count(1)
    student.get_by_role('button', name='写感想').click()
    expect(student.locator('#collaborative-work-body')).to_be_focused()
    student.fill('#collaborative-work-body', '一起完成了研学记录。')
    assert student.evaluate("!window.dispatchEvent(new Event('beforeunload', {cancelable: true}))")
    student.get_by_role('button', name='交给老师').click()
    expect(student.locator('[data-collaborative-detail]')).to_contain_text('网络连接中断')
    expect(student.locator('[data-collaborative-status]')).to_contain_text('老师已收到 1 项，还有 1 项没传上去')
    expect(student.locator('[data-collaborative-preview-list]')).to_contain_text('已保存')
    expect(student.locator('[data-collaborative-retry-failed]')).to_have_text('重传感想')
    student.locator('[data-collaborative-retry-failed]').click()
    works = student.locator('.collaborative-media-item')
    expect(works).to_have_count(2)
    assert len(sent) == 3 and sent[0] != sent[1] == sent[2]
    expect(student.locator('.collaborative-flash-success')).to_contain_text('老师已收到')
    expect(works.locator('.collaborative-badge')).to_have_text(['老师已收到', '老师已收到'])
    with student.expect_download() as original:
        works.get_by_role('link', name='下载原文件').click()
    assert original.value.path().read_bytes() == PNG
    note = works.filter(has_text='一起完成了研学记录。')
    note.locator('summary').click()
    note.locator('textarea').fill('  ')
    expect(note.get_by_role('button', name='保存修改')).to_be_disabled()
    note.get_by_role('button', name='放弃修改').click()
    expect(note.locator('textarea')).to_have_value('一起完成了研学记录。')
    note.locator('textarea').fill('写下小组的研学感受。')
    note.get_by_role('button', name='保存修改').click()
    expect(works.filter(has_text='写下小组的研学感受。')).to_have_count(1)

    teacher.goto(base + '/admin/collaborative/publish?campaign=2&station=11')
    teacher.fill('#d-title', '小组作品')
    draft = teacher.locator('#collaborative-draft-form').evaluate('e => Object.fromEntries(new FormData(e))')
    draft['action'] = 'publish'
    validate(draft, schemas['Publication'])
    stale = teacher.request.post(teacher.url, form={**draft, 'draft_version': '999'}, headers={'Accept': 'application/json'}, max_redirects=0)
    assert stale.status == 409
    validate(stale.json(), schemas['Failure'])
    teacher.locator('[name=add_asset_id]').first.click()
    expect(teacher.locator('[data-draft-row]')).to_have_count(1)
    teacher.once('dialog', lambda dialog: dialog.accept())
    teacher.click('[value=publish]')
    expect(teacher.locator('[value=withdraw]')).to_be_visible()
    student.reload()
    selected = works.filter(has_text='已入选公开成果')
    published_only = student.get_by_role('checkbox', name='只看已入选的作品')
    published_only.check()
    expect(student.locator('.collaborative-media-item:visible')).to_have_count(1)
    expect(selected).to_be_visible()
    published_only.uncheck()
    expect(student.locator('.collaborative-media-item:visible')).to_have_count(2)
    selected.locator('summary').click()
    expect(selected).to_contain_text('不会改变公开版')
    student.once('dialog', lambda dialog: dialog.dismiss())
    selected.get_by_role('button', name='移除').click()
    expect(works).to_have_count(2)

    native = browser.new_page(java_script_enabled=False)
    native.goto(space)
    native.fill('#collaborative-work-body', '无脚本提交')
    with native.expect_response(lambda r: r.request.method == 'POST') as upload:
        native.get_by_role('button', name='交给老师').click()
    assert upload.value.status == 303
    assert upload.value.request.headers.get('referer', '') in ('', base + '/')
    expect(native.locator('.collaborative-note-card').filter(has_text='无脚本提交')).to_have_count(1)
    native.close()

    check_proxy(teacher, base, photo)
    teacher.goto(settings)
    teacher.fill('#c-deadline', '2000-01-01T12:00')
    teacher.get_by_role('button', name='保存设置').click()
    student.reload()
    expect(task).to_contain_text('已截止')
    expect(student.locator('form')).to_have_count(0)
    teacher.once('dialog', lambda dialog: dialog.accept())
    teacher.locator('#campaign-actions [value=archive]').click()
    expect(teacher.locator('[value=restore]')).to_be_visible()
    student.reload()
    expect(task).to_contain_text('已归档')
    expect(student.locator('form')).to_have_count(0)
    expect(works).to_have_count(3)
    teacher.goto(base + '/admin/collaborative/upload?campaign=2#teacher-student')
    expect(teacher.locator('[name=backfill_confirm]')).to_have_count(3)
    expect(teacher.locator('[name=auto_draft]')).to_have_count(0)
    proxy = teacher.locator('#teacher-student')
    proxy.locator('[name=student_id]').select_option(index=1)
    proxy.locator('[name=body]').fill('老师补录的观察记录')
    proxy.locator('[type=submit]').click()
    expect(proxy.locator('[name=backfill_confirm]')).to_be_focused()
    proxy.locator('[name=backfill_confirm]').check()
    proxy.locator('[type=submit]').click()
    teacher.wait_for_url('**/admin/collaborative/inbox?campaign=2*')
    student.reload()
    expect(works.filter(has_text='老师补录的观察记录')).to_have_count(1)
    expect(student.locator('form')).to_have_count(0)
    assert not errors, 'student page script failed'
    student.close()
    teacher.close()


def check_proxy(page, base, photo):
    page.set_viewport_size({'width': 320, 'height': 800})
    upload = base + '/admin/collaborative/upload?campaign=2'

    def take_photo(mode):
        section = page.locator('#teacher-' + mode)
        picker = section.get_by_label('拍照', exact=True)
        expect(picker).to_have_attribute('capture', 'environment')
        expect(picker).to_have_attribute('accept', 'image/*')
        expect(section.locator('input[type=file][multiple]')).to_be_visible()
        picker.set_input_files(photo)

    # The camera may return a photo before the classroom connection finishes loading the script.
    delayed = []
    page.route('**/dist/camp-upload.js*', lambda route: delayed.append(route), times=1)
    page.goto(upload, wait_until='commit')
    take_photo('student')
    delayed[0].continue_()
    page.get_by_role('button', name='移除 现场.png').click()
    student = page.locator('#collaborative-student-select')
    group = page.locator('#collaborative-target-group')
    search = page.locator('#collaborative-student-filter')
    expect(search).to_be_visible()
    expect(group).to_have_value('')
    student_id = student.locator('option[data-group-no="1"]').get_attribute('value')
    group_id = group.locator('option[data-group-no="2"]').get_attribute('value')
    search.fill('002')
    expect(student.locator('option[data-group-no]')).to_have_count(0)
    search.fill('001')
    expect(student.locator('option[data-group-no]')).to_have_count(1)

    def lock(number):
        picker = page.locator('#collaborative-group-lock')
        if not picker.is_visible():
            page.get_by_text('代传偏好', exact=True).click()
        picker.select_option(number)

    lock('2')
    expect(student.locator('option[data-group-no]')).to_have_count(0)
    expect(group).to_have_value(group_id)
    page.goto(f'{upload}&student={student_id}#teacher-student')
    expect(search).to_be_visible()
    expect(student).to_have_value(student_id)
    expect(page.locator('#teacher-student [data-upload-address]')).to_contain_text('测试同学')
    page.click('a[href="#teacher-group"]')
    expect(group).to_have_value(group_id)
    expect(search).to_be_hidden()
    lock('1')
    expect(group.locator('option:checked')).to_contain_text('第1组')
    group.select_option(group_id)
    lock('3')
    expect(group).to_have_value(group_id)
    page.goto(f'{upload}&group={group_id}#teacher-group')
    form = page.locator('#teacher-group form[data-enhanced]')
    expect(form).to_be_visible()
    expect(group).to_have_value(group_id)
    assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
    form.locator('textarea').fill('小组活动记录')
    take_photo('group')
    form.locator('[name=auto_draft]').check()
    page.click('a[href="#teacher-camp"]')
    expect(page.locator('#teacher-camp textarea')).to_have_value('')
    take_photo('camp')
    page.locator('#teacher-camp').get_by_role('button', name='移除 现场.png').click()
    expect(page.locator('a[href="#teacher-group"]')).to_contain_text('未交完')
    page.click('a[href="#teacher-group"]')
    expect(form.locator('textarea')).to_have_value('小组活动记录')

    sent = []

    def lose_receipt(route):
        sent.append(route.request.headers['x-upload-id'])
        if len(sent) == 2:
            assert route.fetch().status == 200
            route.abort()
        else:
            route.continue_()

    page.route('**/admin/collaborative/upload?campaign=2&mode=group', lose_receipt)
    form.locator('button[type=submit]').click()
    expect(form.locator('[data-collaborative-detail]')).to_contain_text('网络连接中断')
    expect(group).to_be_disabled()
    expect(form.locator('[name=auto_draft]')).to_be_disabled()
    lock('1')
    expect(group).to_have_value(group_id)
    form.locator('[data-collaborative-retry-failed]').click()
    page.wait_for_url('**/admin/collaborative/inbox?campaign=2*')
    assert len(sent) == 3 and sent[0] != sent[1] == sent[2]
