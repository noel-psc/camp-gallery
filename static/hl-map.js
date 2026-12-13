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

  // Video decoding & HEVC black-screen fallback detection.
  document.querySelectorAll('video[data-hl-video]').forEach((video) => {
    const tip = video.parentElement?.querySelector('.video-fallback-tip');
    const showTip = () => {
      if (tip) tip.hidden = false;
    };
    video.addEventListener('error', showTip);
    video.addEventListener('loadedmetadata', () => {
      if (video.videoWidth === 0) showTip();
    });
  });

  // Lightbox for full-size photo viewing with gallery prev/next cycling and scroll lock.
  const lightbox = document.getElementById('hl-lightbox');
  const lightboxImg = document.getElementById('hl-lightbox-img');
  const lightboxCaption = document.getElementById('hl-lightbox-caption');
  const lightboxOrig = document.getElementById('hl-lightbox-original');
  const lightboxClose = document.getElementById('hl-lightbox-close');
  const lightboxPrev = document.getElementById('hl-lightbox-prev');
  const lightboxNext = document.getElementById('hl-lightbox-next');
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
    if (lightboxImg) lightboxImg.src = '';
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
      const scope = trigger.closest('.hl-media-grid, .hl-panel') || document;
      lightboxGroup = Array.from(scope.querySelectorAll('[data-lightbox-src]'));
      const idx = Math.max(0, lightboxGroup.indexOf(trigger));
      renderLightboxItem(idx);
      lightbox.hidden = false;
      document.body.style.overflow = 'hidden';
      lightboxClose?.focus?.();
    });
    lightboxPrev?.addEventListener('click', () => renderLightboxItem(lightboxIndex - 1));
    lightboxNext?.addEventListener('click', () => renderLightboxItem(lightboxIndex + 1));
    lightboxClose?.addEventListener('click', closeLightbox);
    lightbox.addEventListener('click', (event) => {
      if (event.target === lightbox) closeLightbox();
    });
    document.addEventListener('keydown', (event) => {
      if (lightbox.hidden) return;
      if (event.key === 'Escape') {
        closeLightbox();
      } else if (event.key === 'ArrowLeft' && lightboxGroup.length > 1) {
        event.preventDefault();
        renderLightboxItem(lightboxIndex - 1);
      } else if (event.key === 'ArrowRight' && lightboxGroup.length > 1) {
        event.preventDefault();
        renderLightboxItem(lightboxIndex + 1);
      }
    });
  }

  // Route workspace synchronization between 3D sand-table map, order strip, and station card.
  const mapWorkspace = document.getElementById('hl-map-workspace');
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
        window.HLMap3D?.selectStation(stationNo);
      }
    }

    window.__hlOnStationSelect = (stationNo) => selectStation(stationNo, true);

    const stage = document.getElementById('hl-map-stage');
    const course = document.getElementById('hl-course');
    const sandbox = document.getElementById('hl-sandbox');
    const zoom = document.getElementById('hl-course-zoom');
    const points = course.querySelector('.hl-map-route-line').points;
    const arrows = course.querySelector('.hl-course-arrows');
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
        const scroll = course.querySelector('.hl-course-scroll');
        const pin = scroll.querySelector('.is-active .hl-map-node-ring').getBoundingClientRect();
        const box = scroll.getBoundingClientRect();
        scroll.scrollTo(pin.x + pin.width / 2 - box.x - box.width / 2,
          pin.y + pin.height / 2 - box.y - box.height / 2);
      }
    });
    const choices = mapWorkspace.querySelectorAll('.hl-map-choice button');
    choices.forEach(choice => choice.addEventListener('click', () => {
      const three = choice.getAttribute('aria-controls') === sandbox.id;
      choices.forEach(btn => btn.setAttribute('aria-pressed', String(btn === choice)));
      course.hidden = three;
      sandbox.hidden = !three;
      if (!three) window.HLMap3D?.stopTour();
    }));
    import(stage.dataset.moduleUrl).catch(() => {
      const status = document.getElementById('hl-map-status');
      document.getElementById('hl-map-viewport').classList.add('is-failed');
      status.hidden = false;
      status.classList.add('is-error');
      status.textContent = '三维沙盘加载失败，请刷新页面或切换到十站路线。';
    });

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

  // Projection mode keyboard navigation (Prev / Next by historical order), overview toggle & fullscreen.
  const presentShell = document.getElementById('hl-present-shell');
  if (presentShell) {
    const prevLink = document.getElementById('hl-present-prev');
    const nextLink = document.getElementById('hl-present-next');
    const mapToggle = document.getElementById('hl-present-map-toggle');
    const mapBox = document.getElementById('hl-present-map');
    const fsBtn = document.getElementById('hl-present-fullscreen');
    mapToggle?.addEventListener('click', () => {
      if (!mapBox) return;
      pauseAllVideos();
      mapBox.hidden = !mapBox.hidden;
    });
    function toggleFullscreen() {
      if (!document.fullscreenElement) {
        document.documentElement.requestFullscreen?.().catch?.(() => {});
      } else {
        document.exitFullscreen?.().catch?.(() => {});
      }
    }
    fsBtn?.addEventListener('click', toggleFullscreen);
    document.addEventListener('fullscreenchange', () => {
      if (fsBtn) fsBtn.textContent = document.fullscreenElement ? '退出全屏' : '全屏';
    });
    document.addEventListener('keydown', (event) => {
      if (lightbox && !lightbox.hidden) return;
      const activeEl = document.activeElement;
      if (activeEl && ['INPUT', 'TEXTAREA', 'SELECT', 'VIDEO'].includes(activeEl.tagName)) return;
      if (event.key === 'f' || event.key === 'F') {
        event.preventDefault();
        toggleFullscreen();
      } else if (event.key === 'ArrowLeft' || event.key === 'PageUp') {
        if (prevLink) {
          pauseAllVideos();
          window.location.assign(prevLink.href);
        }
      } else if (event.key === 'ArrowRight' || event.key === 'PageDown') {
        if (nextLink) {
          pauseAllVideos();
          window.location.assign(nextLink.href);
        }
      }
    });
  }

  // HTTP-safe copy helper for share links and student URLs.
  function legacyCopy(value) {
    const input = document.createElement('textarea');
    input.value = value;
    input.readOnly = true;
    input.className = 'hl-sr-only';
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
    const printBtn = event.target.closest('[data-hl-print]');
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
