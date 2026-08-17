// 沉星 · 页面上的小交互。没有框架，不用 eval，CSP 下能跑。
(function () {
  "use strict";

  var $ = function (sel, root) { return (root || document).querySelector(sel); };

  // 输入框跟着内容长高，最高到屏幕的六成。
  function grow(el) {
    if (!el || el.tagName !== "TEXTAREA") return;
    el.style.height = "auto";
    var max = Math.round(window.innerHeight * 0.6);
    el.style.height = Math.min(el.scrollHeight + 2, max) + "px";
  }

  function clearReplyTo() {
    var to = $("#reply-to"), chip = $("#reply-chip");
    if (to) to.value = "";
    if (chip) chip.hidden = true;
  }

  document.addEventListener("input", function (e) { grow(e.target); });

  // Ctrl/⌘ + Enter 发送。
  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape") {
      document.querySelectorAll("details.rx-add[open], details.menu[open], details.act-menu[open]").forEach(function (d) { d.open = false; });
      return;
    }
    if (e.key !== "Enter" || !(e.ctrlKey || e.metaKey)) return;
    var t = e.target;
    if (t.tagName !== "TEXTAREA" || !t.form) return;
    e.preventDefault();
    if (t.form.requestSubmit) t.form.requestSubmit(); else t.form.submit();
  });

  // 换配色、换白天 / 黑夜：直接改 <html> 上的属性并记进 Cookie，不刷新页面。
  function setPref(name, value, attr, sel) {
    document.documentElement.setAttribute(attr, value);
    document.cookie = name + "=" + value + "; path=/; max-age=31536000; samesite=lax";
    document.querySelectorAll(sel).forEach(function (a) {
      a.classList.toggle("on", a.getAttribute(attr.replace("data-", "data-set-")) === value);
    });
  }

  document.addEventListener("click", function (e) {
    var t = e.target;

    var pick = t.closest && t.closest("[data-set-theme], [data-set-mode]");
    if (pick) {
      e.preventDefault();
      if (pick.hasAttribute("data-set-theme")) setPref("theme", pick.getAttribute("data-set-theme"), "data-theme", "[data-set-theme]");
      else setPref("mode", pick.getAttribute("data-set-mode"), "data-mode", "[data-set-mode]");
      return;
    }

    // 点「回复」：记下回的是哪一楼，显示提示，光标放进输入框。
    var act = t.closest && t.closest("[data-reply-floor]");
    if (act) {
      var body = $("#reply-body"), to = $("#reply-to"), chip = $("#reply-chip");
      if (body && to) {
        e.preventDefault();
        to.value = act.getAttribute("data-reply-floor");
        if (chip) {
          var tpl = chip.getAttribute("data-tpl") || "{name} · {floor}";
          $("#reply-chip-text").textContent = tpl
            .replace("{name}", act.getAttribute("data-reply-name") || "")
            .replace("{floor}", act.getAttribute("data-reply-label") || ("#" + to.value));
          chip.hidden = false;
        }
        body.focus({ preventScroll: true });
        $("#reply").scrollIntoView({ block: "center", behavior: "smooth" });
      }
      return;
    }

    if (t.id === "reply-cancel") {
      clearReplyTo();
      var b = $("#reply-body");
      if (b) b.focus();
      return;
    }

    // 点菜单外面，菜单收起来。
    document.querySelectorAll("details.rx-add[open], details.menu[open], details.act-menu[open]").forEach(function (d) {
      if (!d.contains(t)) d.open = false;
    });
  });

  // 地址带 #锚点、锚点是一个折叠块时把它展开（比如从举报队列点"处理作者"到个人主页的 #ban）。
  function openHash() {
    var id = decodeURIComponent(location.hash.slice(1));
    var el = id && document.getElementById(id);
    if (el && el.tagName === "DETAILS") el.open = true;
  }
  openHash();
  window.addEventListener("hashchange", openHash);

  // 回帖成功后清空输入框。服务器返回 HX-Retarget 表示出错了，出错时保留内容。
  document.addEventListener("htmx:afterRequest", function (e) {
    var form = e.detail.elt;
    if (!form || !form.hasAttribute || !form.hasAttribute("data-reset-on-success")) return;
    var xhr = e.detail.xhr;
    if (!e.detail.successful || (xhr && xhr.getResponseHeader("HX-Retarget"))) return;
    form.reset();
    clearReplyTo();
    var err = $("#reply-error");
    if (err) err.textContent = "";
    var ta = form.querySelector("textarea");
    if (ta) ta.style.height = "";
  });

  // 新楼层追加进来以后，闪一下并滚到它。
  document.addEventListener("htmx:afterSwap", function (e) {
    if (!e.detail.target || e.detail.target.id !== "posts") return;
    var posts = e.detail.target.querySelectorAll(".post");
    var last = posts[posts.length - 1];
    if (!last) return;
    last.classList.add("post-new");
    last.scrollIntoView({ block: "nearest", behavior: "smooth" });
  });

  // 时间的悬停提示换成访客自己时区的时间（服务器存的是 UTC）。
  function localTimes(root) {
    (root || document).querySelectorAll("time[datetime]").forEach(function (el) {
      var d = new Date(el.getAttribute("datetime"));
      if (!isNaN(d)) el.title = d.toLocaleString(document.documentElement.lang || undefined, { dateStyle: "medium", timeStyle: "short" });
    });
  }
  document.addEventListener("htmx:load", function (e) { localTimes(e.detail.elt); });
  localTimes();

  document.querySelectorAll("textarea").forEach(function (t) { if (t.value) grow(t); });

  // 缪斯风格首页：状态栏上的时钟、打开页面多久了，大日期换成访客本地的日期。
  var clock = $("[data-clock]"), session = $("[data-session]"), date = $("[data-date]");
  if (clock || session || date) {
    var pad = function (n) { return (n < 10 ? "0" : "") + n; };
    var start = Date.now();
    var tick = function () {
      var now = new Date();
      if (clock) clock.textContent = now.getFullYear() + "/" + pad(now.getMonth() + 1) + "/" + pad(now.getDate()) + " " + pad(now.getHours()) + ":" + pad(now.getMinutes()) + ":" + pad(now.getSeconds());
      if (session) {
        var s = Math.floor((Date.now() - start) / 1000);
        session.textContent = pad(Math.floor(s / 3600)) + ":" + pad(Math.floor(s / 60) % 60) + ":" + pad(s % 60);
      }
      if (date) {
        var d = date.querySelector("[data-d]"), m = date.querySelector("[data-m]"), y = date.querySelector("[data-y]");
        if (d) d.textContent = pad(now.getDate());
        if (m) m.textContent = pad(now.getMonth() + 1);
        if (y) y.textContent = pad(now.getFullYear() % 100);
      }
    };
    tick();
    setInterval(tick, 1000);
  }
})();
