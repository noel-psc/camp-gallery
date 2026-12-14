(() => {
  'use strict';
  for (const form of document.querySelectorAll('#project-form, #session-form')) {
    const fields = /** @type {HTMLFormElement} */ (form).elements;
    const {kind, course, groups, stations, config_period: source, roster_period: roster, task, copy_groups: keep, story_prompts: prompts} = /** @type {any} */ (fields);
    const courseFields = /** @type {HTMLFieldSetElement} */ (form.querySelector('fieldset'));
    const noFinale = /** @type {HTMLInputElement} */ (fields.namedItem('no_finale'));
    function useSource() {
      const option = source.selectedOptions[0];
      task.value = option.dataset.task;
      prompts.checked = option.dataset.prompts === 'true';
      if (prompts.checked) prompts.closest('details').open = true;
    }
    function sync() {
      const collaborative = kind.value === 'collaborative';
      if (source) {
        for (const option of source.options) {
          option.hidden = !!option.dataset.kind && option.dataset.kind !== kind.value;
          option.disabled = option.hidden;
        }
        if (source.selectedOptions[0]?.disabled || !source.selectedOptions.length) {
          source.value = '';
          useSource();
        }
      }
      if (prompts) prompts.disabled = collaborative;
      courseFields.disabled = !collaborative || !!source?.value;
      groups.disabled = course.value === 'history';
      stations.disabled = course.value !== 'custom';
      if (roster) {
        const copying = collaborative && !!roster.value;
        const eligible = copying && roster.selectedOptions[0].dataset.kind === 'collaborative';
        keep.closest('label').hidden = !eligible;
        if (!eligible) keep.checked = false;
        const note = /** @type {HTMLElement} */ (form.querySelector('.roster-note'));
        note.hidden = !copying;
      }
    }
    source?.addEventListener('change', useSource);
    course.addEventListener('change', () => { noFinale.checked = course.value === 'groups'; });
    form.addEventListener('change', sync);
    sync();
  }
})();
