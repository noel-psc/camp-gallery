(() => {
  'use strict';

  // Local teacher group lock preference (convenience only; never restricts permissions).
  const lockSelect = document.getElementById('hl-group-lock');
  const lockBanner = document.getElementById('hl-group-lock-banner');
  const LOCK_KEY = 'hl_locked_group';

  function applyGroupLock() {
    if (!lockSelect) return;
    let locked = '';
    try { locked = window.localStorage.getItem(LOCK_KEY) || ''; } catch { /* ignore */ }
    if (locked && lockSelect.value !== locked) {
      lockSelect.value = locked;
    }
    if (lockBanner) {
      if (locked) {
        const opt = lockSelect.options[lockSelect.selectedIndex];
        lockBanner.textContent = `当前锁定操作小组：${opt ? opt.textContent : '第' + locked + '组'}（仅影响本地默认选中，可随时切换）`;
        lockBanner.hidden = false;
      } else {
        lockBanner.hidden = true;
      }
    }
    if (locked) {
      document.querySelectorAll('select[data-hl-group-select]').forEach((sel) => {
        if (!sel.dataset.explicitGroup && sel.value === '') {
          const match = Array.from(sel.options).find((o) => o.dataset.groupNo === locked || o.value === locked);
          if (match) sel.value = match.value;
        }
      });
    }
  }

  if (lockSelect) {
    applyGroupLock();
    lockSelect.addEventListener('change', () => {
      try {
        if (lockSelect.value) window.localStorage.setItem(LOCK_KEY, lockSelect.value);
        else window.localStorage.removeItem(LOCK_KEY);
      } catch { /* ignore */ }
      applyGroupLock();
    });
  }

  // Student picker search/filter on teacher proxy upload page.
  const studentSearch = document.getElementById('hl-student-filter');
  const studentSelect = document.getElementById('hl-student-select');
  if (studentSearch && studentSelect) {
    const allOptions = Array.from(studentSelect.options).map((opt) => ({
      value: opt.value,
      text: opt.textContent,
      search: (opt.textContent || '').toLowerCase(),
      selected: opt.selected,
    }));
    studentSearch.addEventListener('input', () => {
      const q = studentSearch.value.trim().toLowerCase();
      const prev = studentSelect.value;
      studentSelect.replaceChildren();
      allOptions.forEach((opt) => {
        if (opt.value === '' || !q || opt.search.includes(q)) {
          const el = document.createElement('option');
          el.value = opt.value;
          el.textContent = opt.text;
          if (opt.value === prev) el.selected = true;
          studentSelect.append(el);
        }
      });
    });
  }

  // Draft item reorder & remove buttons (keyboard/touchpad friendly).
  const draftList = document.getElementById('hl-draft-items-list');
  if (draftList) {
    draftList.addEventListener('click', (event) => {
      const row = event.target.closest('[data-draft-row]');
      if (!row) return;
      if (event.target.closest('[data-draft-up]') && row.previousElementSibling) {
        draftList.insertBefore(row, row.previousElementSibling);
      } else if (event.target.closest('[data-draft-down]') && row.nextElementSibling) {
        draftList.insertBefore(row.nextElementSibling, row);
      } else if (event.target.closest('[data-draft-remove]')) {
        row.remove();
      }
    });
  }
})();
