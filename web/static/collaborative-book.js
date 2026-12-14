const printButton = document.querySelector('nav button');
if (printButton instanceof HTMLButtonElement) {
  const ready = () => {
    for (const image of document.images) {
      if (!image.naturalWidth) {
        image.hidden = true;
        image.before(image.closest('figure') ? '图片暂未加载，请从班级公开页回看。' : '请使用下方链接回看。');
      }
    }
    printButton.hidden = false;
    printButton.addEventListener('click', () => window.print());
  };
  if (document.readyState === 'complete') ready();
  else window.addEventListener('load', ready, { once: true });
}
