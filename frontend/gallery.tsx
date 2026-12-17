import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { flushSync } from 'react-dom';
import { createRoot } from 'react-dom/client';
import { dismissMenu } from './menu';

function Contents({ sections }: { sections: HTMLElement[] }) {
  const menu = useRef<HTMLDetailsElement>(null);
  useEffect(() => dismissMenu(menu.current!), []);
  return <details ref={menu} className="gallery-index">
    <summary>本页目录</summary>
    <nav aria-label="本页目录">
      {sections.map(section => <a key={section.id} href={`#${section.id}`} onClick={event => {
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
        menu.current!.open = false;
        if (section instanceof HTMLDetailsElement) section.open = true;
        section.focus({ preventScroll: true });
      }}>{section.dataset.galleryChapter}</a>)}
    </nav>
  </details>;
}

// Keep GET, browser form restoration and server-side filtering. Offer a correction
// when the two independent selectors point to different groups.
function FilterHelp({ details }: { details: HTMLDetailsElement }) {
  const [conflict, setConflict] = useState<{ group: string; station: string; href: string } | null>(null);
  useLayoutEffect(() => {
    const desktop = matchMedia('(min-width: 761px)');
    const fit = () => {
      if (!desktop.matches && details.contains(document.activeElement)) details.querySelector('summary')?.focus();
      details.open = desktop.matches;
    };
    // Do not close a filter someone already opened while the module was loading.
    if (desktop.matches) fit();
    desktop.addEventListener?.('change', fit);
    return () => desktop.removeEventListener?.('change', fit);
  }, [details]);
  useEffect(() => {
    const station = details.querySelector<HTMLSelectElement>('[name=station]');
    if (!station) return;
    const group = details.querySelector<HTMLSelectElement>('[name=group]')!;
    const kind = details.querySelector<HTMLSelectElement>('[name=kind]')!;
    const update = () => {
      const assigned = group.value && station.value && station.selectedOptions[0].dataset.group !== group.value
        ? station.querySelector<HTMLOptionElement>(`option[data-group="${group.value}"]`) : null;
      if (!assigned) {
        setConflict(null);
        return;
      }
      const query = new URLSearchParams({ group: group.value });
      if (kind.value) query.set('kind', kind.value);
      setConflict({ group: group.selectedOptions[0].text, station: assigned.text, href: `?${query}` });
    };
    update();
    details.addEventListener('change', update);
    window.addEventListener('pageshow', update);
    return () => {
      details.removeEventListener('change', update);
      window.removeEventListener('pageshow', update);
    };
  }, [details]);
  return <div role="status">{conflict && <p className="gallery-mismatch">
    {conflict.group}负责的是{conflict.station}。<a href={conflict.href}>按这个小组查看</a>
  </p>}</div>;
}

type Album = { items: HTMLElement[]; index: number; opener: HTMLElement };

function Photo({ src, title }: { src?: string; title: string }) {
  const [status, setStatus] = useState<'loading' | 'ready' | 'failed'>('loading');
  return <>
    <img id="collaborative-lightbox-img" className="collaborative-lightbox-img" src={src}
      alt={title || '作品原图'} hidden={status !== 'ready'} onLoad={() => setStatus('ready')}
      onError={() => setStatus('failed')} />
    {src && status !== 'ready' && <p role="status" className="gallery-photo-status">
      {status === 'loading' ? '正在打开原图…' : '图片没能显示。请点“打开原图”重试。'}
    </p>}
  </>;
}

function Lightbox() {
  const dialog = useRef<HTMLDialogElement>(null);
  const [album, setAlbum] = useState<Album | null>(null);
  const opener = album?.opener;
  const item = album?.items[album.index];
  const src = item?.dataset.lightboxSrc;
  const title = item?.dataset.lightboxCaption || '';
  const multiple = album && album.items.length > 1;
  const close = () => setAlbum(null);

  useEffect(() => {
    function preview(event: MouseEvent) {
      if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      if (!(event.target instanceof Element) || typeof dialog.current?.showModal !== 'function') return;
      const trigger = event.target.closest<HTMLElement>('[data-lightbox-src]');
      if (!trigger) return;
      event.preventDefault();
      for (const video of document.querySelectorAll('video')) if (!video.paused) video.pause();
      const scope = trigger.closest('.collaborative-media-grid, .collaborative-works-grid, .collaborative-panel, .gallery') || document;
      const items: HTMLElement[] = [];
      for (const link of scope.querySelectorAll<HTMLElement>('[data-lightbox-src]')) {
        if (!link.closest('[hidden]')) items.push(link);
      }
      setAlbum({ items, index: items.indexOf(trigger), opener: trigger });
    }
    document.addEventListener('click', preview);
    document.addEventListener('camp:close-gallery', close);
    return () => {
      document.removeEventListener('click', preview);
      document.removeEventListener('camp:close-gallery', close);
    };
  }, []);

  useLayoutEffect(() => {
    if (!opener) return;
    const modal = dialog.current!;
    const overflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    modal.showModal();
    return () => {
      modal.close();
      document.body.style.overflow = overflow;
      if (opener.isConnected) opener.focus({ preventScroll: true });
    };
  }, [opener]);

  function step(delta: number) {
    if (!album || !multiple) return close();
    const next = () => setAlbum(current => {
      // A queued transition can finish after the projector has changed stations.
      if (!current || current.items !== album.items) return current;
      const count = current.items.length;
      return { ...current, index: (current.index + count + delta) % count };
    });
    if (typeof document.startViewTransition === 'function' && !matchMedia('(prefers-reduced-motion: reduce)').matches) {
      document.startViewTransition(() => flushSync(next));
    } else next();
  }

  return <dialog ref={dialog} id="collaborative-lightbox" className="collaborative-lightbox" hidden={!album}
    aria-modal="true" aria-label="原图预览" aria-describedby="collaborative-lightbox-caption"
    onCancel={event => { event.preventDefault(); close(); }}
    onClick={event => { if (event.target === event.currentTarget) close(); }}
    onKeyDown={event => {
      if (event.altKey || event.ctrlKey || event.metaKey) return;
      switch (event.key) {
        case 'Tab': {
          const controls = event.currentTarget.querySelectorAll<HTMLElement>('button:not([hidden]), a[href]');
          const first = controls[0];
          const last = controls[controls.length - 1];
          if (event.shiftKey && event.target === first) last.focus();
          else if (!event.shiftKey && event.target === last) first.focus();
          else return;
          break;
        }
        case 'Escape': close(); break;
        case 'ArrowLeft': case 'PageUp': step(-1); break;
        case 'ArrowRight': case 'PageDown': step(1); break;
        default: return;
      }
      event.preventDefault();
    }}>
    <div className="collaborative-lightbox-bar">
      <button id="collaborative-lightbox-close" type="button" onClick={close}>关闭</button>
      <span className="collaborative-lightbox-hint">微信里长按图片可保存</span>
      <a id="collaborative-lightbox-original" href={src} target="_blank" rel="noopener noreferrer">打开原图</a>
    </div>
    <Photo key={src} src={src} title={title} />
    <div className="gallery-photo-nav">
      <button id="collaborative-lightbox-prev" type="button" hidden={!multiple} onClick={() => step(-1)}>上一张</button>
      <span id="collaborative-lightbox-caption" aria-live="polite" aria-atomic="true">
        {album && multiple && `${album.index + 1}/${album.items.length}${title ? ' · ' : ''}`}{title}
      </span>
      <button id="collaborative-lightbox-next" type="button" hidden={!multiple} onClick={() => step(1)}>下一张</button>
    </div>
  </dialog>;
}

const menu = document.querySelector<HTMLDetailsElement>('.collaborative-public-menu');
if (menu) dismissMenu(menu);
const index = document.getElementById('gallery-contents');
if (index) {
  const sections = Array.from(document.querySelectorAll<HTMLElement>('[data-gallery-chapter]'));
  if (sections.length > 1) createRoot(index).render(<Contents sections={sections} />);
}
const help = document.getElementById('gallery-filter-help');
if (help) createRoot(help).render(<FilterHelp details={help.closest('details')!} />);
const lightbox = document.getElementById('gallery-lightbox');
if (lightbox) {
  // Only these three pages have a fixed, server-rendered collection. The editor
  // and projector can add photos after the gallery module has loaded.
  const collection = document.querySelector('.gallery-course, .gallery-station, .gallery-exhibit');
  if (!collection || collection.querySelector('[data-lightbox-src]')) createRoot(lightbox).render(<Lightbox />);
}
