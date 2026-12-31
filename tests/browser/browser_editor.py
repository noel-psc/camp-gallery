"""Two works through group selection, draft interruption and archived withdrawal."""
import json
import os
from pathlib import Path
import secrets

from jsonschema import validate
from playwright.sync_api import expect

from browser_exhibit import fits, picture
from teacher_nav import period_nav, sidebar


def check_editor(page, base, admin_key):
    page.set_default_timeout(7000)
    errors = []
    page.on('pageerror', lambda error: errors.append(error.message))
    page.goto(base + '/admin/login')
    page.fill('#username', 'admin')
    page.get_by_label('密码', exact=True).fill(admin_key)
    page.click('form button')
    page.wait_for_url(base + '/admin/projects')
    root = base + '/admin/collaborative/'
    upload = root + 'upload?campaign=1'
    page.goto(root + 'inbox?campaign=1')
    expect(period_nav(page).locator('[aria-current]')).to_have_text('全部作品')
    expect(page.get_by_role('combobox', name='按站点筛选')).to_be_visible()
    expect(page.locator('#editor-scope [name=student]')).to_have_count(0)
    period_nav(page).get_by_role('link', name='站点提交').click()
    page.wait_for_url(root + 'inbox?campaign=1&view=stations')
    expect(page.locator('[data-live-received]')).to_have_text('0')
    expect(page.locator('[data-live-pending]')).to_have_text('9')
    expect(page.locator('.station-collection li')).to_have_count(10)
    # A second teacher submits without a roster. Only the selected station
    # updates, with no publication until an owner approves the draft.
    sender = page.context.new_page()
    sender.set_viewport_size({'width': 320, 'height': 760})
    sender.goto(page.url)
    fits(sender)
    sender.get_by_role('link', name='提交到六盘山', exact=True).click()
    sender.get_by_role('link', name='返回站点列表').click()
    expect(sender.locator('.station-collection li')).to_have_count(10)
    sender.get_by_role('link', name='提交到六盘山', exact=True).click()
    form = sender.locator('#teacher-group form[data-enhanced]')
    expect(form.locator('option:checked')).to_have_text('第6站 六盘山 · 第6组')
    form.locator('textarea').fill('六盘山等高线观察')
    form.get_by_role('button', name='提交到本站').click()
    expect(sender.locator('#editor-results')).to_contain_text('六盘山等高线观察')
    expect(page.locator('[data-live-received]')).to_have_text('1')
    expect(page.locator('[data-live-pending]')).to_have_text('8')
    expect(page.locator('.station-collection li').filter(has_text='六盘山')).to_contain_text('已提交 1 件')
    expect(page.locator('.station-collection li').filter(has_text='静宁')).to_contain_text('待提交')
    sender.get_by_role('link', name='整理本站草稿').click()
    expect(sender.locator('[data-draft-row]')).to_have_count(1)
    sender.goto(base + '/collaborative')
    sender.goto(sender.url + '/station/5')
    expect(sender.locator('main')).not_to_contain_text('六盘山等高线观察')
    sender.close()
    page.get_by_role('link', name='提交到静宁', exact=True).click()
    target = page.locator('#teacher-group select[name=group_id]')
    expect(target.locator('option:checked')).to_have_text('第5站 静宁 · 第5组')
    expect(page.locator('#teacher-student, #group-preference-picker')).to_have_count(0)
    expect(page.locator('#teacher-group [name=auto_draft]')).to_be_checked()
    group = target.input_value()
    other = target.locator('[data-group-no="6"]').get_attribute('value')
    page.goto(f'{upload}&group={other}#teacher-group')
    expect(target.locator('option:checked')).to_have_text('第6站 六盘山 · 第6组')
    page.goto(upload + '#teacher-group')
    expect(target).to_have_value('')

    csrf = page.locator('#teacher-group [name=csrf]').input_value()
    for name, color in [('第一张', '#986445'), ('第二张', '#557461')]:
        filename, kind, data = picture(name + '.png', (240, 150), color)
        response = page.request.post(upload + '&mode=group', multipart={
            'csrf': csrf, 'request_id': secrets.token_hex(16), 'group_id': group,
            'files': {'name': filename, 'mimeType': kind, 'buffer': data},
        }, max_redirects=0)
        assert response.status == 303

    inbox = root + 'inbox?campaign=1&group=' + group + '&kind=image'
    page.goto(inbox)
    expect(page.locator('[data-live-received]')).to_have_text('2')
    expect(page.locator('[data-live-pending]')).to_have_text('7')
    expect(page.locator('[data-live-groups]')).to_have_text('0 / 9 组已发布')
    boxes = page.locator('input[name=asset_id][type=checkbox]')
    expect(boxes).to_have_count(2)
    all_items = page.locator('#collaborative-inbox-all')
    batch = page.locator('#collaborative-inbox-batch button[type=submit]')
    expect(batch).to_be_hidden()
    boxes.first.check()
    expect(all_items).to_have_js_property('indeterminate', True)
    expect(batch).to_be_enabled()
    all_items.check()
    expect(page.locator('#collaborative-inbox-count')).to_contain_text('2 条')
    expect(boxes.last).to_be_checked()
    all_items.uncheck()
    expect(boxes.first).not_to_be_checked()
    expect(batch).to_be_hidden()
    all_items.check()
    batch.click()
    expect(page.locator('.collaborative-flash-success')).to_contain_text('2 条')
    expect(page.locator('[name=kind]')).to_be_visible()
    expect(page.locator('[name=kind]')).to_have_value('image')
    expect(page.locator('select[name=group]')).to_have_value(group)

    editor = root + 'publish?campaign=1&station=6'
    page.goto(editor)
    share = page.locator('.editor-share')
    expect(share.locator('img')).to_be_hidden()
    share.get_by_text('分享给家长', exact=True).click()
    expect(share.locator('img')).to_be_visible()
    assert share.locator('a.editor-share-qr').get_attribute('href').endswith('/qr/share?campaign=1')
    share.get_by_text('分享给家长', exact=True).click()
    rows = page.locator('[data-draft-row]')
    expect(rows).to_have_count(2)
    status = page.locator('#editor-save-status')
    expect(status).to_have_text('已保存')
    title = page.locator('#d-title')
    original = title.input_value()
    title.fill('静宁的两张图')
    expect(status).to_contain_text('未保存')
    title.fill(original)
    expect(status).to_contain_text('已保存')
    covers = rows.locator('[name=cover_asset_id]')
    covers.last.check()
    expect(status).to_contain_text('未保存')
    covers.first.check()
    expect(status).to_contain_text('已保存')
    first = rows.first.locator('[name=item_asset_id]').input_value()
    rows.first.locator('[data-draft-down]').click()
    expect(rows.last.locator('[name=item_asset_id]')).to_have_value(first)
    expect(status).to_contain_text('未保存')
    rows.last.locator('[data-draft-up]').click()
    expect(status).to_contain_text('已保存')
    for width in [390, 1360]:
        page.set_viewport_size({'width': width, 'height': 844})
        fits(page)
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'editor-{width}.png')
    rows.last.locator('[data-draft-remove]').click()
    expect(rows).to_have_count(1)
    expect(status).to_contain_text('未保存')
    # Cancel a real navigation rather than asking the test driver to close
    # the tab, which disables interception of subsequent requests.
    page.once('dialog', lambda dialog: dialog.dismiss())
    with page.expect_event('dialog') as warning:
        sidebar(page).get_by_role('link', name='研学项目', exact=True).click()
    assert warning.value.type == 'beforeunload'
    assert page.url == editor
    expect(rows).to_have_count(1)
    title.fill('静宁的课堂记录')
    page.route(editor, lambda route: route.abort(), times=1)
    page.click('[value=save_draft]')
    expect(page.locator('.editor-warning')).to_contain_text('没有收到服务器确认')
    expect(title).to_have_value('静宁的课堂记录')
    expect(rows).to_have_count(1)
    schemas = json.loads((Path(__file__).parents[2] / 'docs/openapi.json').read_text())['components']['schemas']

    def verify_receipt(route):
        response = route.fetch(max_redirects=0)
        assert response.status == 200
        validate(response.json(), schemas['PublicationReceipt'])
        route.fulfill(response=response)

    page.route(editor, verify_receipt, times=1)
    page.click('[value=save_and_preview]')
    expect(page.locator('main h1')).to_have_text('静宁的课堂记录')
    expect(sidebar(page)).to_contain_text('第1期')
    expect(page.locator('.editor-preview header')).to_contain_text('静宁')
    expect(page.locator('#preview-form [name=item_asset_id]')).to_have_count(1)
    page.once('dialog', lambda dialog: dialog.dismiss())
    page.click('[value=publish]')
    expect(page.locator('[value=withdraw]')).to_have_count(0)
    page.once('dialog', lambda dialog: dialog.accept())
    page.click('[value=publish]')
    expect(page.locator('[value=withdraw]')).to_be_visible()
    page.goto(root + 'campaigns?campaign=1')
    page.once('dialog', lambda dialog: dialog.accept())
    page.click('#campaign-actions [value=archive]')
    expect(page.locator('#campaign-actions [value=restore]')).to_be_visible()
    page.goto(inbox)
    expect(boxes).to_have_count(0)
    page.goto(editor)
    expect(page.locator('#collaborative-draft-form')).to_have_count(0)
    page.once('dialog', lambda dialog: dialog.accept())
    page.click('[value=withdraw]')
    expect(page.locator('.collaborative-flash-success')).to_contain_text('已撤回')
    expect(page.locator('[value=withdraw]')).to_have_count(0)
    assert not errors, errors
