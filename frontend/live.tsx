import { createRoot } from 'react-dom/client';
import { listFilter } from './workspace/filter';
import { listen, type Period } from './workspace/stream';

function individualCounts(status: HTMLElement, period: Period) {
  const { students, submitted, works, rosterRevision } = status.dataset;
  for (const key of ['students', 'submitted', 'works'] as const) {
    const count = document.querySelector(`[data-live-${key}]`);
    if (count) count.textContent = String(period[key]);
  }
  // Rows and download selections describe the HTML snapshot, not the counters.
  if (!status.dataset.stale && (period.students !== Number(students) || period.submitted !== Number(submitted) ||
    period.works !== Number(works) || (rosterRevision && period.rosterRevision !== rosterRevision))) {
    status.dataset.stale = 'true';
    status.dispatchEvent(new Event('rosterchange'));
  }
}

function stationCounts(status: HTMLElement, period: Period) {
  const stations = period.stations!;
  if (document.getElementById('editor-inbox')) {
    // The React filters may mount after the first event.
    status.dataset.stations = JSON.stringify(stations);
    status.dispatchEvent(new CustomEvent('stationchange', { detail: stations }));
    return;
  }
  // Do not touch the selected station, draft fields or version used to save it.
  const groups = document.querySelector('[data-live-groups]');
  if (groups) groups.textContent = `${period.groupPublished} / ${period.groupCount} 组已发布`;
  for (const { id, assets, version } of stations) {
    const option = document.querySelector<HTMLOptionElement>(`option[data-live-label][value="${id}"]`);
    if (!option) continue;
    const label = `${option.dataset.liveLabel} · ${assets} 件 · ${version ? `第${version}版` : '未发布'}`;
    if (option.textContent !== label) option.textContent = label;
  }
}

const filter = document.getElementById('workspace-filter');
if (filter) createRoot(filter).render(listFilter());

const status = document.querySelector<HTMLElement>('#live-status[data-live-activity], #live-status[data-live-campaign]');
if (status && window.EventSource) {
  listen(status, status.dataset.liveCampaign ? stationCounts : individualCounts, () => {
    document.dispatchEvent(new Event('camp:close-gallery'));
    createRoot(document.querySelector('main')!).render(
      <p role="alert">登录状态或活动权限已变更。<a href="/admin/projects">返回研学项目</a></p>,
    );
  });
}
