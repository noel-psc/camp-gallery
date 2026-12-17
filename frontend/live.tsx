import { createRoot } from 'react-dom/client';
import { listFilter } from './workspace/filter';
import { listen, type Period } from './workspace/stream';

function periodCounts(period: Period) {
  for (const key of ['students', 'submitted', 'works'] as const) {
    const count = document.querySelector(`[data-live-${key}]`);
    if (count) count.textContent = String(period[key]);
  }
}

function individualCounts(status: HTMLElement, period: Period) {
  const { students, submitted, works, rosterRevision } = status.dataset;
  periodCounts(period);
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
    if (!document.querySelector('[data-live-received]')) return;
  }
  // Do not touch the selected station, draft fields or version used to save it.
  periodCounts(period);
  const groups = document.querySelector('[data-live-groups]');
  if (groups) groups.textContent = `${period.groupPublished} / ${period.groupCount} 组已发布`;
  const received = document.querySelector('[data-live-received]');
  if (received) {
    received.textContent = String(period.groupSubmitted);
    document.querySelector('[data-live-pending]')!.textContent = String(period.groupCount - period.groupSubmitted);
  }
  for (const { id, camp, submitted, students, assets, groupAssets, version } of stations) {
    if (camp) {
      const count = document.querySelector('[data-live-camp-assets]');
      if (count) count.textContent = String(assets);
    }
    const row = document.querySelector(`[data-live-station="${id}"]`);
    if (row) {
      const count = row.querySelector('[data-station-count]')!;
      if (camp) count.textContent = `全营上传 ${assets} 件`;
      else if (received) {
        count.textContent = groupAssets ? `已提交 ${groupAssets} 件` : '待提交';
        row.setAttribute('data-received', String(groupAssets > 0));
      } else count.textContent = `已交 ${submitted} / ${students} 人 · ${assets} 件`;
      row.querySelector('[data-station-edition]')!.textContent = version ? `已发布第${version}版` : '未发布';
    }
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
