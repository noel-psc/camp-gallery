// Keep the native form and all file states in the server template. Only a
// pending history loads this module, and only one refresh runs at a time.
function watchDownloads() {
  const link = document.querySelector<HTMLAnchorElement>('#download-refresh');
  if (link) window.setTimeout(() => refreshDownloads(link.href), 3000);
}

async function refreshDownloads(url: string) {
  try {
    const response = await fetch(url);
    if (response.redirected || [401, 403, 404].includes(response.status)) {
      location.reload();
      return;
    }
    if (response.ok) {
      const page = new DOMParser().parseFromString(await response.text(), 'text/html');
      const current = document.getElementById('download-list')!;
      const next = page.getElementById('download-list');
      if (next) {
        if (!current.isEqualNode(next)) current.replaceWith(next);
        watchDownloads();
        return;
      }
    }
  } catch (error) {
    if (!(error instanceof TypeError)) throw error;
  }
  document.getElementById('download-status')!.textContent = '进度未能更新，请手动刷新。';
}

watchDownloads();
