// 沉星 · 后台脚本。只在两种时候装上：在设置里开了推送，或者装到了桌面。
// 做两件事：收到推送时弹通知，点了打开那一层楼；没网时显示一句话，不露出浏览器的报错页。
// 不缓存帖子：每次都是去站上要新的。
"use strict";
var T = /*T*/{}; // 服务器填进来：站名、几句话、颜色

// 服务器给的站内地址是根路径的写法，装在子路径下时接在这个脚本管的范围后面。
function url(p) { return p && p.charAt(0) === "/" && p.charAt(1) !== "/" ? new URL(p.slice(1), self.registration.scope).href : p; }

self.addEventListener("install", function () { self.skipWaiting(); });
self.addEventListener("activate", function (e) {
  var nav = self.registration.navigationPreload;
  e.waitUntil(Promise.all([self.clients.claim(), nav ? nav.enable() : null]));
});

function esc(s) { return String(s).replace(/[&<>"]/g, function (c) { return "&#" + c.charCodeAt(0) + ";"; }); }
function offline() {
  return new Response("<!doctype html><html lang=\"" + esc(T.lang) + "\"><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>" + esc(T.name) + "</title>" +
    "<style>body{display:grid;place-content:center;justify-items:center;min-height:100vh;margin:0;padding:0 24px;box-sizing:border-box;background:" + esc(T.bg) + ";color:" + esc(T.ink) + ";font:16px/1.7 system-ui,sans-serif;text-align:center}" +
    "h1{margin:0 0 4px;font-size:20px}p{margin:0 0 22px;color:" + esc(T.ink2) + "}a{padding:9px 24px;border-radius:99px;background:" + esc(T.accent) + ";color:" + esc(T.on) + ";text-decoration:none}</style>" +
    "<h1>" + esc(T.title) + "</h1><p>" + esc(T.text) + "</p><a href=\"\">" + esc(T.again) + "</a>",
  { status: 503, headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" } });
}
self.addEventListener("fetch", function (e) {
  if (e.request.mode !== "navigate" || e.request.method !== "GET") return;
  e.respondWith(Promise.resolve(e.preloadResponse).then(function (r) { return r || fetch(e.request); }).catch(offline));
});

function badge(n) {
  if (!self.navigator.setAppBadge) return null;
  return (n > 0 ? self.navigator.setAppBadge(n) : self.navigator.clearAppBadge()).catch(function () { });
}
self.addEventListener("push", function (e) {
  var d = {};
  try { d = e.data.json(); } catch (err) { /* 看不懂的也要弹一条，不然浏览器会收回权限 */ }
  var o = { body: d.b || "", icon: url(d.i), badge: url(T.badge), data: { u: d.u || "/" }, lang: T.lang };
  if (d.g) { o.tag = d.g; o.renotify = true; }
  e.waitUntil(Promise.all([self.registration.showNotification(d.t || T.name, o), badge(d.n)]));
});

// 点通知：已经开着那个页面就切过去，没有就打开新的。别的页面不动，可能正写着东西。
self.addEventListener("notificationclick", function (e) {
  e.notification.close();
  var to = new URL(url((e.notification.data && e.notification.data.u) || "/"));
  e.waitUntil(self.clients.matchAll({ type: "window", includeUncontrolled: true }).then(function (cs) {
    var c = cs.filter(function (c) { return new URL(c.url).pathname === to.pathname; })[0];
    if (!c) return self.clients.openWindow(to.href);
    return c.focus().then(function (c) { return c.navigate(to.href); }).catch(function () { return self.clients.openWindow(to.href); });
  }));
});

// 浏览器自己换了推送的地址：告诉站上新的。
self.addEventListener("pushsubscriptionchange", function (e) {
  var old = e.oldSubscription, key = old && old.options && old.options.applicationServerKey;
  if (!e.newSubscription && !key) return;
  e.waitUntil(Promise.resolve(e.newSubscription || self.registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key })).then(function (sub) {
    return fetch(url("/push/on"), { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(sub) });
  }));
});
