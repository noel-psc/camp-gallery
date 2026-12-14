(() => {
  const menu = /** @type {HTMLDetailsElement} */ (document.querySelector('.teacher-more'));
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && menu.open) {
      menu.open = false;
      menu.querySelector('summary')?.focus();
    }
  });
  /** @param {Event} event */
  function closeOutside(event) {
    if (menu.open && event.target instanceof Node && !menu.contains(event.target)) menu.open = false;
  }
  document.addEventListener('click', closeOutside);
  document.addEventListener('focusin', closeOutside);
  window.addEventListener('pageshow', () => { menu.open = false; });

  const panel = document.getElementById('desk-export');
  if (!panel?.hasAttribute('data-pending')) return;
  async function refresh() {
    if (!panel?.isConnected) return;
    try {
      const response = await fetch('?view=export');
      if (!response.ok || response.redirected) throw new Error();
      const doc = new DOMParser().parseFromString(await response.text(), 'text/html');
      const next = doc.getElementById('desk-export');
      if (!next) throw new Error();
      if (!next.hasAttribute('data-pending')) {
        panel.removeAttribute('data-pending');
        panel.replaceChildren(...Array.from(next.children));
        return;
      }
      const status = panel.querySelector('p');
      const message = next.querySelector('p')?.textContent;
      if (status && message && status.textContent !== message) status.textContent = message;
      window.setTimeout(refresh, 3000);
    } catch {
      const status = panel.querySelector('p');
      if (status) status.textContent = '进度更新中断，请刷新或前往下载中心。';
    }
  }
  window.setTimeout(refresh, 3000);
})();
