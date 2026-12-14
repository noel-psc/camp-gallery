(() => {
  'use strict';
  const directory = /** @type {HTMLDataListElement} */ (document.getElementById('teacher-names'));
  const teachers = Array.from(directory.options, option => ({
    account: option.value,
    label: option.textContent,
    search: option.textContent.toLowerCase(),
  }));
  for (const picker of document.querySelectorAll('.team-picker')) {
    const input = /** @type {HTMLInputElement} */ (picker.querySelector('input[type=search]'));
    const submit = /** @type {HTMLButtonElement} */ (picker.querySelector('button[type=submit]'));
    const matches = /** @type {HTMLElement} */ (picker.querySelector('.team-matches'));
    const exact = picker.hasAttribute('data-exact-account');
    // An assistant may be promoted; no one can be added twice.
    const scope = picker.querySelector('[name=action][value=owner]') ? 'section' : 'article';
    const section = /** @type {HTMLElement} */ (picker.closest(scope));
    const assigned = new Set(Array.from(section.querySelectorAll('[data-username]'),
      el => el.getAttribute('data-username')));
    input.removeAttribute('list');
    submit.disabled = true;
    input.addEventListener('input', () => {
      const query = input.value.trim().toLowerCase();
      matches.replaceChildren();
      submit.disabled = true;
      if (!query) return;
      for (const teacher of teachers) {
        if (!teacher.search.includes(query) || assigned.has(teacher.account)) continue;
        const choose = document.createElement('button');
        choose.type = 'button';
        choose.textContent = teacher.label;
        choose.addEventListener('click', () => {
          input.value = teacher.account;
          matches.textContent = `已选：${teacher.label}`;
          submit.disabled = false;
          submit.focus();
        });
        matches.append(choose);
      }
      if (exact) {
        submit.disabled = false;
        const hint = document.createElement('p');
        hint.textContent = `不选教师时，按完整账号“${input.value.trim()}”添加。`;
        matches.append(hint);
      } else if (!matches.childElementCount) {
        matches.textContent = '没有匹配的可选教师，请核对姓名、账号或本期分工。';
      }
    });
  }

  const search = /** @type {HTMLInputElement} */ (document.getElementById('account-search'));
  if (search) {
    search.hidden = false;
    const accounts = /** @type {NodeListOf<HTMLElement>} */ (document.querySelectorAll('.team-account'));
    const empty = /** @type {HTMLElement} */ (document.getElementById('account-empty'));
    search.addEventListener('input', () => {
      const query = search.value.trim().toLowerCase();
      empty.hidden = false;
      for (const account of accounts) {
        const name = /** @type {HTMLElement} */ (account.querySelector('[data-username]'));
        account.hidden = !name.textContent.toLowerCase().includes(query) &&
          !name.dataset.username?.toLowerCase().includes(query);
        if (!account.hidden) empty.hidden = true;
      }
    });
  }
  const source = document.querySelector('.team-reuse select');
  const preview = /** @type {HTMLElement} */ (document.querySelector('.team-preview'));
  if (source && preview) {
    source.addEventListener('change', () => { preview.hidden = true; });
  }
})();
