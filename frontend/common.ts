// Keep native forms usable before React loads, including forms inserted later.
document.addEventListener('click', event => {
  if (!(event.target instanceof Element)) return;
  const action = event.target.closest<HTMLElement>('[data-confirm], [data-back]');
  if (!action) return;
  if (action.dataset.confirm && !window.confirm(action.dataset.confirm)) {
    event.preventDefault();
    event.stopPropagation();
  } else if (action.hasAttribute('data-back')) {
    if (history.length > 1) history.back();
    else location.assign('/');
  }
}, true);

function showVideoDownload(event: Event) {
  const video = event.target;
  if (!(video instanceof HTMLVideoElement) || !video.hasAttribute('data-collaborative-video')) return;
  const tip = video.parentElement?.querySelector<HTMLElement>('.video-fallback-tip');
  if (tip) tip.hidden = event.type === 'loadedmetadata' && video.videoWidth > 0;
}
document.addEventListener('error', showVideoDownload, true);
document.addEventListener('loadedmetadata', showVideoDownload, true);
