// The tray panel's script, beside the shared live-update script
// (package ui's live.js). It runs as the page's head is read, so a
// link's click is caught from the first; the rest waits for the page,
// and so for live.js, which it needs, and which runs before:
//
// - The app pushes the parts that changed as "panel" Wails events,
//   since WebView2 holds server-sent events back until their response
//   ends. They go to silkpool.apply, which morphs them in.
// - The window tells the app, as a "panel:shown" event, when it has
//   taken in a page the app rendered: once it listens for pushes, and
//   after a form's answer is morphed in, which the live-update script
//   says with "silkpool:shown". A push and a page reach the window by
//   different routes, in either order, so the app then pushes every part
//   again, and the panel shows the node as it is now (#355).
// - The window is as tall as the panel: its height goes to the app as a
//   "panel:height" event whenever it changes, as when the buttons wrap
//   or the editor opens.
// - A link that opens a new window, such as a job's run or the
//   dashboard, opens in the browser instead. The first clicked before
//   the runtime has loaded opens once it has, and any clicked after it
//   meanwhile don't, as Wails' opens could reach the browser in either
//   order (#389).
(() => {
  'use strict';

  let wails = null;
  let height = 0;
  // pending is the first link clicked before the runtime loaded, to
  // open once it has.
  let pending = '';
  // panel is the panel, once the page is read.
  let panel = null;

  function fit() {
    const h = Math.ceil(panel.getBoundingClientRect().height);
    if (!wails || h === height) return;
    height = h;
    wails.Events.Emit('panel:height', h);
  }

  const shown = () => {
    if (wails) wails.Events.Emit('panel:shown');
  };
  document.addEventListener('silkpool:shown', shown);

  document.addEventListener('click', (e) => {
    const a = e.target instanceof Element && e.target.closest('a[target="_blank"]');
    if (!a) return;
    e.preventDefault();
    const url = new URL(a.href);
    if (url.protocol !== 'https:' && url.protocol !== 'http:') return;
    if (wails) wails.Browser.OpenURL(url.href);
    else pending = pending || url.href;
  });

  // The runtime is Wails' own, which its asset server serves beside the
  // panel's files.
  document.addEventListener('DOMContentLoaded', () => {
    panel = document.querySelector('.pnl');
    import('/wails/runtime.js').then((rt) => {
      wails = rt;
      if (pending) rt.Browser.OpenURL(pending);
      pending = '';
      rt.Events.On('panel', (e) => window.silkpool.apply(e.data));
      shown();
      new ResizeObserver(fit).observe(panel);
      fit();
    });
  });
})();
