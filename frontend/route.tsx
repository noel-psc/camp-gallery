import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { createRoot } from 'react-dom/client';

type Station = {
  no: number; order: number; name: string; group?: number; mapGroup?: number;
  published: boolean; finale: boolean; hasTask?: boolean;
  x: number; y: number; label: [number, number, 'start' | 'end' | 'middle', string];
  mapX?: number; mapY?: number; detailDem?: string; detailPhoto?: string;
};
type Route = { active: number; share: string; stations: Station[] };
type View = 'sandbox' | 'bands' | 'course';
type FlatMap = { select(no: number): void };
type Selection = { active: number; choose: (no: number) => void };

declare global {
  interface Window {
    CollaborativeMap3D?: { selectStation(no: number): void; stopTour(): void };
    __collaborativeOnStationSelect?: (no: number) => void;
  }
}

const route: Route = JSON.parse(document.getElementById('route-data')!.textContent!);
const tools = document.getElementById('route-tools')!;
const current = document.getElementById('route-current')!;
const strip = document.getElementById('route-stations')!;
const course = document.getElementById('collaborative-course')!;
const scroll = course.querySelector<HTMLElement>('.collaborative-course-scroll')!;
const pins = course.querySelector<SVGGElement>('#route-pins')!;
const sandbox = document.getElementById('collaborative-sandbox');
const terrain = document.querySelectorAll<HTMLElement>('[data-route-terrain]');
const elevation = document.getElementById('collaborative-elevation');
const caption = document.querySelector<HTMLElement>('.collaborative-map-caption');
const feedback = document.getElementById('route-feedback');

// The renderer owns the canvas, floating labels, tour and terrain controls. It reads
// the strip once at startup. Renderer selections must not restart the camera or tour.
function useTerrain(onSelect: (no: number) => void, setView: React.Dispatch<React.SetStateAction<View>>) {
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (!sandbox) return;
    const stage = document.getElementById('collaborative-map-stage')!;
    const viewport = document.getElementById('collaborative-map-viewport')!;
    window.__collaborativeOnStationSelect = onSelect;
    function fallback() {
      if (window.__collaborativeOnStationSelect !== onSelect) return;
      viewport.classList.add('is-failed');
      const status = document.getElementById('collaborative-map-status')!;
      status.textContent = '三维沙盘加载失败，可查看分层设色或十站路线。';
      status.classList.add('is-error');
      status.hidden = false;
      setFailed(true);
      setView(view => view === 'sandbox' ? 'course' : view);
    }
    import(stage.dataset.moduleUrl!).then(() => {
      // WebGL and terrain download failures are handled inside the module.
      if (viewport.classList.contains('is-failed')) fallback();
      else terrain.forEach(el => el.removeAttribute('inert'));
    }, fallback);
    return () => { delete window.__collaborativeOnStationSelect; };
  }, [onSelect, setView]);
  return failed;
}

function useElevation(visible: boolean, active: number, choose: (no: number) => void) {
  const map = useRef<FlatMap | null>(null);
  const selected = useRef(active);
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    if (!visible || !elevation || map.current) return;
    const el = elevation;
    const controller = new AbortController();
    const status = el.querySelector<HTMLElement>('[role=status]')!;
    const button = el.querySelector<HTMLButtonElement>('[data-retry]')!;
    status.hidden = false;
    status.textContent = '正在加载分层设色地图…';
    button.hidden = true;
    button.onclick = () => setRetry(n => n + 1);
    async function start() {
      // Go resolves this module's fingerprinted URL at runtime for historical courses.
      const { createElevationMap } = await import(el.dataset.moduleUrl!);
      const loaded = await createElevationMap(el, route.stations, choose, controller.signal);
      if (controller.signal.aborted) return;
      map.current = loaded;
      status.hidden = true;
      loaded.select(selected.current);
    }
    start().catch(() => {
      if (controller.signal.aborted) return;
      status.textContent = '地形图加载失败。';
      button.hidden = false;
    });
    return () => controller.abort();
  }, [visible, retry]);
  useLayoutEffect(() => {
    selected.current = active;
    map.current?.select(active);
  }, [active]);
  return map;
}

function label(station: Station) {
  const group = station.finale ? '，全营共同终点' : station.group ? `，第${station.group}组` : '，教学站';
  return `第${station.order}站 ${station.name}${group}`;
}

// Go provides history order. The stable key (e.g. 6 for the fifth stop, 静宁)
// identifies the panel, URL, terrain assets and camera target, never the timeline.
const arrows = <g className="collaborative-course-arrows" aria-hidden="true">
  {route.stations.map((stop, i) => {
    if (!i) return null;
    const prev = route.stations[i - 1];
    const angle = Math.atan2(stop.y - prev.y, stop.x - prev.x) * 180 / Math.PI;
    return <path key={stop.no} d="M10 0L-9 -8L-5 0L-9 8Z"
      transform={`translate(${(prev.x + stop.x) / 2} ${(prev.y + stop.y) / 2}) rotate(${angle})`} />;
  })}
</g>;

function CoursePins({ active, choose }: Selection) {
  return <>{arrows}{route.stations.map(station => {
    const { no, order, published, finale, x, y, label: [tx, ty, anchor, name] } = station;
    const selected = active === no;
    return <g key={no} role="button" tabIndex={0} aria-label={label(station)} aria-pressed={selected}
      aria-controls="route-station" data-station-select={no} data-station-no={no}
      className={`collaborative-map-node${published ? ' is-published' : ''}${selected ? ' is-active' : ''}`}
      onClick={() => choose(no)} onKeyDown={event => {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          if (!event.repeat) choose(no);
        }
      }}>
      <circle className="collaborative-map-node-halo" cx={x} cy={y} r={25} />
      {finale && <circle className="collaborative-map-node-finale-ring" cx={x} cy={y} r={21} />}
      <circle className="collaborative-map-node-ring" cx={x} cy={y} r={16} />
      <text className="collaborative-map-node-num" x={x} y={y}>{order}</text>
      <text className="collaborative-map-node-name" x={tx} y={ty} textAnchor={anchor}>{name}</text>
      {station.mapGroup && sandbox && <text className="route-pin-group" x={tx} y={ty} textAnchor={anchor}
        dy={no === 5 ? '-1.8em' : '1.8em'}>第{station.mapGroup}组</text>}
    </g>;
  })}</>;
}

function StationStrip({ active, choose }: Selection) {
  return route.stations.map(station => {
    const { no, order, name, mapGroup, mapX, mapY, published, finale, detailDem, detailPhoto } = station;
    const selected = no === active;
    return <button key={no} type="button" className={`collaborative-order-btn${selected ? ' is-active' : ''}`}
      aria-label={label(station)} aria-pressed={selected} aria-controls="route-station" onClick={() => choose(no)}
      data-station-no={no} data-station-select={no} data-history-order={order} data-name={name}
      data-map-x={mapX} data-map-y={mapY} data-group-no={mapGroup} data-published={published} data-finale={finale}
      data-detail-dem={detailDem} data-detail-photo={detailPhoto}>
      <small>{String(order).padStart(2, '0')}</small>
      <strong>{name}</strong>
    </button>;
  });
}

function centerPin() {
  const pin = pins.querySelector('.is-active .collaborative-map-node-ring')!.getBoundingClientRect();
  const box = scroll.getBoundingClientRect();
  scroll.scrollTo(scroll.scrollLeft + pin.x + pin.width / 2 - box.x - box.width / 2,
    scroll.scrollTop + pin.y + pin.height / 2 - box.y - box.height / 2);
}

function RouteWorkspace() {
  const [active, setActive] = useState(route.active);
  const [view, setView] = useState<View>(sandbox ? 'sandbox' : 'course');
  const [enlarged, setEnlarged] = useState(false);
  const selected = route.stations.find(station => station.no === active)!;
  const stationURL = `${route.share}/station/${active}`;
  const three = view === 'sandbox';
  const flat = view === 'bands';
  const failed = useTerrain(setActive, setView);
  const flatMap = useElevation(flat, active, no => {
    setActive(no);
    window.CollaborativeMap3D?.selectStation(no);
  });

  // Keep the original Go stories and links in the document, including before JS loads.
  useLayoutEffect(() => {
    const panel = document.querySelector<HTMLElement>(`[data-station-panel="${active}"]`)!;
    const link = document.querySelector<HTMLAnchorElement>(`.collaborative-station-row-link[data-station-no="${active}"]`)!;
    panel.hidden = false;
    link.classList.add('is-active');
    link.setAttribute('aria-current', 'step');
    return () => {
      panel.hidden = true;
      link.classList.remove('is-active');
      link.removeAttribute('aria-current');
    };
  }, [active]);

  useLayoutEffect(() => {
    terrain.forEach(el => { el.hidden = !three; });
    if (feedback) feedback.hidden = flat || (!three && !failed);
    if (elevation) elevation.hidden = !flat;
    if (caption) caption.hidden = flat;
    course.hidden = view !== 'course';
  }, [three, flat, failed, view]);

  useLayoutEffect(() => {
    course.classList.toggle('is-enlarged', enlarged);
    if (view === 'course' && enlarged) centerPin();
  }, [active, enlarged, view]);

  function choose(no: number) {
    if (no === active && enlarged && view === 'course') centerPin();
    if (no === active && flat) flatMap.current?.select(no);
    setActive(no);
    window.CollaborativeMap3D?.selectStation(no);
  }

  return <>
    <CoursePins active={active} choose={choose} />
    {createPortal(<StationStrip active={active} choose={choose} />, strip)}
    {createPortal(<>
      {sandbox && <div className="collaborative-map-choice" role="group" aria-label="地图类型">
        {failed ? <a href={`${route.share}?station=${active}`}>重试沙盘</a> :
          <button type="button" aria-controls="collaborative-sandbox" aria-pressed={three} onClick={() => setView('sandbox')}>三维沙盘</button>}
        <button type="button" id="collaborative-mode-bands" aria-controls="collaborative-elevation" aria-pressed={flat}
          onClick={() => { window.CollaborativeMap3D?.stopTour(); setView('bands'); }}>分层设色</button>
        <button type="button" aria-controls="collaborative-course" aria-pressed={view === 'course'}
          onClick={() => { window.CollaborativeMap3D?.stopTour(); setView('course'); }}>十站路线</button>
      </div>}
      {view === 'course' && <button type="button" id="collaborative-course-zoom" aria-controls="route-pins"
        aria-pressed={enlarged} aria-label="放大路线或查看全图" onClick={() => setEnlarged(value => !value)}>
        {enlarged ? '查看全图' : '放大路线'}
      </button>}
      <span className="collaborative-sr-only" role="status">已选{label(selected)}</span>
    </>, tools)}
    {createPortal(<>
      <a className="route-current-link" href={stationURL}>
        <span>第{selected.order}站</span> {selected.name}{selected.group && <span>第{selected.group}组</span>}
        {selected.finale && <span>全营终点</span>}
      </a>
      {selected.hasTask && <a href={`${stationURL}#task`} aria-label={`查看${selected.name}的课堂任务`}>查看任务</a>}
    </>, current)}
  </>;
}

createRoot(pins).render(<RouteWorkspace />);
