// Leave activation to the native summary so navigation also works before JS loads.
export function dismissMenu(menu: HTMLDetailsElement) {
  function outside(event: Event) {
    if (menu.open && event.target instanceof Node && !menu.contains(event.target)) menu.open = false;
  }
  function escape(event: KeyboardEvent) {
    if (event.key !== 'Escape' || !menu.open) return;
    event.preventDefault();
    menu.open = false;
    menu.querySelector('summary')?.focus();
  }
  document.addEventListener('click', outside);
  document.addEventListener('focusin', outside);
  document.addEventListener('keydown', escape);
  return () => {
    document.removeEventListener('click', outside);
    document.removeEventListener('focusin', outside);
    document.removeEventListener('keydown', escape);
  };
}
