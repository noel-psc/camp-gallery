(() => {
  'use strict';

  function pauseAllVideos() {
    document.querySelectorAll('video').forEach((video) => {
      try {
        if (!video.paused) video.pause();
      } catch {
        // Ignore media state errors on detached elements.
      }
    });
  }

  // Capture media events from subsequent presentation stations too.
  function videoFallback(event) {
    const video = event.target;
    if (!video.matches?.('video[data-collaborative-video]')) return;
    if (event.type === 'loadedmetadata' && video.videoWidth) return;
    const tip = video.parentElement.querySelector('.video-fallback-tip');
    if (tip) tip.hidden = false;
  }
  document.addEventListener('error', videoFallback, true);
  document.addEventListener('loadedmetadata', videoFallback, true);

  const menu = document.querySelector('.collaborative-public-menu');
  if (menu) {
    document.addEventListener('click', event => {
      if (!menu.contains(event.target)) menu.open = false;
    });
    menu.addEventListener('keydown', event => {
      if (event.key === 'Escape') {
        menu.open = false;
        menu.querySelector('summary').focus();
      }
    });
  }
  const filters = document.querySelector('.collaborative-exhibit-filter details');
  if (filters) {
    const desktop = matchMedia('(min-width: 761px)');
    const fit = () => { filters.open = desktop.matches; };
    fit();
    desktop.addEventListener?.('change', fit);
  }

  function switchView(update) {
    if (document.startViewTransition && !matchMedia('(prefers-reduced-motion: reduce)').matches) {
      document.startViewTransition(update);
    } else {
      update();
    }
  }

  // Lightbox for full-size photo viewing with gallery prev/next cycling and scroll lock.
  const lightbox = document.getElementById('collaborative-lightbox');
  const lightboxImg = document.getElementById('collaborative-lightbox-img');
  const lightboxCaption = document.getElementById('collaborative-lightbox-caption');
  const lightboxOrig = document.getElementById('collaborative-lightbox-original');
  const lightboxClose = document.getElementById('collaborative-lightbox-close');
  const lightboxPrev = document.getElementById('collaborative-lightbox-prev');
  const lightboxNext = document.getElementById('collaborative-lightbox-next');
  let lightboxGroup = [];
  let lightboxIndex = 0;
  let lastOpener = null;

  function renderLightboxItem(index) {
    if (!lightboxGroup.length) return;
    lightboxIndex = (index + lightboxGroup.length) % lightboxGroup.length;
    const item = lightboxGroup[lightboxIndex];
    lightboxImg.src = item.dataset.lightboxSrc;
    lightboxImg.alt = item.dataset.lightboxCaption || '作品大图';
    const captionText = item.dataset.lightboxCaption || '';
    if (lightboxCaption) {
      lightboxCaption.textContent = lightboxGroup.length > 1
        ? `${lightboxIndex + 1}/${lightboxGroup.length}${captionText ? ' · ' + captionText : ''}`
        : captionText;
    }
    if (lightboxOrig) lightboxOrig.href = item.dataset.lightboxSrc;
    const multi = lightboxGroup.length > 1;
    if (lightboxPrev) lightboxPrev.hidden = !multi;
    if (lightboxNext) lightboxNext.hidden = !multi;
  }

  function closeLightbox() {
    if (!lightbox) return;
    lightbox.hidden = true;
    document.body.style.overflow = '';
    if (lightboxImg) lightboxImg.removeAttribute('src');
    lightboxGroup = [];
    if (lastOpener && typeof lastOpener.focus === 'function') {
      lastOpener.focus();
    }
    lastOpener = null;
  }

  if (lightbox && lightboxImg) {
    document.addEventListener('click', (event) => {
      const trigger = event.target.closest('[data-lightbox-src]');
      if (!trigger) return;
      event.preventDefault();
      pauseAllVideos();
      lastOpener = trigger;
      const scope = trigger.closest('.collaborative-media-grid, .collaborative-works-grid, .collaborative-panel') || document;
      lightboxGroup = Array.from(scope.querySelectorAll('[data-lightbox-src]'));
      const idx = Math.max(0, lightboxGroup.indexOf(trigger));
      renderLightboxItem(idx);
      lightbox.hidden = false;
      document.body.style.overflow = 'hidden';
      lightboxClose?.focus?.();
    });
    const stepImage = delta => switchView(() => renderLightboxItem(lightboxIndex + delta));
    lightboxPrev?.addEventListener('click', () => stepImage(-1));
    lightboxNext?.addEventListener('click', () => stepImage(1));
    lightboxClose?.addEventListener('click', closeLightbox);
    lightbox.addEventListener('click', (event) => {
      if (event.target === lightbox) closeLightbox();
    });
    document.addEventListener('keydown', (event) => {
      if (lightbox.hidden) return;
      if (event.key === 'Escape') {
        event.preventDefault();
        closeLightbox();
      } else if (['ArrowLeft', 'ArrowRight', 'PageUp', 'PageDown'].includes(event.key)) {
        event.preventDefault();
        if (lightboxGroup.length === 1) closeLightbox();
        else stepImage(event.key === 'ArrowLeft' || event.key === 'PageUp' ? -1 : 1);
      }
    });
  }

  // Route workspace synchronization between 3D sand-table map, order strip, and station card.
  const mapWorkspace = document.getElementById('collaborative-map-workspace');
  if (mapWorkspace) {
    const nodes = Array.from(mapWorkspace.querySelectorAll('[data-station-no]'));
    const cards = Array.from(mapWorkspace.querySelectorAll('[data-station-panel]'));

    function selectStation(stationNo, fromMap) {
      pauseAllVideos();
      nodes.forEach((el) => {
        const active = el.dataset.stationNo === String(stationNo);
        el.classList.toggle('is-active', active);
        if (el.hasAttribute('data-station-select')) {
          el.setAttribute('aria-pressed', active ? 'true' : 'false');
        }
      });
      cards.forEach((panel) => {
        panel.hidden = panel.dataset.stationPanel !== String(stationNo);
      });
      if (!fromMap) {
        window.CollaborativeMap3D?.selectStation(stationNo);
      }
    }

    const stage = document.getElementById('collaborative-map-stage');
    const course = document.getElementById('collaborative-course');
    const sandbox = document.getElementById('collaborative-sandbox');
    const zoom = document.getElementById('collaborative-course-zoom');
    const points = course.querySelector('.collaborative-map-route-line').points;
    const arrows = course.querySelector('.collaborative-course-arrows');
    for (let i = 1; i < points.numberOfItems; i++) {
      const a = points.getItem(i - 1), b = points.getItem(i);
      const angle = Math.atan2(b.y - a.y, b.x - a.x) * 180 / Math.PI;
      const arrow = document.createElementNS('http://www.w3.org/2000/svg', 'path');
      arrow.setAttribute('d', 'M10 0L-9 -8L-5 0L-9 8Z');
      arrow.setAttribute('transform', `translate(${(a.x + b.x) / 2} ${(a.y + b.y) / 2}) rotate(${angle})`);
      arrows.appendChild(arrow);
    }
    zoom.addEventListener('click', () => {
      const enlarged = course.classList.toggle('is-enlarged');
      zoom.setAttribute('aria-pressed', String(enlarged));
      zoom.textContent = enlarged ? '查看全图' : '放大路线';
      if (enlarged) {
        const scroll = course.querySelector('.collaborative-course-scroll');
        const pin = scroll.querySelector('.is-active .collaborative-map-node-ring').getBoundingClientRect();
        const box = scroll.getBoundingClientRect();
        scroll.scrollTo(pin.x + pin.width / 2 - box.x - box.width / 2,
          pin.y + pin.height / 2 - box.y - box.height / 2);
      }
    });
    const choices = mapWorkspace.querySelectorAll('.collaborative-map-choice button');
    choices.forEach(choice => choice.addEventListener('click', () => {
      const three = choice.getAttribute('aria-controls') === sandbox.id;
      choices.forEach(btn => btn.setAttribute('aria-pressed', String(btn === choice)));
      course.hidden = three;
      sandbox.hidden = !three;
      if (!three) window.CollaborativeMap3D?.stopTour();
    }));
    if (stage) {
      window.__collaborativeOnStationSelect = (stationNo) => selectStation(stationNo, true);
      import(stage.dataset.moduleUrl).catch(() => {
        const status = document.getElementById('collaborative-map-status');
        document.getElementById('collaborative-map-viewport').classList.add('is-failed');
        status.hidden = false;
        status.classList.add('is-error');
        status.textContent = '三维沙盘加载失败，请刷新页面或切换到十站路线。';
      });
    }

    mapWorkspace.addEventListener('click', (event) => {
      const btn = event.target.closest('[data-station-select]');
      if (!btn) return;
      event.preventDefault();
      selectStation(btn.dataset.stationSelect, false);
    });

    mapWorkspace.addEventListener('keydown', (event) => {
      const node = event.target.closest('[data-station-select]');
      if (!node) return;
      if (event.key === 'Enter' || event.key === ' ') {
        event.preventDefault();
        selectStation(node.dataset.stationSelect, false);
      }
    });
  }

  // Keep the fullscreen document mounted while loading the latest public station.
  const shell = document.getElementById('collaborative-present-shell');
  if (shell) {
    const byId = id => document.getElementById(id);
    let mode = shell.dataset.finale === 'true' ? 'finale' : 'history';
    let slides, index, request;

    function showMode(next) {
      pauseAllVideos();
      mode = next;
      const report = byId('collaborative-present-report');
      const presenting = report && mode !== 'history';
      const lesson = byId('collaborative-present-history');
      if (lesson) lesson.hidden = !!presenting;
      if (report) report.hidden = !presenting;
      shell.querySelectorAll('[data-mode]').forEach(button => {
        if (button.dataset.mode === mode) button.setAttribute('aria-current', 'true');
        else button.removeAttribute('aria-current');
      });
      window.scrollTo({top: 0, behavior: 'instant'});
    }

    function renderSlide() {
      if (!slides.length) return;
      slides.forEach((slide, i) => { slide.hidden = i !== index; });
      byId('collaborative-slide-count').textContent = `${index + 1} / ${slides.length}`;
      byId('collaborative-slide-prev').disabled = index === 0;
      byId('collaborative-slide-next').disabled = index === slides.length - 1;
      window.scrollTo({top: 0, behavior: 'instant'});
    }

    function syncFullscreen() {
      const button = byId('collaborative-present-fullscreen');
      button.hidden = !document.fullscreenEnabled;
      button.textContent = document.fullscreenElement ? '退出全屏' : '全屏';
    }
    function toggleFullscreen() {
      if (!document.fullscreenEnabled) return;
      if (document.fullscreenElement) document.exitFullscreen();
      else document.documentElement.requestFullscreen();
    }

    function initStation(nextMode) {
      index = 0;
      slides = shell.querySelectorAll('[data-slide]');
      if (slides.length) {
        byId('collaborative-slide-controls').hidden = slides.length === 1;
        renderSlide();
      }
      syncFullscreen();
      const workMode = shell.querySelector('button[data-mode="finale"], button[data-mode="report"]');
      const showLesson = nextMode === 'history' && byId('collaborative-present-history');
      showMode(showLesson || !workMode ? 'history' : workMode.dataset.mode);
    }

    async function visit(link) {
      if (!link) return;
      pauseAllVideos();
      request?.abort();
      request = new AbortController();
      const {signal} = request;
      const nextMode = link.dataset.mode || mode;
      shell.setAttribute('aria-busy', 'true');
      try {
        const response = await fetch(link.href, {signal});
        if (!response.ok) {
          window.location.assign(link.href);
          return;
        }
        const page = new DOMParser().parseFromString(await response.text(), 'text/html');
        if (signal.aborted) return;
        const content = page.getElementById('collaborative-present-shell');
        if (!content) {
          window.location.assign(link.href);
          return;
        }
        pauseAllVideos();
        if (!lightbox.hidden) closeLightbox();
        shell.dataset.finale = content.dataset.finale;
        shell.replaceChildren(...content.childNodes);
        history.replaceState(null, '', link.href);
        document.title = page.title;
        initStation(nextMode);
      } catch (error) {
        if (signal.aborted) return;
        if (!(error instanceof TypeError)) throw error;
        window.location.assign(link.href);
      } finally {
        if (!signal.aborted) shell.removeAttribute('aria-busy');
      }
    }

    function turn(delta) {
      const next = index + delta;
      if (mode !== 'history' && next >= 0 && next < slides.length) {
        pauseAllVideos();
        index = next;
        switchView(renderSlide);
      } else {
        visit(byId(delta < 0 ? 'collaborative-present-prev' : 'collaborative-present-next'));
      }
    }
    function toggleMap() {
      const map = byId('collaborative-present-map');
      pauseAllVideos();
      map.hidden = !map.hidden;
      byId('collaborative-present-map-toggle').setAttribute('aria-expanded', String(!map.hidden));
    }
    shell.addEventListener('click', event => {
      const button = event.target.closest('button, a');
      if (!button || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
      if (button.matches('[data-jump], [data-mode]')) {
        event.preventDefault();
        if (button.matches('a')) visit(button);
        else showMode(button.dataset.mode);
      } else if (button.id === 'collaborative-present-map-toggle') toggleMap();
      else if (button.id === 'collaborative-present-fullscreen') toggleFullscreen();
      else if (button.id === 'collaborative-slide-prev') turn(-1);
      else if (button.id === 'collaborative-slide-next') turn(1);
    });
    document.addEventListener('fullscreenchange', syncFullscreen);
    document.addEventListener('keydown', event => {
      if (event.defaultPrevented || !lightbox.hidden || event.altKey || event.ctrlKey || event.metaKey) return;
      if (event.target.matches('video') && event.key.startsWith('Arrow')) return;
      switch (event.key) {
        case 'f': case 'F': toggleFullscreen(); break;
        case 'ArrowUp': visit(byId('collaborative-present-prev')); break;
        case 'ArrowDown': visit(byId('collaborative-present-next')); break;
        case 'ArrowLeft': case 'PageUp': turn(-1); break;
        case 'ArrowRight': case 'PageDown': turn(1); break;
        case 'Escape': if (!byId('collaborative-present-map').hidden) toggleMap(); break;
        default: return;
      }
      event.preventDefault();
    });
    initStation(mode);
  }

  // HTTP-safe copy helper for share links and student URLs.
  function legacyCopy(value) {
    const input = document.createElement('textarea');
    input.value = value;
    input.readOnly = true;
    input.className = 'collaborative-sr-only';
    document.body.append(input);
    try {
      input.focus({ preventScroll: true });
      input.select();
      input.setSelectionRange(0, value.length);
      return document.execCommand('copy');
    } catch {
      return false;
    } finally {
      input.remove();
    }
  }

  document.addEventListener('click', async (event) => {
    const btn = event.target.closest('[data-copy-text]');
    if (!btn) return;
    const text = btn.dataset.copyText || '';
    if (!text) return;
    const status = document.getElementById(btn.dataset.copyStatus || '');
    let copied = false;
    if (window.isSecureContext && navigator.clipboard?.writeText) {
      try {
        await navigator.clipboard.writeText(text);
        copied = true;
      } catch {
        copied = legacyCopy(text);
      }
    } else {
      copied = legacyCopy(text);
    }
    if (status) {
      status.textContent = copied ? '已复制链接！' : `请手动复制：${text}`;
      status.hidden = false;
    }
  });

  // Confirm prompts and print buttons.
  document.addEventListener('click', (event) => {
    const printBtn = event.target.closest('[data-collaborative-print]');
    if (printBtn) {
      window.print();
      return;
    }
    const btn = event.target.closest('[data-confirm]');
    if (btn && !window.confirm(btn.dataset.confirm)) {
      event.preventDefault();
    }
  });
})();
