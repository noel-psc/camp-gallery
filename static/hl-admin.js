(() => {
  'use strict';

  // Local teacher group lock preference (convenience only; never restricts permissions).
  const lockSelect = document.getElementById('hl-group-lock');
  const lockBanner = document.getElementById('hl-group-lock-banner');
  const LOCK_KEY = 'hl_locked_group';

  function currentLockedGroup() {
    if (!lockSelect) return '';
    let locked = '';
    try { locked = window.localStorage.getItem(LOCK_KEY) || ''; } catch { /* ignore */ }
    return locked;
  }

  // Student picker search/filter on teacher proxy upload page.
  const studentSearch = document.getElementById('hl-student-filter');
  const studentSelect = document.getElementById('hl-student-select');
  const allStudentOptions = studentSelect
    ? Array.from(studentSelect.options).map((opt) => ({
      value: opt.value,
      text: opt.textContent,
      groupNo: opt.dataset.groupNo || '',
      search: (opt.textContent || '').toLowerCase(),
    }))
    : [];

  function filterStudentOptions() {
    if (!studentSelect) return;
    const q = (studentSearch?.value || '').trim().toLowerCase();
    const locked = currentLockedGroup();
    const prev = studentSelect.value;
    studentSelect.replaceChildren();
    allStudentOptions.forEach((opt) => {
      const groupMatch = !locked || opt.groupNo === locked;
      const queryMatch = !q || opt.search.includes(q);
      if (opt.value === '' || (groupMatch && queryMatch)) {
        const el = document.createElement('option');
        el.value = opt.value;
        el.textContent = opt.text;
        if (opt.groupNo) el.dataset.groupNo = opt.groupNo;
        if (opt.value === prev) el.selected = true;
        studentSelect.append(el);
      }
    });
  }

  document.querySelectorAll('select[data-hl-group-select]').forEach((sel) => {
    sel.addEventListener('change', () => { delete sel.dataset.fromLock; });
  });

  function applyGroupLock() {
    if (!lockSelect) return;
    const locked = currentLockedGroup();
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
    document.querySelectorAll('select[data-hl-group-select]').forEach((sel) => {
      if (sel.dataset.explicitGroup) return;
      if (locked) {
        if (sel.value === '' || sel.dataset.fromLock === '1') {
          const match = Array.from(sel.options).find((o) => o.dataset.groupNo === locked || o.value === locked);
          if (match) {
            sel.value = match.value;
            sel.dataset.fromLock = '1';
          }
        }
      } else if (sel.dataset.fromLock === '1') {
        sel.value = '';
        delete sel.dataset.fromLock;
      }
    });
    filterStudentOptions();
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

  if (studentSearch && studentSelect) {
    studentSearch.addEventListener('input', filterStudentOptions);
  }

  // Draft item reorder & remove buttons (keyboard/touchpad friendly).
  const draftList = document.getElementById('hl-draft-items-list');
  function renumberDraftRows() {
    if (!draftList) return;
    draftList.querySelectorAll('[data-draft-row]').forEach((row, idx) => {
      const numEl = row.querySelector('[data-draft-num]');
      if (numEl) numEl.textContent = `${idx + 1}.`;
    });
  }
  if (draftList) {
    draftList.addEventListener('click', (event) => {
      const row = event.target.closest('[data-draft-row]');
      if (!row) return;
      if (event.target.closest('[data-draft-up]') && row.previousElementSibling) {
        draftList.insertBefore(row, row.previousElementSibling);
        renumberDraftRows();
      } else if (event.target.closest('[data-draft-down]') && row.nextElementSibling) {
        draftList.insertBefore(row.nextElementSibling, row);
        renumberDraftRows();
      } else if (event.target.closest('[data-draft-remove]')) {
        row.remove();
        renumberDraftRows();
      }
    });
  }
})();
