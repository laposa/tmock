// Live reload for development (DEV_STATIC_DIR, `make dev`). Not embedded in the binary:
// the layout adds it only when the static files are served from disk.
//
// Listens to the server's change stream (internal/web/devreload.go):
//   - "css": a stylesheet changed. Each stylesheet is loaded again under a new URL and
//     the old one removed once the new one has loaded, so the page keeps its state
//     (open dialogs, form input, scroll position) and does not flash unstyled.
//   - "reload": another file changed (app.js, an image): the page reloads.
// When the stream drops and comes back (the server was restarted, for example after a
// Go change and `make dev`), the page reloads too.
(() => {
  const source = new EventSource('/dev/reload');
  let lost = false;

  source.addEventListener('error', () => { lost = true; });
  source.addEventListener('open', () => {
    if (lost) location.reload();
  });
  source.addEventListener('reload', () => location.reload());
  source.addEventListener('css', () => {
    for (const link of document.querySelectorAll('link[rel="stylesheet"]')) {
      const url = new URL(link.href);
      url.searchParams.set('reload', Date.now());
      const next = link.cloneNode();
      next.href = url.href;
      next.addEventListener('load', () => link.remove(), { once: true });
      next.addEventListener('error', () => next.remove(), { once: true });
      link.after(next);
    }
    console.info('tmock: styles reloaded');
  });
})();
