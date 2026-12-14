(() => {
  'use strict';

  // Local teacher group lock preference (convenience only; never restricts permissions).
  const lockSelect = document.getElementById('collaborative-group-lock');
  const lockBanner = document.getElementById('collaborative-group-lock-banner');
  const LOCK_KEY = `collaborative_locked_group_${lockSelect?.dataset.campaign}`;

  function currentLockedGroup() {
    if (!lockSelect) return '';
    let locked = '';
    try { locked = window.localStorage.getItem(LOCK_KEY) || ''; } catch { /* ignore */ }
    return locked;
  }

  // Student picker search/filter on teacher proxy upload page.
  const studentSearch = document.getElementById('collaborative-student-filter');
  const studentSelect = document.getElementById('collaborative-student-select');
  let explicitStudent = studentSelect?.value;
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
      // An explicit student from the roster takes priority over a saved default.
      const groupMatch = !locked || opt.groupNo === locked || opt.value === explicitStudent;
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

  document.querySelectorAll('select[data-collaborative-group-select]').forEach((sel) => {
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
    document.querySelectorAll('select[data-collaborative-group-select]').forEach((sel) => {
      if (sel.dataset.explicitGroup) return;
      if (locked) {
        if (sel.value === '' || sel.dataset.fromLock === '1') {
          const match = Array.from(sel.options).find((o) => o.dataset.groupNo === locked);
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
      explicitStudent = '';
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

  // Server-side archive rules are authoritative. Keep read-only actions usable.
  if (document.body.dataset.collaborativeArchived === '1') {
    document.querySelectorAll('form[method="post"]').forEach((form) => {
      const path = form.getAttribute('action')?.split('?')[0];
      if (!/^\/admin\/collaborative\/(stations|groups|students|inbox\/add-to-draft|assets\/\d+|publish)$/.test(path)) return;
      if (form.querySelector('[name="action"][value="withdraw"]')) return;
      if (form.querySelector('[name="action"][value="preview"]')) {
        const commit = form.querySelector('[name="action"][value="commit"]');
        if (commit) commit.disabled = true;
        return;
      }
      // form.elements includes candidate buttons and inbox checkboxes outside the form.
      for (const control of form.elements) control.disabled = true;
    });
    return;
  }

  const batch = document.getElementById('collaborative-inbox-batch');
  if (batch) {
    const all = document.getElementById('collaborative-inbox-all');
    const count = document.getElementById('collaborative-inbox-count');
    const boxes = Array.from(document.querySelectorAll('input[form="collaborative-inbox-batch"][name="asset_id"]'));
    const buttons = Array.from(batch.elements).filter((control) => control.type === 'submit');
    function updateSelection() {
      const n = boxes.filter((box) => box.checked).length;
      all.checked = n === boxes.length;
      all.indeterminate = n > 0 && n < boxes.length;
      count.textContent = `本页已选 ${n} 条`;
      buttons.forEach((btn) => { btn.disabled = n === 0; });
    }
    all.parentElement.hidden = false;
    all.addEventListener('change', () => {
      boxes.forEach((box) => { box.checked = all.checked; });
      updateSelection();
    });
    boxes.forEach((box) => box.addEventListener('change', updateSelection));
    window.addEventListener('pageshow', updateSelection);
    updateSelection();
  }

  const draftForm = document.getElementById('collaborative-draft-form');
  if (!draftForm) return;
  // Compare only when leaving: undoing an edit or a move restores the saved state.
  const draftState = () => JSON.stringify(Array.from(new FormData(draftForm)));
  const savedState = draftState();
  function warnBeforeLeaving(event) {
    if (draftState() === savedState) return;
    event.preventDefault();
    event.returnValue = true;
  }
  function markDraftEdited() {
    window.addEventListener('beforeunload', warnBeforeLeaving);
  }
  draftForm.addEventListener('input', markDraftEdited);
  draftForm.addEventListener('change', markDraftEdited);
  draftForm.addEventListener('submit', (event) => {
    if (!event.defaultPrevented) window.removeEventListener('beforeunload', warnBeforeLeaving);
  });

  // Draft item reorder & remove buttons (keyboard/touchpad friendly).
  const draftList = document.getElementById('collaborative-draft-items-list');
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
      } else if (event.target.closest('[data-draft-down]') && row.nextElementSibling) {
        draftList.insertBefore(row.nextElementSibling, row);
      } else if (event.target.closest('[data-draft-remove]')) {
        row.remove();
      } else {
        return;
      }
      renumberDraftRows();
      markDraftEdited();
    });
  }
})();
