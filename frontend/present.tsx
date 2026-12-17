import { useEffect, useLayoutEffect, useRef, useState, type MouseEvent } from 'react';
import { flushSync } from 'react-dom';
import { createRoot } from 'react-dom/client';

type Mode = 'history' | 'report' | 'finale';
type Stop = { url: string; name: string; order: number; mode: Mode; published: boolean };
type Lesson = { historical: boolean; time: string; place: string; story: string; question: string; task: string };
type Item = { kind: 'image' | 'video' | 'doc' | 'note'; url: string; label: string; title: string; body: string; caption: string };
type Slide = Item | { kind: 'text'; title?: string; body: string };
type Report = { title: string; version: number; slides: Slide[] };
type Projection = {
  current: string;
  detail: string;
  badge: string;
  pending: string;
  stops: Stop[];
  lesson?: Lesson;
  report?: Report;
};

type Destination = { stop: Stop; works: boolean };

function readProjection(page: Document): Projection | null {
  const data = page.getElementById('present-data')?.textContent;
  return data ? JSON.parse(data) : null;
}

function stopMedia() {
  document.dispatchEvent(new Event('camp:close-gallery'));
  for (const video of document.querySelectorAll('video')) {
    if (!video.paused) video.pause();
  }
}

function LessonView({ lesson }: { lesson: Lesson }) {
  const place = [lesson.time, lesson.place].filter(Boolean).join(' · ');
  return <>
    {place && <h2>{place}</h2>}
    {lesson.story && <div className="collaborative-present-story" tabIndex={0}>{lesson.story}</div>}
    {lesson.story && lesson.question && <p><strong>想一想：</strong>{lesson.question}</p>}
    {lesson.task && <p className="collaborative-present-story"><strong>课堂任务：</strong>{lesson.task}</p>}
  </>;
}

function Picture({ item }: { item: Item }) {
  const [failed, setFailed] = useState(false);
  if (failed) return <span>预览图未加载，查看原图</span>;
  return <img alt={item.title || '作品原图'} src={`${item.url}?size=preview`} decoding="async"
    srcSet={`${item.url}?size=preview 480w, ${item.url}?size=medium 1280w`} sizes="(min-width: 900px) 64vw, 94vw"
    onError={() => setFailed(true)} />;
}

function Work({ item, active }: { item: Item; active: boolean }) {
  const title = [item.label, item.title].filter(Boolean).join(' · ');
  return <>
    {item.kind === 'image' && <a href={item.url} data-lightbox-src={item.url} data-lightbox-caption={title}>
      {active && <Picture item={item} />}
    </a>}
    {item.kind === 'video' && <div>
      <video controls playsInline preload="none" data-collaborative-video="" src={item.url} aria-label={title || '作品视频'} />
      <div className="video-fallback-tip" hidden>视频无法播放，<a href={`${item.url}?download=1`}>下载视频</a></div>
    </div>}
    <div>
      {title && <h3>{title}</h3>}
      {item.kind === 'doc' && <a className="collaborative-btn" href={`${item.url}?download=1`}>下载 DOCX</a>}
      {item.body && <div className="collaborative-present-story" tabIndex={0}>{item.body}</div>}
      {item.caption && <p>{item.caption}</p>}
    </div>
  </>;
}

function ReportView({ report, index, turn }: { report: Report; index: number; turn: (delta: number) => void }) {
  const count = report.slides.length;
  return <section id="collaborative-present-report" aria-labelledby="report-title" aria-roledescription="幻灯片展示">
    <div className="report-heading">
      <h2 id="report-title">{report.title}</h2>
      {count > 1 && <div id="collaborative-slide-controls" className="present-tools">
        <button type="button" id="collaborative-slide-prev" disabled={index === 0} onClick={() => turn(-1)}>上一件</button>
        <span id="collaborative-slide-count" aria-live="polite" aria-atomic="true">{index + 1} / {count}</span>
        <button type="button" id="collaborative-slide-next" disabled={index === count - 1} onClick={() => turn(1)}>下一件</button>
      </div>}
    </div>
    {report.slides.map((slide, i) => <div key={i} data-slide="" data-kind={slide.kind} hidden={index !== i}
      className={slide.kind === 'text' ? undefined : 'collaborative-media-item'}
      role="group" aria-roledescription="幻灯片" aria-label={`第 ${i + 1} 件，共 ${count} 件`}>
      {slide.kind === 'text' ? <>
        {slide.title && <h3>{slide.title}</h3>}
        <div className="collaborative-present-story" tabIndex={0}>{slide.body}</div>
      </> : <Work item={slide} active={index === i} />}
    </div>)}
  </section>;
}

function Projector({ initial }: { initial: Projection }) {
  const [{ page, works, index }, setView] = useState(() => ({
    page: initial,
    works: !initial.lesson || initial.stops.some(stop => stop.url === initial.current && stop.mode === 'finale'),
    index: 0,
  }));
  const at = page.stops.findIndex(stop => stop.url === page.current);
  const current = page.stops[at];
  const mode = works ? current.mode : 'history';
  const report = works ? page.report : undefined;
  const [mapOpen, setMapOpen] = useState(false);
  const [fullscreen, setFullscreen] = useState(!!document.fullscreenElement);
  const [fullscreenError, setFullscreenError] = useState('');
  const [loading, setLoading] = useState('');
  const [failed, setFailed] = useState<Destination | null>(null);
  const request = useRef<AbortController | null>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const previousStop = useRef(page.current);
  const mapButton = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    function sync() {
      setFullscreen(!!document.fullscreenElement);
      setFullscreenError('');
    }
    function restore(event: PageTransitionEvent) {
      if (event.persisted) location.reload();
    }
    document.addEventListener('fullscreenchange', sync);
    window.addEventListener('pageshow', restore);
    window.addEventListener('pagehide', stopMedia);
    return () => {
      request.current?.abort();
      document.removeEventListener('fullscreenchange', sync);
      window.removeEventListener('pageshow', restore);
      window.removeEventListener('pagehide', stopMedia);
    };
  }, []);

  useLayoutEffect(() => {
    if (page.current !== previousStop.current) {
      heading.current?.focus({ preventScroll: true });
      previousStop.current = page.current;
    }
    window.scrollTo({ top: 0, behavior: 'instant' });
  }, [page, mode, index]);

  async function toggleFullscreen() {
    if (!document.fullscreenEnabled) return;
    try {
      if (document.fullscreenElement) await document.exitFullscreen();
      else await document.documentElement.requestFullscreen();
    } catch (error) {
      if (!(error instanceof TypeError || error instanceof DOMException)) throw error;
      setFullscreenError(document.fullscreenElement ? '未能退出全屏，请按 Esc。' : '浏览器未能开启全屏，请使用浏览器的全屏菜单。');
    }
  }

  function leaveSlide() {
    stopMedia();
    request.current?.abort();
    request.current = null;
    setLoading('');
    setFailed(null);
    setMapOpen(false);
    setFullscreenError('');
  }

  // Only the signed-off projection data is read from each response. Keep the
  // fullscreen document, not a cache of previously visited publications.
  async function visit(stop: Stop | undefined, showWorks = works) {
    if (!stop) return;
    leaveSlide();
    const controller = new AbortController();
    request.current = controller;
    const { signal } = controller;
    setLoading(stop.name);
    try {
      const response = await fetch(stop.url, { signal, cache: 'no-store' });
      if (signal.aborted) return;
      if (response.status === 404 || response.status === 403) {
        location.assign(stop.url);
        return;
      }
      if (!response.ok) {
        setFailed({ stop, works: showWorks });
        return;
      }
      const html = await response.text();
      if (signal.aborted) return;
      const doc = new DOMParser().parseFromString(html, 'text/html');
      const next = readProjection(doc);
      if (!next || next.current !== stop.url) {
        location.assign(stop.url);
        return;
      }
      stopMedia();
      history.replaceState(null, '', next.current);
      document.title = doc.title;
      const sameEdition = next.current === page.current && next.report?.version === page.report?.version;
      setView({ page: next, works: showWorks || !next.lesson, index: sameEdition ? index : 0 });
    } catch (error) {
      if (signal.aborted) return;
      if (!(error instanceof TypeError || error instanceof SyntaxError)) throw error;
      setFailed({ stop, works: showWorks });
    } finally {
      if (!signal.aborted) {
        request.current = null;
        setLoading('');
      }
    }
  }

  function turn(delta: number) {
    const next = index + delta;
    if (!report || next < 0 || next >= report.slides.length) {
      void visit(page.stops[at + delta]);
      return;
    }
    leaveSlide();
    const count = report.slides.length;
    function advance() {
      // A new station can arrive while the browser is taking its snapshot.
      setView(view => {
        if (view.page !== page || !view.works) return view;
        const target = view.index + delta;
        return target >= 0 && target < count ? { ...view, index: target } : view;
      });
    }
    if (typeof document.startViewTransition === 'function' && !matchMedia('(prefers-reduced-motion: reduce)').matches) {
      document.startViewTransition(() => flushSync(advance));
    } else {
      advance();
    }
  }

  useEffect(() => {
    function keydown(event: KeyboardEvent) {
      if (event.defaultPrevented || event.altKey || event.metaKey || event.ctrlKey ||
          document.querySelector('#collaborative-lightbox:not([hidden])')) return;
      if (event.target instanceof HTMLVideoElement && event.key.startsWith('Arrow')) return;
      if (event.target instanceof HTMLElement && event.target.classList.contains('collaborative-present-story') &&
          (event.key === 'ArrowUp' || event.key === 'ArrowDown')) return;
      switch (event.key) {
        case 'f': case 'F': void toggleFullscreen(); break;
        case 'ArrowUp': void visit(page.stops[at - 1]); break;
        case 'ArrowDown': void visit(page.stops[at + 1]); break;
        case 'ArrowLeft': case 'PageUp': turn(-1); break;
        case 'ArrowRight': case 'PageDown': turn(1); break;
        case 'Escape':
          if (!mapOpen) return;
          setMapOpen(false);
          mapButton.current?.focus();
          break;
        default: return;
      }
      event.preventDefault();
    }
    document.addEventListener('keydown', keydown);
    return () => document.removeEventListener('keydown', keydown);
  });

  function jump(stop: Stop, showWorks = works) {
    return (event: MouseEvent<HTMLAnchorElement>) => {
      if (event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return;
      event.preventDefault();
      void visit(stop, showWorks);
    };
  }

  function workMode(value: 'report' | 'finale', label: string) {
    if (current.mode === value) {
      return <button type="button" data-mode={value} aria-current={mode === value || undefined}
        onClick={() => visit(current, true)}>{label}</button>;
    }
    const first = page.stops.find(stop => stop.mode === value);
    return first && <a data-mode={value} href={first.url} onClick={jump(first, true)}>{label}</a>;
  }

  function neighbor(delta: -1 | 1) {
    const stop = page.stops[at + delta];
    if (!stop) return null;
    const previous = delta === -1;
    return <a id={`collaborative-present-${previous ? 'prev' : 'next'}`} data-jump="" href={stop.url} onClick={jump(stop)}>
      {page.lesson ? (previous ? '上一站' : '下一站') : (previous ? `← ${stop.name}` : `${stop.name} →`)}
    </a>;
  }

  return <div id="collaborative-present-shell" className="collaborative-present-shell" data-finale={current.mode === 'finale'} aria-busy={!!loading}>
    <header className="collaborative-present-bar">
      <nav className="present-tools" aria-label="展示内容">
        {page.lesson && <button type="button" data-mode="history" aria-current={mode === 'history' || undefined}
          onClick={() => { leaveSlide(); setView({ page, works: false, index }); }}>{page.lesson.historical ? '历史讲解' : '站点讲解'}</button>}
        {workMode('report', '小组汇报')}
        {workMode('finale', '全营总结')}
      </nav>
      <div className="present-tools">
        {page.stops.length > 1 && <button type="button" ref={mapButton} id="collaborative-present-map-toggle"
          aria-controls="collaborative-present-map" aria-expanded={mapOpen} onClick={() => { stopMedia(); setMapOpen(!mapOpen); }}>
          {page.lesson ? '全部站点' : '选择成果'}
        </button>}
        {document.fullscreenEnabled && <button type="button" id="collaborative-present-fullscreen" onClick={toggleFullscreen}>
          {fullscreen ? '退出全屏' : '全屏'}
        </button>}
        <a href={page.detail} onClick={stopMedia}>退出投屏</a>
      </div>
    </header>
    <nav id="collaborative-present-map" aria-label={page.lesson ? '按课程顺序选择站点' : '选择成果'} hidden={!mapOpen}>
      {page.stops.map(stop => <a key={stop.url} data-jump="" href={stop.url} onClick={jump(stop)}
        aria-current={stop === current ? 'page' : undefined}>
        <strong>{page.lesson && `${stop.order}. `}{stop.name}</strong>
        <small>{stop.mode === 'history' ? '教学站' : stop.published ? '已发布' : '整理中'}</small>
      </a>)}
    </nav>
    <div className="collaborative-present-heading">
      <h1 className="collaborative-present-title" tabIndex={-1} ref={heading}>{current.name}</h1>
      <span>{page.badge}</span>
      <div className="present-tools">{neighbor(-1)}{neighbor(1)}</div>
    </div>
    <div role="status" className="present-status">
      {loading ? `正在打开${loading}…` : failed ? <>{failed.stop.name}未能打开，仍在展示{current.name}。
        <button type="button" onClick={() => visit(failed.stop, failed.works)}>重试</button></> : fullscreenError}
    </div>
    <main className="collaborative-present-stage">
      {report ? <ReportView key={`${page.current}:${report.version}`} report={report} index={index} turn={turn} /> :
        <section id={page.lesson ? 'collaborative-present-history' : undefined}>
          {page.lesson && <LessonView lesson={page.lesson} />}
          {page.pending && <p className="present-pending">{page.pending}</p>}
        </section>}
    </main>
    <footer className="collaborative-present-help">
      ← → 或翻页笔翻页　↑ ↓ {page.lesson ? '切换站点' : '切换成果'}{document.fullscreenEnabled && '　F 全屏'}　Esc 关闭大图
    </footer>
  </div>;
}

const initial = readProjection(document);
if (initial) createRoot(document.getElementById('present')!).render(<Projector initial={initial} />);
