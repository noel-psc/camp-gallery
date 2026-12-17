"""Interrupt a real transfer after the first acknowledged chunk, then resume it."""
from io import BytesIO
import time

from PIL import Image
from playwright.sync_api import expect


PART = 2 * 1024 * 1024
picture = BytesIO()
Image.new('RGB', (1600, 800), '#9b5448').save(picture, format='PNG', compress_level=0)
PHOTO = {'name': '研学合影.png', 'mimeType': 'image/png', 'buffer': picture.getvalue()}
thumbnail = BytesIO()
Image.new('RGB', (64, 32), '#7b6151').save(thumbnail, format='PNG')
FIRST = {'name': '第一张.png', 'mimeType': 'image/png', 'buffer': thumbnail.getvalue()}


def check_previews(page, base, image):
    urls = [entry.strip().split()[0] for entry in image.get_attribute('srcset').split(',')]
    assert len(urls) == 2
    deadline = time.monotonic() + 8
    while True:
        preview = page.request.head(base + urls[0])
        assert preview.ok
        if preview.headers['content-type'] == 'image/jpeg':
            break
        assert time.monotonic() < deadline, 'preview did not replace the original fallback'
        time.sleep(0.1)
    for url, width in zip(urls, [480, 1280]):
        response = page.request.get(base + url)
        assert response.ok and response.headers['content-type'] == 'image/jpeg'
        assert Image.open(BytesIO(response.body())).size == (width, width // 2)


def interrupted_upload(page, picker, submit, failed, *, reselect, first=None):
    offsets = []
    files = [first, PHOTO] if first else PHOTO

    def drop_second(route):
        offsets.append(int(route.request.headers['x-upload-offset']))
        if len(offsets) == 2:
            route.abort()
        else:
            route.continue_()

    page.route('**/chunks/part*', drop_second)
    page.set_input_files(picker, files)
    page.click(submit)
    expect(page.locator(failed)).to_contain_text('网络连接中断')
    assert offsets == [0, PART], offsets
    if reselect:
        page.once('dialog', lambda dialog: dialog.accept())
        page.reload()
        if first:
            expect(page.locator('.gallery .work h3')).to_have_text(first['name'])
            page.get_by_role('link', name='再交作品').click()
            expect(page.locator('#upload-form[data-enhanced]')).to_be_visible()
        page.set_input_files(picker, files)
    with page.expect_response(lambda r: '/chunks/finish' in r.url) as receipt:
        page.click(submit if reselect else '[data-collaborative-retry-failed]')
    assert receipt.value.status == 200, receipt.value.text()
    assert offsets == [0, PART, PART], offsets
    page.unroute('**/chunks/part*', drop_second)


def check_chunks(browser, base, password):
    teacher = browser.new_page()
    teacher.goto(base + '/admin/login?next=/admin/activities')
    teacher.fill('#username', 'admin')
    teacher.fill('#password', password)
    teacher.click('form button')
    teacher.fill('#activity-deadline-1', '2099-01-01T12:00')
    teacher.click('form:has(#activity-deadline-1) button')
    teacher.goto(base + '/admin?activity=1')
    teacher.fill('#class-name', '分片测试班')
    teacher.fill('#roster', '001 小禾')
    teacher.get_by_role('button', name='预览名单').click()
    teacher.get_by_role('button', name='确认导入名单').click()
    space = teacher.locator('tbody a[href^="/s/"]').first.get_attribute('href')
    student = browser.new_page(has_touch=True, is_mobile=True, viewport={'width': 390, 'height': 844})
    student.goto(base + space)
    interrupted_upload(student, '#work-files', '.upload-submit', '#upload-details', reselect=True, first=FIRST)
    expect(student.locator('.gallery .work')).to_have_count(2)
    expect(student.get_by_role('heading', name=FIRST['name'], exact=True)).to_have_count(1)
    original = student.get_by_role('link', name='查看原图：' + PHOTO['name'], exact=True)
    expect(original).to_have_count(1)
    assert student.request.get(base + original.get_attribute('href')).body() == PHOTO['buffer']
    check_previews(student, base, original.locator('img'))

    from browser_courses import create_student_course
    create_student_course(teacher, base)
    teacher.goto(base + '/admin/collaborative/campaigns?campaign=2')
    teacher.fill('#c-deadline', '2099-01-01T12:00')
    teacher.get_by_role('button', name='保存设置').click()
    teacher.goto(base + '/admin/collaborative/students?campaign=2')
    teacher.get_by_text('单独添加学生', exact=True).click()
    teacher.fill('#s-cls', '分片测试班')
    teacher.fill('#s-code', '001')
    teacher.fill('#s-name', '小禾')
    teacher.get_by_role('button', name='新增学生').click()
    student.goto(base + teacher.locator('a[href^="/m/"]').first.get_attribute('href'))
    interrupted_upload(student, '#collaborative-work-files', '[data-collaborative-upload-form] button[type=submit]',
                       '[data-collaborative-detail]', reselect=False)
    expect(student.locator('.collaborative-media-item')).to_have_count(1)
    check_previews(student, base, student.locator('.collaborative-media-item img'))
    with student.expect_download() as original:
        student.get_by_role('link', name='下载原文件').click()
    assert original.value.path().read_bytes() == PHOTO['buffer']
    student.close()

    teacher.goto(base + '/admin/collaborative/upload?campaign=2#teacher-camp')
    interrupted_upload(teacher, '#teacher-camp input[type=file][multiple]', '#teacher-camp button[type=submit]',
                       '#teacher-camp [data-collaborative-detail]', reselect=True)
    teacher.wait_for_url('**/admin/collaborative/inbox?campaign=2*')
    teacher.close()