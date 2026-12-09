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

  // Lightbox for full-size photo viewing.
  const lightbox = document.getElementById('hl-lightbox');
  const lightboxImg = document.getElementById('hl-lightbox-img');
  const lightboxCaption = document.getElementById('hl-lightbox-caption');
  const lightboxOrig = document.getElementById('hl-lightbox-original');
  const lightboxClose = document.getElementById('hl-lightbox-close');

  function closeLightbox() {
    if (!lightbox) return;
    lightbox.hidden = true;
    if (lightboxImg) lightboxImg.src = '';
  }

  if (lightbox && lightboxImg) {
    document.addEventListener('click', (event) => {
      const trigger = event.target.closest('[data-lightbox-src]');
      if (!trigger) return;
      event.preventDefault();
      pauseAllVideos();
      lightboxImg.src = trigger.dataset.lightboxSrc;
      lightboxImg.alt = trigger.dataset.lightboxCaption || '作品大图';
      if (lightboxCaption) lightboxCaption.textContent = trigger.dataset.lightboxCaption || '';
      if (lightboxOrig) lightboxOrig.href = trigger.dataset.lightboxSrc;
      lightbox.hidden = false;
      lightboxClose?.focus?.();
    });
    lightboxClose?.addEventListener('click', closeLightbox);
    lightbox.addEventListener('click', (event) => {
      if (event.target === lightbox) closeLightbox();
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && !lightbox.hidden) closeLightbox();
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
        if (el.tagName === 'BUTTON' || el.tagName === 'A') {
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

  // Projection mode keyboard navigation (Prev / Next by historical order) and overview toggle.
  const presentShell = document.getElementById('hl-present-shell');
  if (presentShell) {
    const prevLink = document.getElementById('hl-present-prev');
    const nextLink = document.getElementById('hl-present-next');
    const mapToggle = document.getElementById('hl-present-map-toggle');
    const mapBox = document.getElementById('hl-present-map');
    mapToggle?.addEventListener('click', () => {
      if (!mapBox) return;
      pauseAllVideos();
      mapBox.hidden = !mapBox.hidden;
    });
    document.addEventListener('keydown', (event) => {
      if (event.target && ['INPUT', 'TEXTAREA', 'SELECT'].includes(event.target.tagName)) return;
      if (event.key === 'ArrowLeft' || event.key === 'PageUp') {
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
