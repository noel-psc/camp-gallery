const assert = require('node:assert/strict');
const { before, test } = require('node:test');

let createSubmission, mediaKind, summary, transfer;
before(async () => {
  ({ createSubmission, mediaKind, summary } = await import('../../frontend/personal-upload.ts'));
  ({ transfer } = await import('../../frontend/camp-upload-transport.ts'));
});

const limits = { maxFiles: 100, maxUploadMB: 200, maxChars: 20000, timeoutMs: 66000, formats: ['.png', '.jpg', '.mp4', '.docx'] };
const student = { url: '/s/first', csrf: 'form-value', requestId: 'initial-request-id' };
const fields = { title: '参观日记', number: '003' };
const success = { ok: true, redirect: 'https://untrusted.example' };
const photo = name => new File(['image'], name);
const lost = new Error('没有收到保存结果，请重试。');

function setup(reply, overrides = {}, destination = student) {
  const calls = [];
  const queue = createSubmission(destination, { ...limits, ...overrides }, async (url, data, timeout, progress) => {
    const name = data.get('files')?.name || '正文';
    const call = { url, timeout, data, name, id: data.get('request_id') };
    calls.push(call);
    return reply(call, calls.length, progress);
  });
  return { queue, calls };
}

test('only an acknowledged save navigates, never a duplicate click, all-bytes-sent or the server-supplied URL', async () => {
  let finish, report;
  const { queue, calls } = setup((_, __, progress) => new Promise(resolve => { finish = resolve; report = progress; }));
  queue.choose('work-files', [photo('照片.PNG')]);
  assert.equal(summary(queue.snapshot()).action, '交照片');
  const pending = queue.submit(fields);
  queue.remove(queue.snapshot().files[0].key);
  queue.write('不能改变传输中的内容');
  queue.drop([photo('other.png')]);
  await queue.submit(fields);
  assert.equal(calls.length, 1);
  const { url, timeout, data, id } = calls[0];
  assert.equal(url, student.url);
  assert.equal(timeout, limits.timeoutMs);
  assert.match(id, /^[A-Za-z0-9_-]{8,100}$/);
  assert.equal([...data.keys()][0], 'csrf');
  assert.equal(data.get('csrf'), student.csrf);
  assert.equal(data.get('student_number'), '003');
  assert.equal(data.get('title'), fields.title);
  assert.deepEqual(data.getAll('files').map(file => file.name), ['照片.PNG']);
  assert.equal(data.has('article'), false);
  report(null, '已发送 2.0 KB');
  assert.equal(queue.snapshot().progress.percent, null);
  report(25, '1.0 MB / 4.0 MB');
  assert.equal(queue.snapshot().progress.percent, 25);
  assert.equal(queue.snapshot().progress.detail, '1.0 MB / 4.0 MB');
  report(100, '传输完成，正在保存…');
  assert.equal(queue.snapshot().complete, false);
  assert.equal(queue.snapshot().files[0].state, 'sending');
  finish(success);
  assert.equal(await pending, student.url);
  assert.equal(queue.snapshot().complete, true);
  assert.match(summary(queue.snapshot()).status, /老师已收到/);
  await queue.submit(fields);
  assert.equal(calls.length, 1);
});

test('a lost receipt in the middle of three photos retries exactly that photo with its original ID', async () => {
  const { queue, calls } = setup((_, i) => { if (i === 2) throw lost; return success; });
  queue.choose('work-files', ['1.jpg', '2.png', '3.jpg'].map(photo));
  assert.equal(await queue.submit(fields), undefined);
  const batch = queue.snapshot();
  assert.deepEqual(batch.files.map(item => item.state), ['saved', 'failed', 'saved']);
  assert.equal(summary(batch).status, '交了 2 张，还有 1 张没传上去');
  assert.equal(summary(batch).action, '重传这张');
  assert.equal(new Set(calls.map(call => call.id)).size, 3);
  assert.equal(await queue.submit(fields), student.url);
  assert.deepEqual(calls.map(call => call.name), ['1.jpg', '2.png', '3.jpg', '2.png']);
  assert.equal(calls[1].id, calls[3].id);
});

function browserStorage(t) {
  const original = globalThis.window;
  t.after(() => {
    if (original === undefined) delete globalThis.window; else globalThis.window = original;
  });
  const entries = new Map();
  globalThis.window = { crypto: globalThis.crypto, Blob, localStorage: {
    getItem: key => entries.get(key) ?? null,
    setItem: (key, value) => entries.set(key, value),
    removeItem: key => entries.delete(key),
  } };
  return entries;
}

test('reselecting the interrupted batch after reload skips confirmed works and reuses the lost receipt only until completion', async t => {
  const entries = browserStorage(t);
  const body = '私人的参观感想';
  const select = queue => {
    queue.choose('work-files', [new File(['private-image'], '合影.png'), photo('日记.jpg')]);
    queue.write(body);
  };
  const original = setup((_, i) => { if (i === 2) throw lost; return success; });
  select(original.queue);
  await original.queue.submit(fields);
  assert.deepEqual(original.calls.map(c => c.name), ['合影.png', '日记.jpg', '正文']);
  const stored = JSON.stringify([...entries]);
  for (const value of [student.url, student.csrf, fields.title, 'private-image', '合影.png', '日记.jpg', body]) {
    assert.ok(!stored.includes(value));
  }

  const next = setup(() => success, {}, { ...student, requestId: 'reloaded-form', csrf: 'fresh', registeredNumber: fields.number });
  select(next.queue);
  assert.equal(await next.queue.submit({ ...fields, number: '' }), student.url);
  assert.deepEqual(next.calls.map(c => c.name), ['日记.jpg']);
  assert.equal(next.calls[0].id, original.calls[1].id);
  assert.equal(next.calls[0].data.get('csrf'), 'fresh');
  assert.equal(entries.size, 0);

  const again = setup(() => success, {}, { ...student, requestId: 'intentional-repeat' });
  select(again.queue);
  await again.queue.submit(fields);
  assert.deepEqual(again.calls.map(c => c.name), ['合影.png', '日记.jpg', '正文']);
  assert.ok(again.calls.every(c => !original.calls.some(previous => c.id === previous.id)));
});

test('unfinished receipts are scoped to the student, fields and ordered file bytes and expire after one day', async t => {
  browserStorage(t);
  const files = () => ['1.png', '2.png'].map(photo);
  const first = setup((_, i) => { if (i === 2) throw lost; return success; });
  first.queue.drop(files());
  await first.queue.submit(fields);
  async function fresh(target, values, selection) {
    const next = setup(() => success, {}, { ...target, requestId: 'other-form' });
    next.queue.drop(selection);
    await next.queue.submit(values);
    assert.deepEqual(next.calls.map(c => c.name), selection.map(f => f.name));
    assert.ok(next.calls.every(c => !first.calls.some(previous => c.id === previous.id)));
  }
  await fresh({ ...student, url: '/s/second' }, fields, files());
  await fresh(student, { ...fields, number: '004' }, files());
  await fresh(student, { ...fields, title: '新名称' }, files());
  await fresh(student, fields, files().reverse());
  await fresh(student, fields, [new File(['other'], '1.png'), photo('2.png')]);

  const now = Date.now;
  t.after(() => { Date.now = now; });
  Date.now = () => now() + 86400001;
  await fresh(student, fields, files());
});

test('blocked browser storage keeps the current page retryable without resending an acknowledged file', async t => {
  browserStorage(t);
  globalThis.window.localStorage.setItem = () => { throw new DOMException('QuotaExceededError'); };
  const { queue, calls } = setup((_, i) => { if (i === 2) throw lost; return success; });
  queue.drop(['1.png', '2.png'].map(photo));
  await queue.submit(fields);
  assert.equal(await queue.submit(fields), student.url);
  assert.deepEqual(calls.map(c => c.name), ['1.png', '2.png', '2.png']);
  assert.equal(calls[1].id, calls[2].id);
});

test('selective retry of DOCX and article keeps both original receipts separate from each other and from saved media', async () => {
  const { queue, calls } = setup((_, i) => { if (i === 2 || i === 3) throw lost; return success; });
  queue.choose('work-files', [photo('片段.mp4')]);
  queue.choose('work-documents', [new File(['doc'], '记录.DOCX')]);
  queue.write('今天我做了纸。\n我想带给妈妈看。');
  await queue.submit(fields);
  const { files, article } = queue.snapshot();
  assert.equal(files[1].error, lost.message);
  assert.equal(article.state, 'failed');
  assert.equal(calls[2].data.get('article'), article.body);
  assert.equal(calls[2].data.has('files'), false);
  assert.equal(await queue.submit(fields, article.key), undefined);
  assert.equal(calls[3].id, calls[2].id);
  assert.equal(queue.snapshot().article.state, 'saved');
  queue.remove(files[0].key);
  assert.equal(summary(queue.snapshot()).saved, 2);
  assert.equal(await queue.submit(fields), student.url);
  assert.equal(calls[4].id, calls[1].id);
  assert.deepEqual(calls.map(call => call.name), ['片段.mp4', '记录.DOCX', '正文', '正文', '记录.DOCX']);
});

test('changing title or student number, editing text or choosing a new file never reuses the old receipt', async () => {
  const { queue, calls } = setup(() => { throw lost; });
  queue.write('我写的文章');
  await queue.submit(fields);
  assert.equal(summary(queue.snapshot()).action, '重传文章');
  await queue.submit({ ...fields, title: '改名' });
  await queue.submit({ title: '改名', number: '004' });
  queue.write('我写的文章（修改后）');
  await queue.submit({ title: '改名', number: '004' });
  assert.equal(calls[3].data.get('article'), '我写的文章（修改后）');
  queue.write('');
  queue.choose('work-files', [photo('same.png')]);
  await queue.submit(fields);
  queue.choose('work-files', [new File(['different'], 'same.png')]);
  await queue.submit(fields);
  assert.equal(new Set(calls.map(call => call.id)).size, 6);
});

test('drag adds to the correct pickers, camera shots accumulate, reselect and remove affect only intended files', async () => {
  const { queue, calls } = setup(() => success);
  queue.choose('work-camera', [photo('first.jpg')]);
  queue.choose('work-camera', [photo('second.jpg')]);
  queue.drop([photo('report.docx'), photo('old.jpg')]);
  queue.choose('work-files', [photo('<img onerror=alert(1)>.PNG'), photo('clip.mp4')]);
  const { files } = queue.snapshot();
  assert.deepEqual(files.map(item => mediaKind(item.file)), ['photo', 'photo', 'document', 'photo', 'video']);
  assert.equal(files[2].source, 'work-documents');
  queue.remove(files[0].key);
  queue.choose('work-documents', []);
  await queue.submit(fields);
  assert.deepEqual(calls.map(call => call.name), ['second.jpg', '<img onerror=alert(1)>.PNG', 'clip.mp4']);
});

test('validation covers all three pickers together before any bytes are sent, and counts text by code point', async () => {
  for (const [overrides, message] of [[{ maxFiles: 2 }, /最多 2 个/], [{ formats: ['.jpg'] }, /暂不支持.*记录.docx/],
    [{ maxUploadMB: 1 }, /1 MB/], [{ maxChars: 1 }, /最多 1 字/]]) {
    const { queue, calls } = setup(() => success, overrides);
    queue.choose('work-camera', [photo('first.jpg')]);
    queue.choose('work-files', [new File([new Uint8Array(1024 * 1024)], 'second.jpg')]);
    queue.choose('work-documents', [photo('记录.docx')]);
    queue.write('𠮷字');
    assert.equal(queue.snapshot().article.length, 2);
    assert.match(queue.snapshot().error, message);
    await queue.submit(fields);
    assert.equal(calls.length, 0);
  }
  const { queue, calls } = setup(() => success, { maxChars: 1 });
  queue.write('    ');
  await queue.submit(fields);
  assert.match(queue.snapshot().error, /选文件或写文章/);
  queue.choose('work-files', [new File([], 'empty.jpg')]);
  await queue.submit(fields);
  assert.match(queue.snapshot().error, /空文件/);
  queue.choose('work-files', []);
  queue.write(' 𠮷 ');
  await queue.submit(fields);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].data.get('article'), '𠮷');
});

test('429 pauses the queue rather than flooding the server when a class submits together', async () => {
  const { queue, calls } = setup(() => { throw Object.assign(new Error('请等 20 秒'), { retryAfter: 20 }); });
  queue.drop(['1.png', '2.png'].map(photo));
  queue.write('活动记录');
  await queue.submit(fields);
  assert.match(queue.snapshot().files[0].error, /20 秒/);
  assert.equal(summary(queue.snapshot()).failed, 3);
  await queue.submit(fields);
  assert.equal(calls.length, 1);
});

test('the individual form and HTTP transport preserve pending selections across unconfirmed responses', async t => {
  const originalWindow = globalThis.window, originalXHR = globalThis.XMLHttpRequest;
  t.after(() => {
    if (originalWindow === undefined) delete globalThis.window; else globalThis.window = originalWindow;
    if (originalXHR === undefined) delete globalThis.XMLHttpRequest; else globalThis.XMLHttpRequest = originalXHR;
  });
  globalThis.window = {};
  const requests = [];
  globalThis.XMLHttpRequest = class {
    upload = {};
    headers = {};
    open(method, url) { this.method = method; this.url = url; }
    setRequestHeader(name, value) { this.headers[name] = value; }
    send(data) {
      this.data = data;
      requests.push(this);
      if (requests.length === 1) throw new DOMException('InvalidStateError');
    }
  };
  const queue = createSubmission(student, limits, transfer);
  queue.choose('work-documents', [photo('记录.docx')]);
  await queue.submit(fields);
  assert.match(queue.snapshot().files[0].error, /无法连接服务器/);
  for (const [status, responseText] of [[200, '<html>'], [200, '{"ok":false}'], [400, '{"error":"格式错误"}'], [403, '{"error":"上传时间已结束"}'], [409, '{"error":"标识冲突"}'], [500, '']]) {
    const pending = queue.submit(fields);
    const request = requests.at(-1);
    assert.equal(request.method, 'POST');
    assert.equal(request.url, student.url);
    assert.equal(request.data.get('files').name, '记录.docx');
    assert.equal(request.headers['X-Upload-ID'], requests[0].data.get('request_id'));
    Object.assign(request, { status, responseText });
    request.onload();
    assert.equal(await pending, undefined);
    assert.equal(queue.snapshot().progress, null);
    assert.equal(queue.snapshot().files[0].state, 'failed');
    if (status === 403) assert.match(queue.snapshot().files[0].error, /上传时间已结束/);
  }
});
