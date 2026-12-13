'use strict';

translatePage();

const form = document.getElementById('signin');
form.addEventListener('submit', async (event) => {
  event.preventDefault();
  const error = document.getElementById('error');
  error.textContent = '';
  const res = await fetch('/api/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-MockCam-UI': '1' },
    body: JSON.stringify({ user: form.elements.user.value, password: form.elements.password.value }),
  });
  if (res.ok) {
    location.href = '/';
    return;
  }
  error.textContent = t(res.status === 429 ? 'signin_locked' : 'signin_failed');
  form.elements.password.select();
});
