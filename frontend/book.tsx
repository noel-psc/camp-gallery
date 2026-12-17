import { useEffect, useState } from 'react';
import { createPortal, flushSync } from 'react-dom';
import { createRoot } from 'react-dom/client';

const pictures = Array.from(document.querySelectorAll<HTMLImageElement>('.book-picture img'));
const batchSize = 4;

function missingPictures() {
  return pictures.filter(image => image.complete && !image.naturalWidth);
}

// On screen leave later chapters lazy. At print time prepare their previews in
// small batches, including pictures far outside the browser's loading distance.
async function prepare(images: HTMLImageElement[]) {
  for (let i = 0; i < images.length; i += batchSize) {
    await Promise.all(images.slice(i, i + batchSize).map(async image => {
      if (image.complete) return;
      image.loading = 'eager';
      try {
        await image.decode();
      } catch (error) {
        if (!(error instanceof DOMException && error.name === 'EncodingError')) throw error;
      }
    }));
  }
}

function editions(doc: Document) {
  return Array.from(doc.querySelectorAll<HTMLElement>('article[data-version]'),
    article => `${article.id}:${article.dataset.version}`).join(',');
}

function PrintBook() {
  const [phase, setPhase] = useState<'opening' | 'ready' | 'preparing' | 'offline'>('opening');
  const [missing, setMissing] = useState(missingPictures);

  useEffect(() => {
    function update(event: Event) {
      const image = event.target;
      if (!(image instanceof HTMLImageElement)) return;
      setMissing(current => {
        const failed = image.complete && !image.naturalWidth;
        if (failed === current.includes(image)) return current;
        return failed ? [...current, image] : current.filter(other => other !== image);
      });
    }
    function restore(event: PageTransitionEvent) {
      if (event.persisted) location.reload();
    }
    document.addEventListener('error', update, true);
    document.addEventListener('load', update, true);
    window.addEventListener('pageshow', restore);
    prepare(pictures.slice(0, batchSize)).then(() => {
      setMissing(missingPictures());
      setPhase('ready');
    });
    return () => {
      document.removeEventListener('error', update, true);
      document.removeEventListener('load', update, true);
      window.removeEventListener('pageshow', restore);
    };
  }, []);

  async function print() {
    setPhase('preparing');
    await prepare(pictures);
    // Recheck the public edition after slow image downloads. A teacher may
    // have withdrawn a chapter since this tab was opened.
    try {
      const response = await fetch(location.href, { cache: 'no-store' });
      if (!response.ok) {
        setPhase('offline');
        return;
      }
      const latest = new DOMParser().parseFromString(await response.text(), 'text/html');
      if (editions(latest) !== editions(document)) {
        location.reload();
        return;
      }
    } catch (error) {
      if (!(error instanceof TypeError)) throw error;
      setPhase('offline');
      return;
    }
    flushSync(() => {
      setMissing(missingPictures());
      setPhase('ready');
    });
    window.print();
  }

  return <>
    <span role="status">
      {phase === 'opening' ? '正在准备图片…' : phase === 'preparing' ? '正在准备打印…' :
        phase === 'offline' ? '未能核对最新的公开作品，请联网后重试。' :
        missing.length > 0 && `${missing.length} 张图片未加载，打印时会保留回看提示。`}
    </span>
    {phase !== 'opening' && <button type="button" disabled={phase === 'preparing'} onClick={print}>
      {phase === 'offline' ? '重试打印' : '打印 / 保存 PDF'}
    </button>}
    {missing.map(image => createPortal(<span className="missing-image">
      {image.closest('figure') ? '图片暂未加载，请从班级公开页回看。' : '回看码未加载，请使用链接。'}
    </span>, image.parentElement!, image.src))}
  </>;
}

createRoot(document.getElementById('book-print')!).render(<PrintBook />);
