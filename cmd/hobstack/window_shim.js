// Put by the Windows window (WebView2) in every page, before its scripts. On macOS the WKWebView delegates do the same.
// External pages and app files opened in a "new tab" go to the system browser
// (message to Go, checked there again: parseBridge), the other app pages stay in the same window (a
// single window), the page title becomes the window title.
(() => {
  // only the main page: an iframe (the HTML preview from the explorer) does not talk to the window
  if (window.top !== window) return;
  window.hobstackApp = { platform: "windows" };
  const post = (msg) => {
    try { window.chrome.webview.postMessage(JSON.stringify(msg)); } catch (_) { /* no bridge: nothing */ }
  };

  // go: true = we handled the address. newWindow = asked as a new tab / window.
  const go = (raw, newWindow) => {
    let u;
    try { u = new URL(raw, location.href); } catch (_) { return false; }
    if (u.origin !== location.origin) {
      if (!/^(https?|mailto):$/.test(u.protocol)) return false;
      post({ type: "open", url: u.href });
      return true;
    }
    if (!newWindow) return false;
    if (u.pathname.startsWith("/api/")) post({ type: "open", url: u.href }); // file: in the browser, as on macOS
    else location.href = u.href; // another app page: here
    return true;
  };

  // at bubble on window: after the page's handlers (a click handled by the page has defaultPrevented)
  const onClick = (e) => {
    if (e.defaultPrevented || (e.type === "click" && e.button !== 0) || (e.type === "auxclick" && e.button !== 1)) return;
    const a = e.target instanceof Element ? e.target.closest("a[href]") : null;
    if (!a) return;
    // downloads from the page are taken by app.js (saved to Downloads by the server)
    if (a.hasAttribute("download") && new URL(a.href, location.href).origin === location.origin) return;
    const newWindow = a.target === "_blank" || e.ctrlKey || e.shiftKey || e.type === "auxclick";
    if (go(a.href, newWindow)) e.preventDefault();
  };
  window.addEventListener("click", onClick);
  window.addEventListener("auxclick", onClick);

  const open = window.open;
  window.open = function (raw, target, features) {
    if (raw && go(String(raw), true)) return null;
    return open.call(window, raw, target, features);
  };

  // a file / link dragged over a place that does not accept it would take the window (without an address bar) to it
  window.addEventListener("dragover", (e) => { if (!e.defaultPrevented) e.preventDefault(); });
  window.addEventListener("drop", (e) => { if (!e.defaultPrevented) e.preventDefault(); });

  let last = null;
  const sendTitle = () => {
    if (document.title === last) return;
    last = document.title;
    post({ type: "title", title: last });
  };
  document.addEventListener("DOMContentLoaded", () => {
    sendTitle();
    new MutationObserver(sendTitle).observe(document.head, { subtree: true, childList: true, characterData: true });
  });
})();
