import { useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';

const target = document.getElementById('login-submit')!;
const form = target.closest('form')!;

function LoginSubmit() {
  const [pending, setPending] = useState(false);
  useEffect(() => {
    function submit(event: SubmitEvent) {
      if (pending) event.preventDefault();
      else if (!event.defaultPrevented) setPending(true);
    }
    function reset() { setPending(false); }
    form.addEventListener('submit', submit);
    window.addEventListener('pageshow', reset);
    return () => {
      form.removeEventListener('submit', submit);
      window.removeEventListener('pageshow', reset);
    };
  }, [pending]);
  return <button className="button full-width" disabled={pending} aria-busy={pending}>
    {pending ? '正在登录…' : '登录'}
  </button>;
}

createRoot(target).render(<LoginSubmit />);
