const assert = require('node:assert/strict');
const { Blob, File } = require('node:buffer');
const { webcrypto } = require('node:crypto');
const { buildSync } = require('esbuild');
const { join } = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const source = buildSync({ entryPoints: [join(__dirname, '../../frontend/chunks.ts')],
  format: 'iife', globalName: 'chunks', write: false }).outputFiles[0].text;
const part = 2 * 1024 * 1024;

function setup({ direct = true, offset = 0, failures = 0 } = {}) {
  const requests = [];
  const location = new URL('https://gallery.example/s/private');
  let signs = 0;
  class Request {
    headers = {};
    upload = {};
    open(method, url) { this.method = method; this.url = url; }
    setRequestHeader(name, value) { this.headers[name] = value; }
    send(body) {
      this.body = body;
      requests.push(this);
      this.status = 200;
      if (this.method === 'PUT') {
        if (failures-- > 0) return this.onerror();
        offset += body.size;
        this.upload.onprogress({ loaded: body.size });
      } else {
        const op = new URL(this.url).pathname.split('/').pop();
        const response = { ok: true };
        if (op === 'status') Object.assign(response, { key: 'handle', session: 'session', offset, direct });
        if (op === 'sign') response.url = `https://bucket.example/staging/opaque?signature=${++signs}`;
        if (op === 'confirm') response.offset = offset;
        this.responseText = JSON.stringify(response);
      }
      this.onload();
    }
  }
  const window = { Blob, FormData, crypto: webcrypto };
  const document = { body: { dataset: direct ? { ossUpload: '1' } : {} } };
  const { transfer } = vm.runInNewContext(`${source}\nchunks`, { window, document, location, URL, Blob, File, TextEncoder, crypto: webcrypto,
    XMLHttpRequest: Request, setTimeout: callback => callback() });
  const progress = [];
  function submit(bytes) {
    const data = new FormData();
    data.set('csrf', 'token');
    data.set('request_id', 'receipt');
    data.set('title', '活动合影');
    if (bytes) data.append('files', new File([bytes], '私人照片.png'));
    return transfer(location.href, data, 60000, sent => progress.push(sent));
  }
  return { requests, submit, progress };
}

test('small direct uploads renew a failed PUT without disclosing form data or credentials', async () => {
  const { submit, requests } = setup({ failures: 1 });
  assert.equal((await submit('image')).ok, true);
  assert.deepEqual(requests.map(r => r.method === 'PUT' ? r.method : r.url.split('/').pop()),
    ['status', 'sign', 'PUT', 'sign', 'PUT', 'confirm', 'finish']);
  const puts = requests.filter(r => r.method === 'PUT');
  for (const [i, r] of puts.entries()) {
    assert.equal(r.url, `https://bucket.example/staging/opaque?signature=${i + 1}`);
    assert.deepEqual(r.headers, { 'Content-Type': 'application/octet-stream' });
    assert.ok(!r.withCredentials);
    assert.equal(r.body.name, undefined);
    assert.equal(await r.body.text(), 'image');
  }
  for (const r of requests.filter(r => r.method === 'POST')) {
    assert.equal(new URL(r.url).origin, 'https://gallery.example');
    assert.equal(r.headers['X-CSRF-Token'], 'token');
    if (r.url.endsWith('sign') || r.url.endsWith('confirm')) {
      assert.equal(r.body, null);
      assert.equal(r.headers['X-Upload-Key'], 'handle');
      assert.equal(r.headers['X-Upload-Offset'], '0');
    }
  }
  assert.deepEqual(JSON.parse(requests.at(-1).body), { title: '活动合影' });
});

test('resuming uploads only sends the unconfirmed suffix', async () => {
  const { submit, requests, progress } = setup({ offset: part });
  const bytes = new Uint8Array(part + 1);
  bytes[part] = 42;
  await submit(bytes);
  const puts = requests.filter(r => r.method === 'PUT');
  assert.equal(puts.length, 1);
  assert.equal(await puts[0].body.text(), '*');
  assert.equal(requests.find(r => r.url.endsWith('confirm')).headers['X-Upload-Offset'], String(part));
  assert.equal(progress.at(-1), part + 1);
});

test('persistent transfer failure never confirms or publishes', async () => {
  const { submit, requests } = setup({ failures: 2 });
  await assert.rejects(submit('image'), /续传/);
  assert.ok(!requests.some(r => /\/(finish|confirm)$/.test(r.url)));
});

test('plain text and local small uploads keep their multipart transport', () => {
  assert.equal(setup().submit(), null);
  assert.equal(setup({ direct: false }).submit('image'), null);
});
