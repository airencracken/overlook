// SPDX-License-Identifier: AGPL-3.0-or-later

// The paper needs the reader's time zone to know when their week ended. It
// goes into the address, so a reload or a link to an older week keeps it.
if (document.body.hasAttribute('data-ask-zone')) {
  const address = new URL(location.href);
  address.searchParams.set('zone', Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC');
  location.replace(address);
}

const print = document.querySelector('[data-print]');
if (document.querySelector('.colophon')) {
  print.hidden = false;
  print.addEventListener('click', async () => {
    // Pictures further down load only when needed, and printing needs them all.
    const pictures = [...document.images];
    for (const picture of pictures) picture.loading = 'eager';
    await Promise.allSettled(pictures.map((picture) => picture.decode()));
    window.print();
  });
}
