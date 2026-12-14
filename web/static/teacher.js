(() => {
  const toggle = /** @type {HTMLButtonElement} */ (document.getElementById('teacher-menu-toggle'));
  const header = /** @type {HTMLElement} */ (toggle.closest('header'));
  const compact = window.matchMedia('(max-width: 860px)');
  const open = () => toggle.getAttribute('aria-expanded') === 'true';
  /** @param {boolean} value */
  function setOpen(value) {
    toggle.setAttribute('aria-expanded', String(value));
    toggle.textContent = value ? '收起' : '菜单';
  }
  function resize() {
    toggle.hidden = !compact.matches;
    setOpen(false);
  }
  resize();
  compact.addEventListener('change', resize);
  toggle.addEventListener('click', () => setOpen(!open()));
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && open()) {
      setOpen(false);
      toggle.focus();
    }
  });
  /** @param {Event} event */
  function closeOutside(event) {
    if (open() && event.target instanceof Node && !header.contains(event.target)) setOpen(false);
  }
  document.addEventListener('click', closeOutside);
  document.addEventListener('focusin', closeOutside);
  window.addEventListener('pageshow', resize);
})();
