export type Station = {
  id: number;
  camp?: boolean;
  students: number;
  submitted: number;
  assets: number;
  groupAssets: number;
  version: number;
};

export type Period = {
  students: number;
  submitted: number;
  works: number;
  rosterRevision?: string;
  groupCount: number;
  groupSubmitted: number;
  groupPublished: number;
  campPublished: boolean;
  stations?: Station[];
};

export function listen(status: HTMLElement, progress: (status: HTMLElement, period: Period) => void, revoked: () => void) {
  const { liveCampaign, liveActivity } = status.dataset;
  const roster = status.hasAttribute('data-live-roster');
  const key = liveCampaign ? `campaign-${liveCampaign}` : `activity-${liveActivity}`;
  const url = liveCampaign ? `/admin/live?campaign=${liveCampaign}${roster ? '&view=roster' : ''}`
    : `/admin/live?activity=${liveActivity}`;
  let source: EventSource | null = null;
  let delay = 1000;
  let timer = 0;
  let probe: AbortController | undefined;

  function stop() {
    source?.close();
    source = null;
    probe?.abort();
    probe = undefined;
    window.clearTimeout(timer);
  }

  function revoke() {
    stop();
    window.removeEventListener('pagehide', stop);
    window.removeEventListener('pageshow', resume);
    revoked();
  }

  function watchdog() {
    window.clearTimeout(timer);
    timer = window.setTimeout(reconnect, 35000);
  }

  async function reconnect() {
    if (!source) return;
    const rejected = source.readyState === EventSource.CLOSED;
    stop(); // Don't let the browser retry in parallel with the delayed reconnect.
    status.textContent = '正在重连…';
    timer = window.setTimeout(connect, delay + Math.random() * 500);
    delay = Math.min(30000, delay * 2);
    if (!rejected) return;

    // EventSource hides the HTTP status. Only probe terminal failures, and
    // ignore a late response after pagehide or the next connection attempt.
    const { signal } = probe = new AbortController();
    try {
      const response = await fetch(url, { method: 'HEAD', signal, headers: { Accept: 'application/json' } });
      if (!signal.aborted && (response.redirected || [401, 403, 404].includes(response.status))) revoke();
    } catch {
      if (!signal.aborted) status.textContent = '网络不可用，正在重连…';
    }
  }

  function connect() {
    stop();
    const stream = new EventSource(url);
    source = stream;
    watchdog();
    stream.addEventListener('progress', event => {
      if (stream !== source) return;
      delay = 1000;
      watchdog();
      status.dataset.connected = 'true';
      if (roster) {
        // The roster fetches its own authorized view; the event has no student data.
        status.dispatchEvent(new Event('rosterchange'));
      } else {
        const data: Record<string, Period> = JSON.parse((event as MessageEvent<string>).data);
        progress(status, data[key]);
      }
      const message = roster ? '实时更新' : '数量实时更新';
      if (status.textContent !== message) status.textContent = message;
    });
    stream.addEventListener('ping', watchdog);
    stream.addEventListener('renew', connect);
    stream.addEventListener('access', revoke);
    stream.onerror = reconnect;
  }

  function resume(event: PageTransitionEvent) {
    if (event.persisted && status.isConnected) connect();
  }
  window.addEventListener('pagehide', stop);
  window.addEventListener('pageshow', resume);
  connect();
}
