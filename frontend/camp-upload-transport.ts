import { transfer as chunks } from './chunks.ts';
import type { Receipt, Transfer } from './camp-upload-queue';

type Failure = { ok: false; error: string; retry_after?: number };

export function formatBytes(bytes: number) {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

export const transfer: Transfer = (url, data, timeout, progress) => {
  function update(sent: number, total: number, message: string) {
    progress(Math.min(100, Math.floor(sent * 100 / total)), message || `${formatBytes(sent)} / ${formatBytes(total)}`);
  }
  const chunked = chunks(url, data, timeout, update);
  if (chunked) return chunked;

  return new Promise<Receipt>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.upload.onprogress = event => {
      if (event.lengthComputable && event.total) update(event.loaded, event.total, '');
      else progress(null, `已发送 ${formatBytes(event.loaded)}`);
    };
    xhr.upload.onload = () => progress(100, '传输完成，正在保存…');
    xhr.onload = () => {
      let response: Receipt | Failure | undefined;
      try { response = JSON.parse(xhr.responseText); } catch { /* A proxy may return an HTML error page. */ }
      if (xhr.status >= 200 && xhr.status < 300 && response?.ok === true) {
        resolve(response);
        return;
      }
      const failure = response?.ok === true ? undefined : response;
      if (xhr.status === 429) {
        const retryAfter = failure?.retry_after || Number(xhr.getResponseHeader('Retry-After')) || 5;
        reject(Object.assign(new Error(`上传人数较多，请等 ${retryAfter} 秒再重试。`), { retryAfter }));
        return;
      }
      let error = '没有收到保存结果，请重试。已收到的作品不会重复保存。';
      if (xhr.status === 413) error = '文件过大，请压缩或分批上传。';
      if (xhr.status === 507) error = '存储空间不足，请联系活动老师，所选文件已保留。';
      reject(new Error(failure?.error || error));
    };
    xhr.onerror = () => reject(new Error('网络连接中断，请恢复网络后重试。'));
    xhr.onabort = () => reject(new Error('上传已中止，所选文件已保留，可以重新上传。'));
    xhr.ontimeout = () => reject(new Error('上传等待超时，请检查网络后重试，所选文件已保留。'));
    xhr.open('POST', url);
    xhr.timeout = timeout;
    xhr.setRequestHeader('Accept', 'application/json');
    xhr.setRequestHeader('X-Upload-ID', String(data.get('request_id')));
    xhr.send(data);
  });
};
