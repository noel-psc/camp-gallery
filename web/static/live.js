// @ts-check
(() => {
  'use strict';
  const status = /** @type {HTMLElement} */ (document.getElementById('live-status'));
  if (!window.EventSource) {
    status.textContent = '刷新页面查看最新进度';
    return;
  }
  const roster = status.hasAttribute('data-live-roster');
  const campaign = status.dataset.liveCampaign;
  const activity = status.dataset.liveActivity;
  const url = campaign ? `/admin/live?campaign=${campaign}${roster ? '&view=roster' : ''}` : activity ? `/admin/live?activity=${activity}` : '/admin/live';
  const desk = document.querySelector('.session-desk');
  const rows = document.querySelectorAll('.wb-row, .session-desk');

  /** @typedef {{id: number, camp?: boolean, students: number, submitted: number, assets: number, version: number}} Station */
  /** @typedef {{students: number, submitted: number, works: number, groupCount: number, groupPublished: number, campPublished: boolean, stations?: Station[]}} Period */

  /** @param {ParentNode} root @param {string} field @param {string} value */
  function text(root, field, value) {
    const target = root.querySelector(`[data-live-${field}]`);
    if (target && target.textContent !== value) target.textContent = value;
    return target;
  }

  /** @param {Period} period */
  function dashboard(period) {
    text(document, 'submitted', `${period.submitted} / ${period.students}`);
    text(document, 'groups', `${period.groupPublished} / ${period.groupCount}`);
    text(document, 'summary', `已收 ${period.works} 件作品，${period.students - period.submitted} 人未交。`);
    for (const s of period.stations || []) {
      const row = document.querySelector(`[data-live-station="${s.id}"]`);
      if (!row) continue;
      if (s.camp) text(document, 'camp', String(s.assets));
      else text(row, 'group', `${s.submitted} / ${s.students}`);
      text(row, 'assets', String(s.assets));
      const badge = text(row, 'version', s.version ? `已发布 第${s.version}版` : '未发布');
      badge?.classList.toggle('collaborative-badge-green', s.version > 0);
      badge?.classList.toggle('collaborative-badge-muted', s.version === 0);
    }
  }

  /** @param {Record<string, Period>} periods */
  function workbench(periods) {
    // The filtered workbench renders only some periods. A changed assignment
    // while disconnected needs a fresh server-rendered set of rows and actions.
    if (!desk && Object.keys(periods).length !== Number(status.dataset.liveTotal)) {
      location.reload();
      return;
    }
    for (const row of rows) {
      const p = periods[row.id];
      if (!p) {
        location.reload();
        return;
      }
      const missing = `${p.students - p.submitted} 人`;
      text(row, 'students', `${p.students} 人`);
      text(row, 'submitted', `${p.submitted} 人`);
      text(row, 'missing', missing)?.setAttribute('aria-label', `查看未交名单，${missing}`);
      text(row, 'works', `${p.works} 件`);
      if (desk) {
        text(row, 'roster', `${p.students} 人`);
        text(row, 'outstanding', p.students ? `${missing}未提交个人作品` : '尚未导入名单');
        text(row, 'unpublished', `未发布小组：${p.groupCount - p.groupPublished} 组`);
        text(row, 'finale', `全营成果${p.campPublished ? '已发布' : '未发布'}`);
      }
      text(row, 'groups', `已发布 ${p.groupPublished} / ${p.groupCount} 组`);
      text(row, 'camp', `全营成果${p.campPublished ? '已发布' : '未发布'}`);
    }
  }

  /** @type {EventSource | null} */
  let source = null;
  let timer = 0;
  let delay = 1000;

  function stop() {
    source?.close();
    source = null;
    window.clearTimeout(timer);
    timer = 0;
  }

  function accessChanged() {
    stop();
    const notice = document.createElement('p');
    notice.setAttribute('role', 'alert');
    notice.textContent = '登录状态或活动权限已变更。';
    const link = document.createElement('a');
    link.href = '/admin/workbench';
    link.textContent = '返回工作台';
    notice.append(link);
    document.querySelector('main')?.replaceChildren(notice);
  }

  async function reconnect() {
    if (!source) return;
    const rejected = source.readyState === EventSource.CLOSED;
    stop(); // disable the browser's independent fixed-delay retry
    status.textContent = '实时更新中断，正在重连。';
    timer = window.setTimeout(connect, delay + Math.random() * 500);
    delay = Math.min(30000, delay * 2);
    if (!rejected) return;
    // EventSource does not expose 401/403. Probe only after a terminal error,
    // and ignore the result if we have already reconnected or left this page.
    const attempt = timer;
    try {
      const response = await fetch(url, { method: 'HEAD', headers: { Accept: 'application/json' } });
      if (timer === attempt && [401, 403, 404].includes(response.status)) accessChanged();
    } catch {
      if (timer === attempt) status.textContent = '网络不可用，正在重连。';
    }
  }

  function watchdog() {
    window.clearTimeout(timer);
    timer = window.setTimeout(reconnect, 35000);
  }

  function connect() {
    stop();
    source = new EventSource(url);
    watchdog();
    source.addEventListener('progress', (event) => {
      if (roster) {
        status.dataset.connected = 'true';
        status.dispatchEvent(new Event('rosterchange'));
      } else {
        const periods = JSON.parse(/** @type {MessageEvent} */ (event).data);
        if (campaign && !desk) dashboard(periods[`campaign-${campaign}`]);
        else workbench(periods);
      }
      const message = roster ? '实时更新' : '进度实时更新。';
      if (status.textContent !== message) status.textContent = message;
      delay = 1000;
      watchdog();
    });
    source.addEventListener('ping', watchdog);
    source.addEventListener('renew', connect);
    source.addEventListener('access', accessChanged);
    source.onerror = reconnect;
  }

  window.addEventListener('pagehide', stop);
  window.addEventListener('pageshow', (event) => {
    if (event.persisted && status.isConnected) connect();
  });
  connect();
})();
