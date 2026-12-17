import { useEffect, useState } from 'react';

type Archive = {
  ID: number;
  Scope: 'individual' | 'collaborative';
  ActivityID: number;
  Title: string;
  State: '' | 'queued' | 'running' | 'done' | 'failed' | 'expired' | 'missing';
  Size: string;
  Created: string;
  Expires: string;
};
export type Downloads = { Entries: Archive[]; Pending: boolean };
type Revoke = () => void;

const messages = {
  queued: '等待打包', running: '正在打包', failed: '打包失败', expired: '文件已过期', missing: '文件已清理', done: '已生成', '': '',
};

function pending(entry: Archive) {
  return entry.State === 'queued' || entry.State === 'running';
}

// One request at a time; a completed request schedules the next check. A
// connection failure leaves the last known records and a manual retry intact.
function useProgress<T>(initial: T, needsUpdate: (data: T) => boolean, url: string, interval: number, revoke: Revoke) {
  const [data, setData] = useState(initial);
  const [failed, setFailed] = useState(false);
  const [manual, setManual] = useState(false);
  const active = needsUpdate(data);
  useEffect(() => {
    if (!active || failed) return;
    const controller = new AbortController();
    const { signal } = controller;
    async function refresh() {
      try {
        const response = await fetch(url, { headers: { Accept: 'application/json' }, signal });
        if (signal.aborted) return;
        if (response.redirected || [401, 403, 404].includes(response.status)) {
          revoke();
          return;
        }
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const next: T = await response.json();
        if (!signal.aborted) setData(next);
      } catch {
        if (!signal.aborted) setFailed(true);
      } finally {
        if (!signal.aborted) setManual(false);
      }
    }
    const timer = window.setTimeout(refresh, manual ? 0 : interval);
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [active, data, failed, interval, manual, revoke, url]);
  return { data, failed, manual, retry: () => { setFailed(false); setManual(true); } };
}

function ExportForm({ csrf, action, desk, first }: { csrf: string; action: string; desk?: boolean; first?: boolean }) {
  return <form method="post" action={action}>
    {desk && <input type="hidden" name="from" value="desk" />}
    <input type="hidden" name="csrf" value={csrf} />
    <button className="button button-small button-soft">{first ? '导出资料' : '重新导出'}</button>
  </form>;
}

export function DeskExport({ panel, action, revoke }: { panel: HTMLElement; action: string; revoke: Revoke }) {
  const { data: entry, failed, manual, retry } = useProgress<Archive | null>(null, item => !item || pending(item), '?view=export', 3000, revoke);
  const waiting = !entry || pending(entry);
  useEffect(() => {
    if (!waiting) delete panel.dataset.pending;
  }, [panel, waiting]);
  return <>
    {failed ? <p>未能更新打包进度。可重试，或稍后到下载中心查看。</p> : !entry ?
      <p>{panel.dataset.pending === 'running' ? '正在打包本期资料。' : '等待打包。'}</p> : entry.State === 'done' ?
      <p>{entry.Created} 申请的资料包（{entry.Size}），{entry.Expires} 到期。</p> : entry.ID ? <p>{messages[entry.State]}。</p> : null}
    <div className="desk-line">
      {waiting ? <button type="button" className="text-button" disabled={manual} onClick={retry}>{manual ? '正在查询…' : '刷新进度'}</button> : <>
        {entry.State === 'done' && <a className="button" href={`/admin/exports/${entry.ID}`}>下载 ZIP</a>}
        <ExportForm csrf={panel.dataset.csrf!} action={action} desk first={!entry.ID} />
      </>}
      <a href="/admin/exports">下载中心</a>
    </div>
  </>;
}

function ExportRow({ entry, csrf }: { entry: Archive; csrf: string }) {
  const group = entry.Scope === 'collaborative';
  const period = `${group ? '小组研学' : '个人创作'} #${entry.ActivityID}`;
  return <li id={`export-${entry.ID}`}>
    <div>
      <h2><a href={`/admin/sessions/${entry.Scope}/${entry.ActivityID}`}>{entry.Title}</a></h2>
      <span>{period}</span>　<span>{entry.Created} 申请</span>
    </div>
    {entry.State === 'done' ? <>
      <div><strong>已生成 · {entry.Size}</strong><br />{entry.Expires} 到期</div>
      <a className="button button-small" href={`/admin/exports/${entry.ID}`} aria-label={`下载 ZIP：${entry.Title}，${period}，${entry.Created} 申请`}>下载 ZIP</a>
    </> : pending(entry) ? <strong>{messages[entry.State]}</strong> : <>
      <strong className="export-unavailable">{messages[entry.State]}</strong>
      <ExportForm action={`/admin/exports?${group ? 'campaign' : 'activity'}=${entry.ActivityID}`} csrf={csrf} />
    </>}
  </li>;
}

const labels = { all: '全部', ready: '可下载', waiting: '打包中', unavailable: '需重新导出' };
type Filter = keyof typeof labels;

export function DownloadList({ initial, csrf, revoke }: { initial: Downloads; csrf: string; revoke: Revoke }) {
  const [filter, setFilter] = useState<Filter>('all');
  const { data, failed, manual, retry } = useProgress(initial, page => page.Pending, '/admin/exports', 5000, revoke);
  const counts = { all: data.Entries.length, waiting: 0, ready: 0, unavailable: 0 };
  const rows = data.Entries.map(entry => {
    const state = entry.State === 'done' ? 'ready' : pending(entry) ? 'waiting' : 'unavailable';
    counts[state]++;
    return filter === 'all' || state === filter ? <ExportRow key={entry.ID} entry={entry} csrf={csrf} /> : null;
  });
  return <>
    <div className="wb-choices" role="group" aria-label="按下载状态筛选">
      {(Object.keys(labels) as Filter[]).map(key => <button type="button" key={key} aria-pressed={key === filter} onClick={() => setFilter(key)}>
        {labels[key]} {counts[key]}
      </button>)}
    </div>
    <div role="status" className="downloads-note">
      {failed ? <>未能更新打包进度。<button className="text-button" type="button" onClick={retry}>重试</button></> :
        manual ? '正在刷新…' : data.Pending ? `还有 ${counts.waiting} 份资料在打包。可先关闭页面，稍后再来下载。` :
        initial.Pending ? `打包结束，${counts.ready} 份资料可下载。` : null}
    </div>
    {counts[filter] ? <ol aria-label="我的导出记录">{rows}</ol> : <p>没有符合条件的导出记录。</p>}
  </>;
}
