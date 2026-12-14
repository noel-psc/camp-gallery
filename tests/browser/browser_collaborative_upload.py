from base64 import b64decode
import json
from pathlib import Path

from jsonschema import validate

from playwright.sync_api import expect


PNG = b64decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=')


def check_upload(browser, base, password):
    schemas = json.loads((Path(__file__).parents[2] / 'docs/openapi.json').read_text())['components']['schemas']
    teacher = browser.new_page()
    teacher.goto(base + '/admin/login?next=/admin/collaborative')
    teacher.fill('#username', 'admin')
    teacher.fill('#password', password)
    teacher.click('form button')
    settings = base + '/admin/collaborative/campaigns?campaign=1'
    teacher.goto(settings)
    teacher.fill('#c-deadline', '2099-01-01T12:00')
    teacher.fill('#l-si', '1')
    teacher.get_by_role('button', name='保存设置').click()
    teacher.goto(base + '/admin/collaborative/students?campaign=1')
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
    for width, height in [(360, 800), (390, 844), (430, 932), (844, 390), (1280, 840)]:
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
    photo = {'name': '现场.png', 'mimeType': 'image/png', 'buffer': PNG}
    student.set_input_files('#collaborative-work-photo', photo)
    student.set_input_files('#collaborative-work-files', {**photo, 'name': '副本.png'})
    expect(student.locator('[data-collaborative-detail]')).to_contain_text('1 张图片')
    student.get_by_role('button', name='移除 副本.png').click()
    expect(student.locator('.collaborative-preview-thumb')).to_have_count(1)
    student.get_by_role('button', name='写感想').click()
    expect(student.locator('#collaborative-work-body')).to_be_focused()
    student.fill('#collaborative-work-body', '一起完成了研学记录。')
    student.get_by_role('button', name='交给老师').click()
    expect(student.locator('[data-collaborative-detail]')).to_contain_text('网络连接中断')
    expect(student.locator('[data-collaborative-preview-list]')).to_contain_text('已保存')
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
    note.locator('textarea').fill('写下小组的研学感受。')
    note.get_by_role('button', name='保存修改').click()
    expect(works.filter(has_text='写下小组的研学感受。')).to_have_count(1)

    teacher.goto(base + '/admin/collaborative/publish?campaign=1&station=1')
    teacher.fill('#d-title', '小组作品')
    draft = teacher.locator('#collaborative-draft-form').evaluate('e => Object.fromEntries(new FormData(e))')
    draft['action'] = 'publish'
    validate(draft, schemas['Publication'])
    stale = teacher.request.post(teacher.url, form={**draft, 'draft_version': '999'}, headers={'Accept': 'application/json'}, max_redirects=0)
    assert stale.status == 409
    validate(stale.json(), schemas['Failure'])
    teacher.locator('[name=add_asset_id]').first.click()
    expect(teacher.locator('[data-draft-row]')).to_have_count(1)
    teacher.click('[value=publish]')
    expect(teacher.locator('[value=withdraw]')).to_be_visible()
    student.reload()
    selected = works.filter(has_text='已入选公开成果')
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
    assert not errors, 'student page script failed'
    student.close()
    teacher.close()
