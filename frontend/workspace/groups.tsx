import { useRef, useState } from 'react';
import type { Period, Station } from './stream';

type Stop = { id: number; number: number; order: number; name: string; group?: { no: number; name: string } };
type Dashboard = { campaign: string; share: string; groupsOnly: boolean; action: string; stops: Stop[] };
type Filter = 'all' | 'missing' | 'unpublished';

export function dashboard(element: HTMLElement, campaign: string): Dashboard {
  return {
    campaign,
    share: element.dataset.share!,
    groupsOnly: element.hasAttribute('data-groups-only'),
    action: element.hasAttribute('data-archived') ? '查看发布记录' : element.hasAttribute('data-manager') ? '编辑与发布' : '整理草稿',
    stops: JSON.parse(document.getElementById('group-stations')!.textContent!),
  };
}

function GroupRow({ stop, data, page }: { stop: Stop; data?: Station; page: Dashboard }) {
  const { campaign, share, groupsOnly, action } = page;
  const { group } = stop;
  const query = `campaign=${campaign}&station=${stop.id}`;
  const label = group?.name ?? (data?.camp ? (groupsOnly ? '全营成果' : '全营共同终点') : '教学站');
  return <tr data-live-station={stop.id}>
    <th scope="row">{label}{!groupsOnly && <span>第{stop.order}站 {stop.name}</span>}</th>
    {data ? <>
      <td>{group ? <>
        <a data-live-group="" title="查看本组未交名单"
          href={`/admin/collaborative/students?campaign=${campaign}&group=${group.no}&submission=missing#roster`}
          aria-label={`${label}已交 ${data.submitted} 人，共 ${data.students} 人，查看本组未交名单`}>{data.submitted} / {data.students}</a>
        {data.submitted < data.students && <small>{data.students - data.submitted} 人未交</small>}
      </> : '—'}</td>
      <td data-live-assets="">{data.assets}</td>
      <td><span data-live-version="" className={`collaborative-badge collaborative-badge-${data.version ? 'green' : 'muted'}`}>
        {data.version ? `已发布 第${data.version}版` : '未发布'}
      </span></td>
      <td className="group-actions">
        <a href={`/admin/collaborative/inbox?${query}`}>收集箱</a>
        <a href={`/admin/collaborative/publish?${query}`}>{action}</a>
      </td>
    </> : <>
      <td colSpan={3}>不收取作品</td>
      <td className="group-actions"><a href={`${share}/station/${stop.number}`}>查看课程</a></td>
    </>}
  </tr>;
}

export function Groups({ page, period }: { page: Dashboard; period: Period }) {
  const stations = period.stations!;
  const byID = new Map(stations.map(item => [item.id, item]));
  const camp = stations.find(item => item.camp);
  const missing = stations.filter(item => !item.camp && item.submitted < item.students);
  const unpublished = stations.filter(item => !item.version);
  // Do not move the row under a teacher's finger when a submission arrives.
  const [view, setView] = useState<{ filter: Filter; ids: Set<number> | null }>({ filter: 'all', ids: null });
  const activeFilter = useRef<HTMLButtonElement>(null);
  const matches = view.filter === 'missing' ? missing : unpublished;
  const { ids } = view;
  const changed = ids && (ids.size !== matches.length || matches.some(item => !ids.has(item.id)));
  function select(filter: Filter) {
    const rows = filter === 'missing' ? missing : unpublished;
    setView({ filter, ids: filter === 'all' ? null : new Set(rows.map(item => item.id)) });
  }
  return <>
    <div className="collaborative-kpi-row" aria-live="polite">
      <span>已交人数 <strong data-live-submitted="">{period.submitted} / {period.students}</strong></span>
      <span>已发布小组 <strong data-live-groups="">{period.groupPublished} / {period.groupCount}</strong></span>
      {camp && <span>全营素材 <strong data-live-camp="">{camp.assets}</strong></span>}
    </div>
    <div className="group-heading">
      <div className="wb-choices" role="group" aria-label="按成果进度筛选">
        <button type="button" aria-pressed={view.filter === 'all'} onClick={() => select('all')}>全部</button>
        <button type="button" ref={view.filter === 'missing' ? activeFilter : null} aria-pressed={view.filter === 'missing'} onClick={() => select('missing')}>有人未交 {missing.length} 组</button>
        <button type="button" ref={view.filter === 'unpublished' ? activeFilter : null} aria-pressed={view.filter === 'unpublished'} onClick={() => select('unpublished')}>未发布 {unpublished.length} 项</button>
      </div>
      <span data-live-summary="" role="status">已收 {period.works} 件作品，{period.students - period.submitted} 人未交。</span>
    </div>
    {changed && <p role="status">符合条件的记录有变化。<button type="button" className="collaborative-text-btn" onClick={() => {
      select(view.filter);
      activeFilter.current?.focus();
    }}>更新列表</button></p>}
    {ids?.size === 0 ? <p>没有符合条件的记录。</p> : <table className="group-table">
      <thead><tr><th scope="col">小组{!page.groupsOnly && '与站点'}</th><th scope="col">已交 / 人数</th><th scope="col">素材</th><th scope="col">发布状态</th><th scope="col">操作</th></tr></thead>
      <tbody>{page.stops.map(stop => !ids || ids.has(stop.id)
        ? <GroupRow key={stop.id} stop={stop} data={byID.get(stop.id)} page={page} /> : null)}</tbody>
    </table>}
  </>;
}
