const partSize = 2 * 1024 * 1024;

type Progress = (sent: number, total: number, message: string) => void;
type Replies = {
  status: { key: string; session: string; offset: number; direct: boolean };
  sign: { url: string };
  part: { offset: number };
  confirm: { offset: number };
  finish: { ok: true; redirect: string; count: number; draft_warning?: string };
};

async function digest(data: ArrayBuffer | Uint8Array<ArrayBuffer>) {
  const hash = new Uint8Array(await crypto.subtle.digest('SHA-256', data));
  return Array.from(hash, b => b.toString(16).padStart(2, '0')).join('');
}

export function fingerprint(value: unknown) {
  return digest(new TextEncoder().encode(JSON.stringify(value)));
}

// The personal queue checks the whole selection before sending. Reuse those
// hashes in the chunk manifest without retaining files after the queue closes.
const checked = new WeakMap<Blob, string[]>();
export async function partHashes(content: Blob, progress: Progress) {
  const previous = checked.get(content);
  if (previous) return previous;
  const hashes: string[] = [];
  for (let offset = 0; offset < content.size; offset += partSize) {
    progress(0, content.size, `正在核对文件（${hashes.length + 1}/${Math.ceil(content.size / partSize)}）…`);
    hashes.push(await digest(await content.slice(offset, offset + partSize).arrayBuffer()));
  }
  checked.set(content, hashes);
  return hashes;
}

// Store only the pending receipt ID. The server matches bytes by full chunk hashes.
function receiptID(key: string, current: string): string {
  try {
    const previous = JSON.parse(localStorage.getItem(key) || 'null');
    if (previous?.until > Date.now()) return previous.id;
    localStorage.setItem(key, JSON.stringify({ id: current, until: Date.now() + 86400000 }));
  } catch { /* With storage disabled the form still keeps its ID. */ }
  return current;
}

export function transfer(url: string, data: FormData, timeout: number, progress: Progress) {
  if (!window.crypto?.subtle || !window.Blob?.prototype.arrayBuffer || !window.FormData?.prototype.getAll) return null;
  const files = data.getAll('files').filter((file): file is File => file instanceof File && !!file.name);
  const size = files.reduce((sum, file) => sum + file.size, 0);
  if (!size || (size <= partSize && document.body.dataset.ossUpload !== '1')) return null;
  return send(url, data, files, timeout, progress);
}

async function send(url: string, data: FormData, files: File[], timeout: number, progress: Progress) {
  const content = files.length === 1 ? files[0] : new Blob(files);
  const fields: Record<string, string> = {};
  const endpoint = new URL(url, location.href);
  for (const [name, value] of data) {
    if (typeof value !== 'string') continue;
    if (['student_id', 'group_id', 'backfill_confirm'].includes(name)) endpoint.searchParams.set(name, value);
    else if (name !== 'csrf' && name !== 'request_id') fields[name] = value;
  }
  const path = endpoint.pathname + '/chunks/';
  const headers: Record<string, string> = { Accept: 'application/json', 'X-CSRF-Token': String(data.get('csrf')) };
  function post<K extends keyof Replies>(op: K, body: Blob | string | null, offset = 0) {
    return new Promise<Replies[K]>((resolve, reject) => {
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
        let response: (Replies[K] & {ok: true}) | {ok: false; error: string; retry_after?: number} | undefined;
        try { response = JSON.parse(xhr.responseText); } catch { /* A proxy may return HTML. */ }
        if (xhr.status >= 200 && xhr.status < 300 && response?.ok === true) {
          resolve(response);
        } else if (xhr.status === 429) {
          const seconds = (response?.ok === false && response.retry_after) || Number(xhr.getResponseHeader('Retry-After')) || 5;
          reject(Object.assign(new Error(`上传人数较多，请等 ${seconds} 秒再重试。`), { retryAfter: seconds }));
        } else {
          const message = xhr.status === 413 ? '文件过大，请压缩或分批上传。'
            : xhr.status === 507 ? '存储空间不足，请联系老师。' : `上传未完成（状态 ${xhr.status}），请重试续传。`;
          reject(new Error((response?.ok === false && response.error) || message));
        }
      };
      xhr.onerror = () => reject(new Error('网络连接中断。恢复网络后请重试，或在 24 小时内重新选择相同文件续传。'));
      xhr.onabort = () => reject(new Error('上传已中止，请重试续传。'));
      xhr.ontimeout = () => reject(new Error('上传等待超时，请重试续传。'));
      xhr.send(body);
    });
  }

  // Only the bytes go to the object store, never form fields or application headers.
  function put(signed: string, piece: Blob, start: number) {
    return new Promise<boolean>((resolve, reject) => {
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

  async function directPart(piece: Blob, start: number) {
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

  const hashes = await partHashes(content, progress);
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
  const key = 'camp-upload:' + await fingerprint([status.session, values]);
  headers['X-Upload-ID'] = receiptID(key, String(data.get('request_id')));
  const receipt = await post('finish', JSON.stringify(fields));
  try { localStorage.removeItem(key); } catch { /* Storage may be disabled. */ }
  return receipt;
}
