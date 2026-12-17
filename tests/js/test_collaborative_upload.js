const assert = require('node:assert/strict');
const { before, test } = require('node:test');

let createBatch, fileKind, makeId, lockedGroup, matchingStudents, transfer;
before(async () => {
  ({ createBatch, fileKind, makeId, lockedGroup, matchingStudents } = await import('../../frontend/camp-upload-queue.ts'));
  ({ transfer } = await import('../../frontend/camp-upload-transport.ts'));
});

const limits = {
  formats: { '.jpg': 'image', '.png': 'image', '.webp': 'image', '.mov': 'video', '.docx': 'doc' },
  image: 10, video: 50, doc: 20, maxFiles: 10, maxTextChars: 3000,
  maxSubmitImages: 6, maxSubmitVideos: 2, maxSubmitMB: 200, timeoutMs: 30000,
};
const target = { url: '/upload', student: '', group: '', title: '', csrf: 'form-token', autoDraft: false, backfill: false };
const success = { ok: true, redirect: '/done' };
const file = name => new File(['picture'], name);

function setup(reply, overrides = {}) {
  const calls = [];
  const queue = createBatch({ ...limits, ...overrides }, async (url, fd, timeout, progress) => {
    const name = fd.get('files')?.name || 'note';
    const call = { url, name, id: fd.get('request_id'), batch: fd.get('batch_id'), student: fd.get('student_id'),
      group: fd.get('group_id'), title: fd.get('title'), body: fd.get('body'), draft: fd.get('auto_draft'), backfill: fd.get('backfill_confirm') };
    calls.push(call);
    return reply(call, calls.length, progress);
  });
  return { queue, calls };
}

test('request IDs work without crypto.randomUUID and file extensions are case insensitive', () => {
  assert.match(makeId({}), /^collaborative-/);
  for (const [name, kind] of Object.entries({ '作品.JPG': 'image', '作品.webp': 'image', '作品.mov': 'video', '作品.docx': 'doc', '作品.exe': '', '作品': '' })) {
    assert.equal(fileKind(name, limits.formats), kind);
  }
});

test('the lock matches the group number rather than an unrelated database ID; an explicit student remains selectable', () => {
  const groups = [{ value: '10', group: '1' }, { value: '19', group: '10' }];
  assert.equal(lockedGroup(groups, '10'), '19');
  assert.equal(lockedGroup(groups, ''), '');
  const students = [{ value: '11', label: '第1组 · 一班 · 001 · 小禾', group: '1' },
    { value: '12', label: '第2组 · 二班 · A02 · 小雨', group: '2' }];
  assert.deepEqual(matchingStudents(students, '1', '', ''), [students[0]]);
  assert.deepEqual(matchingStudents(students, '1', '12', ' a02 '), [students[1]]);
  assert.deepEqual(matchingStudents(students, '1', '12', '一班'), [students[0]]);
  assert.deepEqual(matchingStudents(students, '', '', '小雨'), [students[1]]);
  assert.deepEqual(matchingStudents(students, '2', '', '001'), []);
});

test('partial failure retries only unsaved files with the original request ID and batch', async () => {
  const { queue, calls } = setup((_, count) => {
    if (count === 2) throw new Error('断网');
    return success;
  });
  queue.add([file('a.jpg'), file('b.jpg')]);
  assert.ok(queue.isDirty());
  assert.equal(await queue.run(target, false), undefined);
  assert.deepEqual(queue.snapshot().files.map(item => item.state), ['saved', 'failed']);
  assert.ok(queue.isDirty());
  assert.equal(await queue.run(target, true), '/done');
  assert.deepEqual(calls.map(call => call.name), ['a.jpg', 'b.jpg', 'b.jpg']);
  assert.notEqual(calls[0].id, calls[1].id);
  assert.deepEqual(calls[1], calls[2]);
  assert.equal(calls[0].batch, calls[2].batch);
  assert.equal(queue.isDirty(), false);
});

test('a lost note response does not resubmit saved photos', async () => {
  const { queue, calls } = setup((_, count) => {
    if (count === 2) throw new Error('感想保存超时');
    return success;
  });
  queue.add([file('a.jpg')]);
  queue.write('  一段难忘的研学感想  ');
  await queue.run(target, false);
  assert.equal(queue.snapshot().note.state, 'failed');
  assert.equal(await queue.run(target, true), '/done');
  assert.equal(calls[1].body, '一段难忘的研学感想');
  assert.deepEqual(calls[1], calls[2]);
  assert.deepEqual(calls.map(c => c.name), ['a.jpg', 'note', 'note']);
});

test('retry keeps the original group, title and draft choice and skips newly selected files', async () => {
  const input = { ...target, group: '8', title: '小组合影', autoDraft: true };
  const { queue, calls } = setup((_, count) => {
    if (count === 2) throw new Error('没有收到回执');
    return success;
  });
  queue.add([file('a.jpg'), file('b.jpg')]);
  await queue.run(input, false);
  assert.equal(queue.pinned().group, '8');
  await queue.run({ ...input, group: '9' }, true);
  assert.equal(calls.length, 2);
  assert.match(queue.snapshot().error, /对象已变更/);
  queue.add([file('c.jpg')]);
  assert.equal(await queue.run({ ...input, title: '新标题', autoDraft: false }, true), undefined);
  assert.ok(queue.isDirty());
  assert.equal(calls[2].title, '小组合影');
  assert.equal(calls[2].draft, '1');
  assert.equal(await queue.run(input, false), '/done');
  assert.deepEqual(calls.map(c => c.name), ['a.jpg', 'b.jpg', 'b.jpg', 'c.jpg']);
  assert.ok(calls.every(c => c.group === '8'));
});

test('a saved upload with a draft conflict stays on the page with the warning', async () => {
  const { queue } = setup(() => ({ ...success, draft_warning: '请补选' }));
  queue.add([file('a.jpg')]);
  assert.equal(await queue.run(target, false), undefined);
  assert.equal(queue.snapshot().warning, '请补选');
  assert.equal(queue.isDirty(), false);
  assert.equal(queue.pinned(), null);
});

test('a lost note response pins the student; a double tap and a changed student cannot send a second request', async () => {
  const input = { ...target, student: '11', backfill: true };
  const { queue, calls } = setup((_, count) => {
    if (count === 1) throw new Error('网络连接中断');
    return success;
  });
  queue.write('研学记录');
  await Promise.all([queue.run(input, false), queue.run(input, false)]);
  assert.equal(calls.length, 1);
  assert.match(queue.snapshot().note.error, /网络连接中断/);
  assert.equal(queue.pinned().student, '11');
  await queue.run({ ...input, student: '12' }, true);
  assert.equal(calls.length, 1);
  assert.match(queue.snapshot().error, /对象已变更/);
  queue.add([file('new.jpg')]);
  assert.equal(await queue.run(input, true), undefined);
  assert.equal(calls[0].backfill, '1');
  assert.deepEqual(calls[0], calls[1]);
  assert.equal(await queue.run(input, false), '/done');
  assert.deepEqual(calls.map(c => c.name), ['note', 'note', 'new.jpg']);
});

test('retrying a file leaves a newly written reflection pending, even when it is over the text limit', async () => {
  const { queue, calls } = setup((_, count) => {
    if (count === 1) throw new Error('超时');
    return success;
  }, { maxTextChars: 3 });
  queue.add([file('a.jpg')]);
  await queue.run(target, false);
  queue.write('新写的感想');
  assert.equal(await queue.run(target, true), undefined);
  assert.deepEqual(calls.map(c => c.name), ['a.jpg', 'a.jpg']);
  assert.match(queue.snapshot().error, /3 字/);
  queue.write('新感想');
  assert.equal(await queue.run(target, false), '/done');
  assert.equal(calls[2].body, '新感想');
});

test('the batch file cap is independent of image and video caps', () => {
  const { queue } = setup(null, { maxFiles: 5, maxSubmitImages: 1, maxSubmitVideos: 1 });
  queue.add(Array.from({ length: 5 }, (_, i) => file(`${i}.docx`)));
  assert.equal(queue.snapshot().error, '');
  queue.add([file('photo.jpg')]);
  assert.match(queue.snapshot().error, /5 个文件/);
});

test('oversized documents and invalid selections never reach the transport; correcting them clears the error', async () => {
  const { queue, calls } = setup(null, { maxTextChars: 2, maxSubmitImages: 1, maxSubmitVideos: 1 });
  for (const [invalid, error] of [
    [{ name: 'x.docx', size: 20 * 1024 * 1024 + 1 }, /20 MB/],
    [file('x.exe'), /不支持/], [new File([], 'x.png'), /空文件/],
  ]) {
    queue.add([invalid]);
    assert.match(queue.snapshot().error, error);
    await queue.run(target, false);
    queue.remove(queue.snapshot().files[0].requestId);
    assert.equal(queue.snapshot().error, '');
  }
  queue.write('研学营');
  assert.match(queue.snapshot().error, /2 字/);
  queue.write('𠮷学');
  assert.equal(queue.snapshot().error, '');
  queue.add([file('a.jpg'), file('b.png')]);
  assert.match(queue.snapshot().error, /1 张图片/);
  await queue.run(target, false);
  assert.equal(calls.length, 0);
});

test('a busy server defers the rest of the queue and blocks immediate repeat clicks', async () => {
  const { queue, calls } = setup(() => { throw Object.assign(new Error('请等 30 秒'), { retryAfter: 30 }); });
  queue.add([file('a.jpg'), file('b.jpg')]);
  queue.write('文字感想');
  await queue.run(target, false);
  assert.match(queue.snapshot().files[0].error, /30 秒/);
  assert.equal(queue.snapshot().files[1].state, 'failed');
  assert.equal(queue.snapshot().note.state, 'failed');
  await queue.run(target, true);
  assert.equal(calls.length, 1);
});

test('shared direct upload reports transmission and saving separately; a missing or rejected receipt is never success', async t => {
  let xhr;
  const oldWindow = globalThis.window, oldXHR = globalThis.XMLHttpRequest;
  t.after(() => {
    if (oldWindow === undefined) delete globalThis.window;
    else globalThis.window = oldWindow;
    if (oldXHR === undefined) delete globalThis.XMLHttpRequest;
    else globalThis.XMLHttpRequest = oldXHR;
  });
  globalThis.window = {};
  globalThis.XMLHttpRequest = class {
    headers = {};
    upload = {};
    open(method, url) { this.method = method; this.url = url; }
    setRequestHeader(name, value) { this.headers[name] = value; }
    getResponseHeader(name) { return name === 'Retry-After' ? '7' : null; }
    send(data) { this.data = data; xhr = this; }
  };
  const data = new FormData();
  data.append('csrf', 'form-token');
  data.append('request_id', 'request-key');
  const updates = [];
  const start = () => transfer('/upload', data, 12345, (...args) => updates.push(args));
  const upload = start();
  assert.equal(xhr.headers['X-Upload-ID'], xhr.data.get('request_id'));
  assert.equal(xhr.headers.Accept, 'application/json');
  assert.equal(xhr.timeout, 12345);
  xhr.upload.onprogress({ lengthComputable: false, loaded: 1024 });
  xhr.upload.onprogress({ lengthComputable: true, loaded: 2048, total: 8192 });
  xhr.upload.onload();
  assert.deepEqual(updates, [[null, '已发送 1.0 KB'], [25, '2.0 KB / 8.0 KB'], [100, '传输完成，正在保存…']]);
  xhr.status = 200;
  xhr.responseText = JSON.stringify(success);
  xhr.onload();
  assert.deepEqual(await upload, success);
  for (const [status, body, expected] of [
    [200, '<html>', /保存结果/], [200, '{}', /保存结果/], [409, '{"error":"请刷新"}', /请刷新/],
    [413, '', /过大/], [507, '', /存储空间/], [429, '', { retryAfter: 7 }], [429, '{"retry_after":30}', { retryAfter: 30 }],
  ]) {
    const failed = start();
    xhr.status = status;
    xhr.responseText = body;
    xhr.onload();
    await assert.rejects(failed, expected);
  }
  for (const [event, message] of [['onerror', /网络连接中断/], ['onabort', /中止/], ['ontimeout', /超时/]]) {
    const failed = start();
    xhr[event]();
    await assert.rejects(failed, message);
  }
});
