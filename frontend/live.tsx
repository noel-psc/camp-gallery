import { createRoot, type Root } from 'react-dom/client';
import { DeskExport, DownloadList, type Downloads } from './workspace/exports';
import { listFilter } from './workspace/filter';
import { dashboard, Groups } from './workspace/groups';
import { listen, type Period, type Snapshot } from './workspace/stream';

const roots: Root[] = [];
let disconnect: (() => void) | undefined;

function mount(element: HTMLElement) {
  const root = createRoot(element);
  roots.push(root);
  return root;
}

function revoke() {
  disconnect?.();
  for (const root of roots) root.unmount();
  createRoot(document.querySelector('main')!).render(<p role="alert">登录状态或活动权限已变更。<a href="/admin/workbench">返回工作台</a></p>);
}

type Scope = { roster: string; campaign?: string; finale: boolean; desk: boolean; canImport: boolean };

function Progress({ scope, data }: { scope: Scope; data: Period }) {
  const missing = data.students - data.submitted;
  const outstanding = `${scope.roster}&submission=missing`;
  return <>
    <dl className="wb-counts">
      <div><dt>学生</dt><dd data-live-students="" data-live-roster="">{data.students} 人</dd></div>
      <div><dt>已交</dt><dd data-live-submitted="">{data.submitted} 人</dd></div>
      <div><dt>未交</dt><dd><a data-live-missing="" href={outstanding} aria-label={`查看未交名单，${missing} 人`}>{missing} 人</a></dd></div>
      <div><dt>作品</dt><dd data-live-works="">{data.works} 件</dd></div>
    </dl>
    {scope.campaign && <div className="wb-publishing">
      <span data-live-groups="">已发布 {data.groupPublished} / {data.groupCount} 组</span>
      {scope.finale && <span data-live-camp="" data-live-finale="">全营成果{data.campPublished ? '已发布' : '未发布'}</span>}
    </div>}
    {scope.desk && <div className="desk-links">
      <a className="button" href={scope.roster}>{scope.canImport && !data.students ? '导入学生名单' : '学生名单'}</a>
      {data.students > 0 && <a href={outstanding}>查看未交名单</a>}
      {scope.campaign && <a href={`/admin/collaborative?campaign=${scope.campaign}`}>小组进度</a>}
    </div>}
  </>;
}

function progressView(status: HTMLElement): (snapshot: Snapshot) => void {
  const group = document.getElementById('group-progress');
  if (group) {
    const page = dashboard(group, status.dataset.liveCampaign!);
    const root = mount(group);
    return snapshot => {
      const period = snapshot[`campaign-${page.campaign}`];
      if (!period?.stations) return location.reload();
      root.render(<Groups page={page} period={period} />);
    };
  }

  let previous: Snapshot = {};
  const total = status.dataset.liveTotal;
  const check = document.getElementById('desk-check');
  const closeout = check && mount(check);
  const rows = Array.from(document.querySelectorAll<HTMLElement>('.wb-row, .session-desk'), row => {
    const container = row.querySelector<HTMLElement>('.wb-progress')!;
    const [kind, id] = row.id.split('-');
    const scope: Scope = {
      roster: kind === 'campaign' ? `/admin/collaborative/students?campaign=${id}` : `/admin?activity=${id}`,
      campaign: kind === 'campaign' ? id : undefined,
      finale: container.hasAttribute('data-has-finale'),
      desk: row.classList.contains('session-desk'),
      canImport: container.hasAttribute('data-can-import'),
    };
    return { key: row.id, root: mount(container), scope };
  });
  return snapshot => {
    // A filtered board only shows a subset. Refresh server-owned actions if
    // assignments changed between requests, including during a disconnect.
    if ((total !== undefined && Object.keys(snapshot).length !== Number(total)) || rows.some(row => !snapshot[row.key])) {
      location.reload();
      return;
    }
    for (const { key, root, scope } of rows) {
      const data = snapshot[key];
      const last = previous[key];
      if (last && last.students === data.students && last.submitted === data.submitted && last.works === data.works &&
        last.groupPublished === data.groupPublished && last.groupCount === data.groupCount && last.campPublished === data.campPublished) continue;
      root.render(<Progress scope={scope} data={data} />);
      closeout?.render(<>
        <p data-live-outstanding="">{data.students ? `${data.students - data.submitted} 人未提交个人作品` : '尚未导入名单'}</p>
        {scope.campaign && <p data-live-unpublished="">未发布小组：{data.groupCount - data.groupPublished} 组</p>}
      </>);
    }
    previous = snapshot;
  };
}

const filter = document.getElementById('workspace-filter');
if (filter && document.querySelector('.wb-row, .ops li')) mount(filter).render(listFilter(!!filter.closest('.ops')));

const downloads = document.getElementById('download-list');
if (downloads) {
  const initial: Downloads = JSON.parse(document.getElementById('download-data')!.textContent!);
  mount(downloads).render(<DownloadList initial={initial} csrf={downloads.dataset.csrf!} revoke={revoke} />);
}
const status = document.getElementById('live-status');
if (status) {
  const panel = document.getElementById('desk-export');
  if (panel?.hasAttribute('data-pending')) {
    const { liveCampaign, liveActivity } = status.dataset;
    const action = `/admin/exports?${liveCampaign ? `campaign=${liveCampaign}` : `activity=${liveActivity}`}`;
    mount(panel).render(<DeskExport panel={panel} action={action} revoke={revoke} />);
  }
  if (window.EventSource) {
    const connection = mount(status);
    disconnect = listen(status, progressView(status), text => connection.render(text), revoke);
  } else {
    mount(status).render('刷新页面查看最新进度');
  }
}
