// SPDX-License-Identifier: AGPL-3.0-or-later

const zone = document.querySelector('[data-own-zone]');
if (zone) {
  zone.value = Intl.DateTimeFormat().resolvedOptions().timeZone || zone.value;
}

// A big export takes a while, so say how far it is. Without this script the
// form still works.
const form = document.querySelector('[data-book-add]');
form?.addEventListener('submit', (event) => {
  event.preventDefault();
  const status = form.querySelector('[data-book-status]');
  const button = form.querySelector('button');
  const request = new XMLHttpRequest();
  const failed = () => {
    button.disabled = false;
    status.textContent = 'The upload stopped. Check your connection and try again.';
  };
  request.upload.addEventListener('progress', ({ loaded, total }) => {
    status.textContent = loaded < total ? `Uploading, ${Math.floor(loaded / total * 100)}%` : 'Reading your export';
  });
  request.addEventListener('load', () => {
    if (request.status === 200 && new URL(request.responseURL).pathname === '/book') {
      location.assign('/book');
      return;
    }
    const answer = new DOMParser().parseFromString(request.responseText, 'text/html');
    button.disabled = false;
    status.textContent = answer.querySelector('[role=alert]')?.textContent || 'That did not work. Reload the page and try again.';
  });
  request.addEventListener('error', failed);
  request.addEventListener('abort', failed);
  request.open('POST', form.action);
  request.send(new FormData(form));
  button.disabled = true;
  status.textContent = 'Uploading';
});
