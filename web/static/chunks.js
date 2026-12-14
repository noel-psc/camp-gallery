// @ts-check
(() => {
  'use strict';
  const partSize = 2 * 1024 * 1024;
  if (!window.crypto?.subtle || !window.Blob?.prototype.arrayBuffer || !window.FormData?.prototype.getAll) return;

  /** @param {ArrayBuffer | Uint8Array<ArrayBuffer>} data */
  async function digest(data) {
    const hash = new Uint8Array(await crypto.subtle.digest('SHA-256', data));
    return Array.from(hash, b => b.toString(16).padStart(2, '0')).join('');
  }

  // Keep only a pending receipt ID. The server finds the bytes by their full
  // chunk hashes, even if storage is disabled or the original page is gone.
  /** @param {string} key @param {string} current */
  function receiptID(key, current) {
    try {
      const previous = JSON.parse(localStorage.getItem(key) || 'null');
      if (previous?.until > Date.now()) return previous.id;
      localStorage.setItem(key, JSON.stringify({ id: current, until: Date.now() + 86400000 }));
    } catch { /* Storage may be disabled. The form still has a stable retry ID. */ }
    return current;
  }

  /** @typedef {(sent: number, total: number, message: string) => void} ChunkProgress */
  /** @param {string} url @param {FormData} data @param {File[]} files @param {number} timeout @param {ChunkProgress} progress */
  async function send(url, data, files, timeout, progress) {
    const content = new Blob(files);
    /** @type {Record<string,string>} */
    const fields = {};
    const endpoint = new URL(url, location.href);
    for (const [name, value] of data) {
      if (typeof value !== 'string') continue;
      if (['student_id', 'group_id', 'backfill_confirm'].includes(name)) endpoint.searchParams.set(name, value);
      else if (name !== 'csrf' && name !== 'request_id') fields[name] = value;
    }
    const path = endpoint.pathname + '/chunks/';
    /** @type {Record<string,string>} */
    const headers = { 'Accept': 'application/json', 'X-CSRF-Token': String(data.get('csrf')) };
    /** @param {'status'|'part'|'sign'|'confirm'|'finish'} op @param {Blob|string|null} body */
    function post(op, body, offset = 0) {
      return new Promise((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        endpoint.pathname = path + op;
        xhr.open('POST', endpoint.href);
        xhr.timeout = timeout;
        for (const [name, value] of Object.entries(headers)) xhr.setRequestHeader(name, value);
        if (op === 'part' || op === 'sign' || op === 'confirm') {
          xhr.setRequestHeader('X-Upload-Offset', String(offset));
          if (op === 'part') xhr.upload.onprogress = event => progress(offset + event.loaded, content.size, '');
        } else {
          xhr.setRequestHeader('Content-Type', 'application/json');
        }
        xhr.onload = () => {
          let response;
          try { response = JSON.parse(xhr.responseText); } catch { /* A proxy may return HTML. */ }
          if (xhr.status >= 200 && xhr.status < 300 && response?.ok === true) {
            resolve(response);
          } else if (xhr.status === 429) {
            const seconds = response?.retry_after || Number(xhr.getResponseHeader('Retry-After')) || 5;
            reject(Object.assign(new Error(`上传人数较多，请等 ${seconds} 秒再重试。`), { retryAfter: seconds }));
          } else {
            const message = { 413: '文件过大，请压缩或分批上传。', 507: '存储空间不足，请联系老师。' }[xhr.status];
            reject(new Error(response?.error || message || `上传未完成（状态 ${xhr.status}），请重试续传。`));
          }
        };
        xhr.onerror = () => reject(new Error('网络连接中断。恢复网络后请重试，或在 24 小时内重新选择相同文件续传。'));
        xhr.onabort = () => reject(new Error('上传已中止，请重试续传。'));
        xhr.ontimeout = () => reject(new Error('上传等待超时，请重试续传。'));
        xhr.send(body);
      });
    }

    // A separate cross-origin request carries only bytes, never the form,
    // credentials, application headers or the original filename.
    /** @param {string} signed @param {Blob} piece @param {number} start @returns {Promise<boolean>} */
    function put(signed, piece, start) {
      return new Promise((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        xhr.open('PUT', signed);
        xhr.timeout = timeout;
        xhr.setRequestHeader('Content-Type', 'application/octet-stream');
        xhr.upload.onprogress = event => progress(start + event.loaded, content.size, '');
        xhr.onload = () => {
          if (xhr.status >= 200 && xhr.status < 300) resolve(true);
          else if ([403, 408, 429].includes(xhr.status) || xhr.status >= 500) resolve(false);
          else reject(new Error('分片上传失败，请重试续传。'));
        };
        xhr.onerror = xhr.ontimeout = () => resolve(false);
        xhr.onabort = () => reject(new Error('上传已中止，请重试续传。'));
        xhr.send(piece);
      });
    }

    /** @param {Blob} piece @param {number} start */
    async function directPart(piece, start) {
      // Renew the URL on an interrupted PUT, never replay an ambiguous commit.
      for (let attempt = 0; attempt < 2; attempt++) {
        if (attempt) {
          progress(start, content.size, '分片传输中断，正在重试…');
          await new Promise(resolve => setTimeout(resolve, 1000));
        }
        const { url } = await post('sign', null, start);
        if (await put(url, piece, start)) return post('confirm', null, start);
      }
      throw new Error('分片传输中断。请检查网络，或在 24 小时内重新选择相同文件续传。');
    }

    // Never identify a file by name, mtime or sampled bytes. Hash one slice at
    // a time so a large mobile video does not have to fit in the JS heap.
    const hashes = [];
    for (let offset = 0; offset < content.size; offset += partSize) {
      progress(0, content.size, `正在核对文件（${hashes.length + 1}/${Math.ceil(content.size / partSize)}）…`);
      hashes.push(await digest(await content.slice(offset, offset + partSize).arrayBuffer()));
    }
    const manifest = { files: files.map(({ name, size }) => ({ name, size })), hashes };
    const status = await post('status', JSON.stringify(manifest));
    headers['X-Upload-Key'] = status.key;
    let offset = status.offset;
    if (!Number.isSafeInteger(offset) || offset < 0 || offset > content.size ||
        (offset !== content.size && offset % partSize !== 0)) throw new Error('无法核对续传进度，请重新提交。');
    progress(offset, content.size, offset ? `正在续传，已收到 ${Math.floor(offset * 100 / content.size)}%` : '');
    while (offset < content.size) {
      const piece = content.slice(offset, offset + partSize);
      const result = status.direct ? await directPart(piece, offset) : await post('part', piece, offset);
      if (result.offset !== offset + piece.size) throw new Error('分片未确认，请重试续传。');
      offset = result.offset;
    }
    progress(content.size, content.size, '传输完成，正在保存…');
    const { batch_id, ...values } = fields;
    const key = 'camp-upload:' + await digest(new TextEncoder().encode(JSON.stringify([status.session, values])));
    headers['X-Upload-ID'] = receiptID(key, String(data.get('request_id')));
    const receipt = await post('finish', JSON.stringify(fields));
    try { localStorage.removeItem(key); } catch { /* Storage may be disabled. */ }
    return receipt;
  }

  /** @param {string} url @param {FormData} data @param {number} timeout @param {ChunkProgress} progress */
  function transfer(url, data, timeout, progress) {
    const files = data.getAll('files').filter(file => file instanceof File).filter(file => file.name);
    const size = files.reduce((sum, file) => sum + file.size, 0);
    if (!size || (size <= partSize && document.body.dataset.ossUpload !== '1')) return null;
    return send(url, data, files, timeout, progress);
  }
  Object.assign(window, { campChunks: transfer });
})();
