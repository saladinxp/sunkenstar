// 沉星 · 页面上的小交互。没有框架，不用 eval，CSP 下能跑。
(function () {
  "use strict";

  var $ = function (sel, root) { return (root || document).querySelector(sel); };

  // 装在子路径下时（<html data-base="/forum">），这里自己拼的站内地址要加上前缀；
  // 页面里写好的地址服务器已经加过了，服务器给的 next、redirect 是根路径的写法，用之前也过一遍 site。
  var base = document.documentElement.getAttribute("data-base") || "";
  var site = function (p) { return base + p; };
  var cookiePath = base || "/"; // 和服务器设的 Cookie 一样的 Path，不然删不掉、也会和别的论坛串

  // 大屏幕上整页放大了几倍（app.css 的 --z）。getBoundingClientRect、clientX、innerHeight 是屏幕上的像素，写进 style 之前除以它。
  function pageZoom() { return document.body.currentCSSZoom || 1; }

  // 输入框跟着内容长高，最高到屏幕的六成。
  function grow(el) {
    if (!el || el.tagName !== "TEXTAREA" || el.hidden || el.hasAttribute("data-fixed")) return; // 藏着（在看预览）时量不出高度
    el.style.height = "auto";
    var max = Math.round(window.innerHeight * 0.6 / pageZoom());
    el.style.height = Math.min(el.scrollHeight + 2, max) + "px";
  }

  function clearReplyTo() {
    var to = $("#reply-to"), chip = $("#reply-chip");
    if (to) to.value = "";
    if (chip) chip.hidden = true;
  }

  // 普通模式的编辑器（editor.js），没在用时是 null。用着时内容以它为准，它每次改动后把 Markdown 写回输入框。
  function veOf(ta) { return ta && ta._ve && ta._ve.on ? ta._ve : null; }
  // 光标放进正在用的那个：普通模式的编辑器，或者输入框。
  function focusBox(ta) {
    var ve = veOf(ta);
    if (ve) ve.focus(); else ta.focus({ preventScroll: true });
  }

  var finePointer = !!(window.matchMedia && window.matchMedia("(pointer: fine)").matches);

  // 把 ta 的 start 到 end 换成 text，选中 from 到 to。正在写的时候走浏览器自己的插入，Ctrl+Z 能撤销；
  // 手机上点表情这些没在写的时候直接改，不抢焦点：一聚焦就弹出键盘。
  function putText(ta, start, end, text, from, to) {
    if (finePointer || document.activeElement === ta) { replaceRange(ta, start, end, text, from, to); return; }
    ta.value = ta.value.slice(0, start) + text + ta.value.slice(end);
    ta.setSelectionRange(from, to);
    ta.setAttribute("data-touched", "");
    grow(ta);
    draftSoon(ta.form);
  }

  // 把引用放进回复框：输入框点过时放在光标处，否则放在最后，和前后的文字之间空一行。同一段引用不重复放。
  function insertQuote(ta, text) {
    if (veOf(ta)) { ta._ve.quote(text); return; }
    var v = ta.value;
    if (v.indexOf(text.replace(/\s+$/, "")) >= 0) return;
    var at = ta.hasAttribute("data-touched") ? ta.selectionStart : v.length;
    var before = v.slice(0, at).replace(/\s+$/, "").length, after = v.length - v.slice(at).replace(/^\s+/, "").length;
    text = (before ? "\n\n" : "") + text;
    putText(ta, before, after, text, before + text.length, before + text.length);
  }

  document.addEventListener("input", function (e) { grow(e.target); });

  // Ctrl/⌘ + Enter 发送。
  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape") {
      // 评论框里还没写东西时，Esc 收起评论框。
      if (e.target.classList && e.target.classList.contains("cm-input") && !e.target.value && e.target.form) {
        e.target.form.hidden = true;
        return;
      }
      document.querySelectorAll("details.rx-add[open], details.menu[open], details.act-menu[open], details.ed-menu[open]").forEach(function (d) { d.open = false; });
      return;
    }
    if (e.key !== "Enter" || !(e.ctrlKey || e.metaKey)) return;
    var t = e.target;
    if (t.tagName !== "TEXTAREA" || !t.form) return;
    e.preventDefault();
    if (t.form.requestSubmit) t.form.requestSubmit(); else t.form.submit();
  });

  // 筛选的下拉框换了就查，后台标题右边的开关点了就存，不用再点"找""保存"（没开 JS 时还要点）。
  document.addEventListener("change", function (e) {
    var t = e.target;
    if (!t.form || !t.hasAttribute("data-auto-submit") || !t.form.requestSubmit) return;
    if (t.checked && t.hasAttribute("data-ask") && !window.confirm(t.getAttribute("data-ask"))) t.checked = false;
    else t.form.requestSubmit();
  });

  // 换配色、换白天 / 黑夜、换列表密度：直接改 <html> 上的属性并记进 Cookie，不刷新页面。
  function setPref(name, value, attr, sel) {
    var root = document.documentElement;
    root.setAttribute(attr, value);
    document.cookie = name + "=" + value + "; path=" + cookiePath + "; max-age=31536000; samesite=lax" + (location.protocol === "https:" ? "; secure" : "");
    document.querySelectorAll(sel).forEach(function (a) {
      a.classList.toggle("on", a.getAttribute(attr.replace("data-", "data-set-")) === value);
    });
  }

  // 安装向导：换成"大站"时，数据库在别的机器上，把没改过的 127.0.0.1 清掉、加密打开；换回来再填上。自己改过的不动。
  document.addEventListener("change", function (e) {
    if (e.target.name !== "db" || !e.target.closest(".setup-db")) return;
    var host = document.getElementById("pg_host"), ssl = document.getElementById("pg_sslmode"), near = host.getAttribute("data-near"), far = e.target.value === "remote";
    if (e.target.value === "sqlite") return;
    if (host.value === (far ? near : "")) host.value = far ? "" : near;
    if (ssl.value === (far ? "disable" : "require") && (far || ssl.hasAttribute("data-auto"))) {
      ssl.value = far ? "require" : "disable";
      ssl.toggleAttribute("data-auto", far);
    }
  });

  // 安装向导和后台"站点"：点了配色当场换上看看，还没保存，不记进 Cookie。
  document.addEventListener("change", function (e) {
    if (e.target.name !== "theme" || !e.target.closest("[data-theme-pick]")) return;
    var own = e.target.closest(".pick-opt").querySelector("[data-color-pick]");
    if (own) return tryColor(own);
    dropColor(); // 刚挑的颜色还没加载完就点了别的，别等它来了又换回去
    document.documentElement.setAttribute("data-theme", e.target.value);
  });

  // 站长自己挑颜色：一边挑一边看。整套配色由服务器算好（和保存以后用的是同一份），这里只换样式表的地址。
  // 只认最后挑的那个：前面的还没加载完就丢掉，不然谁后到、谁排在后面，看到的就是谁。
  var colorWait = 0, colorTry = null;
  function dropColor() {
    clearTimeout(colorWait);
    if (colorTry) colorTry.remove();
    colorTry = null;
  }
  function tryColor(input) {
    dropColor();
    colorWait = setTimeout(function () {
      var old = document.getElementById("color-css");
      var link = colorTry = document.createElement("link");
      link.rel = "stylesheet";
      link.href = base + "/site/color.css?c=" + input.value.replace("#", "");
      link.onload = function () {
        if (link !== colorTry) return;
        colorTry = null;
        if (old) old.remove();
        link.id = "color-css";
        document.documentElement.setAttribute("data-theme", "custom");
      };
      (old || document.querySelector('link[href*="skin-"]')).after(link);
    }, 120);
  }
  document.addEventListener("input", function (e) {
    if (!e.target.hasAttribute || !e.target.hasAttribute("data-color-pick")) return;
    e.target.closest(".pick-opt").querySelector('input[type="radio"]').checked = true;
    tryColor(e.target);
  });

  // 关掉公告：记住关的是哪一条，不刷新页面。
  document.addEventListener("submit", function (e) {
    var bar = e.target.closest && e.target.closest("[data-notice]");
    if (!bar) return;
    e.preventDefault();
    document.cookie = "notice=" + bar.getAttribute("data-notice") + "; path=" + cookiePath + "; max-age=15552000; samesite=lax" + (location.protocol === "https:" ? "; secure" : "");
    bar.remove();
  });

  // 发帖页换版块：选的是匿名版块时显示"这是匿名版块"的提示；选的是求助版时不用勾"求助"；能用"回复可见"的才有那个按钮。
  document.addEventListener("change", function (e) {
    var sel = e.target;
    if (sel.id !== "board" || !sel.form) return;
    var note = sel.form.querySelector("[data-anon-note]");
    var opt = sel.options[sel.selectedIndex];
    if (note) note.hidden = !(opt && opt.hasAttribute("data-anon"));
    var trade = sel.form.querySelector("[data-trade-note]");
    if (trade) trade.hidden = !(opt && opt.hasAttribute("data-trade"));
    var help = sel.form.querySelector("[data-help-compose]");
    if (help) help.toggleAttribute("data-forced", !!(opt && opt.hasAttribute("data-help")));
    var hide = sel.form.querySelector("[data-hide-tool]");
    if (hide) {
      hide.toggleAttribute("data-off", !(opt && opt.hasAttribute("data-hide")));
      hide.hidden = hide.hasAttribute("data-off");
    }
  });

  // 发帖页选标签：只留下选中的那个版块的标签，没有标签的版块不显示这一格。换版块、恢复草稿时跟着换。
  (function () {
    var box = document.querySelector("[data-tag-field]"), board = document.getElementById("board");
    if (!box || !board) return;
    var sel = box.querySelector("select"), first = sel.options[0];
    var groups = Array.prototype.slice.call(sel.querySelectorAll("optgroup"));
    function show() {
      var now = null, had = sel.value;
      groups.forEach(function (g) { if (g.getAttribute("data-board") === board.value) now = g; });
      var must = !!now && now.hasAttribute("data-must");
      while (sel.children.length > 1) sel.removeChild(sel.lastChild);
      first.textContent = sel.getAttribute(must ? "data-must" : "data-none");
      if (now) Array.prototype.forEach.call(now.children, function (o) { sel.appendChild(o.cloneNode(true)); });
      // 没选过时留着页面给的（从只看一个标签的列表点进来，那个标签先选上了）。
      if (had) sel.value = had;
      if (sel.selectedIndex < 0) sel.value = "";
      sel.required = must;
      box.hidden = !now;
    }
    board.addEventListener("change", show);
    // 恢复的草稿里选的标签已经没有了：别显示成空白。
    sel.addEventListener("change", function () { if (sel.selectedIndex < 0) sel.value = ""; });
    show();
  })();

  // 搜索页选标签：选了版块只列它的标签，它没有标签就不让选；没选版块的都列着，选了哪个标签，版块跟着换过去。
  (function () {
    var tag = document.querySelector("[data-sx-tag]"), board = document.querySelector("[data-sx-board]");
    if (!tag || !board) return;
    var groups = Array.prototype.slice.call(tag.querySelectorAll("optgroup"));
    function show() {
      var had = tag.value, any = false;
      groups.forEach(function (g) {
        var on = !board.value || g.getAttribute("data-board") === board.value;
        if (on) { tag.appendChild(g); any = true; } else if (g.parentNode) g.parentNode.removeChild(g);
      });
      tag.value = had;
      if (tag.selectedIndex < 0) tag.value = "";
      tag.disabled = !any;
    }
    board.addEventListener("change", show);
    tag.addEventListener("change", function () {
      var g = tag.selectedOptions[0] && tag.selectedOptions[0].parentNode;
      if (g && g.hasAttribute && g.hasAttribute("data-board") && !board.value) { board.value = g.getAttribute("data-board"); show(); }
    });
    show();
  })();

  document.addEventListener("click", function (e) {
    var t = e.target;

    var pick = t.closest && t.closest("[data-set-theme], [data-set-mode], [data-set-density]");
    if (pick) {
      e.preventDefault();
      if (pick.hasAttribute("data-set-theme")) setPref("theme", pick.getAttribute("data-set-theme"), "data-theme", "[data-set-theme]");
      else if (pick.hasAttribute("data-set-mode")) setPref("mode", pick.getAttribute("data-set-mode"), "data-mode", "[data-set-mode]");
      else setPref("density", pick.getAttribute("data-set-density"), "data-density", "[data-set-density]");
      return;
    }

    // 视频封面：点了才换成视频网站的播放器，打开帖子时不连视频网站。按着 Ctrl、⌘、Shift 点还是在新标签页打开原视频。
    var vc = t.closest && t.closest("a.video-cover[data-embed]");
    if (vc) {
      var src = vc.getAttribute("data-embed");
      if (e.ctrlKey || e.metaKey || e.shiftKey || !/^https:\/\//.test(src)) return;
      e.preventDefault();
      var frame = document.createElement("iframe");
      frame.className = "video-frame";
      frame.src = src;
      frame.title = vc.getAttribute("aria-label") || vc.textContent;
      frame.allow = "autoplay; fullscreen; picture-in-picture; encrypted-media; clipboard-write";
      frame.allowFullscreen = true;
      frame.referrerPolicy = "strict-origin-when-cross-origin";
      vc.replaceWith(frame);
      frame.focus();
      return;
    }

    // 楼中楼：点楼层上的「评论」打开评论框；点某条评论后面的「回复」打开评论框，记下回复的是哪条。
    var cm = t.closest && t.closest("[data-cm-open]");
    if (cm) {
      var cf = document.getElementById("cf" + cm.getAttribute("data-cm-open"));
      if (cf) {
        e.preventDefault();
        var cto = cm.getAttribute("data-cm-to") || "", input = cf.querySelector(".cm-input");
        cf.querySelector(".cm-reply-to").value = cto;
        input.placeholder = cto
          ? (cf.getAttribute("data-tpl") || "{name}").replace("{name}", cm.getAttribute("data-cm-name") || "")
          : cf.getAttribute("data-placeholder") || "";
        cf.hidden = false;
        input.focus();
      }
      return;
    }

    // 点「回复」「引用」：记下回的是哪一楼，显示提示，光标放进输入框；「引用」还把那一楼的摘要放进去。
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
        // 先放引用再聚焦：聚焦会把输入框标成"点过"，引用就该放在光标处了。
        var quote = act.getAttribute("data-quote");
        if (quote) insertQuote(body, quote);
        focusBox(body);
        $("#reply").scrollIntoView({ block: "center", behavior: "smooth" });
      }
      return;
    }

    // 锁着的内容上的「去回帖」：光标直接放进回复框。
    var go = t.closest && t.closest("[data-go-reply]");
    if (go && $("#reply-body")) {
      e.preventDefault();
      writeMode($("#reply-body"));
      focusBox($("#reply-body"));
      $("#reply").scrollIntoView({ block: "center", behavior: "smooth" });
      return;
    }

    // 点骰子菜单里的一种：在光标处插入一行 /roll，菜单收起来。
    var dice = t.closest && t.closest("[data-dice-insert]");
    if (dice) {
      var dta = $(dice.getAttribute("data-dice-insert"));
      if (dta) {
        if (veOf(dta)) dta._ve.dice(dice.getAttribute("data-dice"));
        else {
          insertLine(dta, dice.getAttribute("data-dice"));
          dta.focus();
        }
      }
      var dm = dice.closest("details");
      if (dm) dm.open = false;
      return;
    }

    // 剧透菜单：选中了字就把它盖住（或者折叠起来），没选中时插入一个样子，占位的字选中着，直接打字就换掉。
    var sp = t.closest && t.closest("[data-spoiler-insert]");
    if (sp) {
      var sta = $(sp.getAttribute("data-spoiler-insert")), sm = sp.closest("details");
      if (sm) sm.open = false;
      if (sta) {
        var sin = [sp.hasAttribute("data-block"), sp.getAttribute("data-ph") || "", sp.getAttribute("data-word")];
        if (veOf(sta)) sta._ve.spoiler(sin[0], sin[1], sin[2]);
        else {
          insertSpoiler(sta, sin[0], sin[1], sin[2]);
          sta.focus();
        }
      }
      return;
    }

    // 表情面板：点上面的表情包换一页；点表情插到光标处，面板留着可以接着点；贴纸单独插一行，插完收起来。
    var etab = t.closest && t.closest("[data-emo-tab]");
    if (etab) {
      emoTab(etab.closest("[data-emoji-picker]"), etab.getAttribute("data-emo-tab"));
      return;
    }
    var emo = t.closest && t.closest("[data-emoji]");
    if (emo) {
      var em = emo.closest("[data-emoji-target]"), eta = em && $(em.getAttribute("data-emoji-target"));
      if (eta) {
        var code = emo.getAttribute("data-emoji"), big = emo.hasAttribute("data-sticker");
        if (big) em.open = false;
        if (veOf(eta)) eta._ve.emoji(emo, big || finePointer);
        else if (big) {
          insertLine(eta, code);
          eta.focus();
        } else {
          insertInline(eta, code);
          // 手机上不聚焦：一聚焦就弹出键盘，把面板挤走了。
          if (finePointer) eta.focus({ preventScroll: true });
        }
        rememberEmoji(code);
      }
      return;
    }

    // 要点两次的按钮（后台删表情）：第一次点只是变红，3 秒内再点一次才提交。
    var arm = t.closest && t.closest("[data-arm]");
    if (arm && !arm.classList.contains("armed")) {
      e.preventDefault();
      var was = arm.getAttribute("aria-label");
      arm.classList.add("armed");
      arm.setAttribute("aria-label", arm.getAttribute("data-arm"));
      arm.title = arm.getAttribute("data-arm");
      setTimeout(function () {
        arm.classList.remove("armed");
        arm.setAttribute("aria-label", was);
        arm.title = was;
      }, 3000);
      return;
    }

    // 点「图片」「附件」：选文件上传。
    var up = t.closest && t.closest("[data-upload]");
    if (up) {
      var ta = $(up.getAttribute("data-upload"));
      if (!ta) return;
      var input = document.createElement("input");
      input.type = "file";
      input.accept = up.getAttribute("data-pick");
      input.multiple = true;
      input.hidden = true;
      input.addEventListener("change", function () {
        uploadFiles(ta, up, input.files);
        input.remove();
        // 电脑上回到输入框里，接着就能写；手机上不回，会弹出键盘把刚放进去的图挤走。
        if (finePointer) { if (veOf(ta)) ta._ve.focus(); else ta.focus({ preventScroll: true }); }
      });
      document.body.appendChild(input);
      input.click();
      return;
    }

    if (t.id === "reply-cancel") {
      e.preventDefault();
      clearReplyTo();
      var b = $("#reply-body");
      if (b) focusBox(b);
      return;
    }

    // 点菜单外面，菜单收起来。
    document.querySelectorAll("details.rx-add[open], details.menu[open], details.act-menu[open], details.ed-menu[open]").forEach(function (d) {
      if (!d.contains(t)) d.open = false;
    });
  });

  // ---- 上传图片和附件：点按钮选、往输入框里粘贴、拖进输入框 ----
  // 一个一个传，先在光标处放一行"上传中"的占位，传好了换成图片的 Markdown，附件是一个链接。

  var canUpload = !!(window.fetch && window.FormData);
  var uploadSeq = 0;

  function showUploadButtons(root) {
    if (!canUpload) return;
    (root || document).querySelectorAll("[data-upload]").forEach(function (b) { b.hidden = false; });
  }

  // 输入框对应的上传按钮（按钮隐藏着表示不能上传）。
  function uploadButtonFor(ta) {
    if (!canUpload || !ta || ta.tagName !== "TEXTAREA" || !ta.id) return null;
    var b = document.querySelector('[data-upload="#' + ta.id + '"]');
    return b && !b.hidden ? b : null;
  }

  function uploadMsg(form, text) {
    var el = form && form.querySelector(".upload-msg");
    if (!el) return;
    el.textContent = text || "";
    el.hidden = !text;
  }

  function uploadingCount(form, delta) {
    var n = Math.max(0, (+form.getAttribute("data-uploading") || 0) + (delta || 0));
    if (delta) form.setAttribute("data-uploading", n);
    if (delta && !n) { // 都传完了：点过发布的话，"还没传完"那句收起来
      var b = form.querySelector("[data-upload]"), el = form.querySelector(".upload-msg");
      if (b && el && el.textContent === b.getAttribute("data-wait")) uploadMsg(form, "");
    }
    return n;
  }

  // 在光标处插入一行；输入框还没点过时加在最后。
  function insertLine(ta, text) {
    var v = ta.value, start = v.length, end = v.length;
    if (ta.hasAttribute("data-touched")) { start = ta.selectionStart; end = ta.selectionEnd; }
    var before = v.slice(0, start), after = v.slice(end);
    var line = (before && !/\n$/.test(before) ? "\n" : "") + text + (after && !/^\n/.test(after) ? "\n" : "");
    putText(ta, start, end, line, start + line.length, start + line.length);
  }

  // 盖住选中的字：一句话的两边加 ||，一大段的（或者选中的字里有空行）放进 :::spoiler 折叠块。word 是 hide 时放进回复可见。
  function insertSpoiler(ta, block, ph, word) {
    var v = ta.value, start = v.length, end = v.length;
    if (ta.hasAttribute("data-touched")) { start = ta.selectionStart; end = ta.selectionEnd; }
    // 选中的字两头的空白留在外面：竖线要挨着字才算。
    while (start < end && /\s/.test(v.charAt(start))) start++;
    while (end > start && /\s/.test(v.charAt(end - 1))) end--;
    var before = v.slice(0, start), after = v.slice(end), text = v.slice(start, end) || ph;
    // 选中的正好是盖着的那几个字：再点一下就去掉。
    var had = block ? before.match(/(?:^|\n):{3,}(\w+)\n$/) : before.match(/\|\|$/), end2 = after.match(block ? /^\n:{3,}(?=\n|$)/ : /^\|\|/);
    if (start < end && had && end2 && (!block || had[1] === (word || "spoiler"))) {
      var cut = start - had[0].length + (had[0].charAt(0) === "\n" ? 1 : 0);
      replaceRange(ta, cut, end + end2[0].length, text, cut, cut + text.length);
      return;
    }
    var open = "||", close = "||";
    if (block || /\n\s*\n/.test(text)) {
      // 里面已经有折叠块时，外面这层多写一个冒号。
      var fence = (text.match(/^ {0,3}:{3,}/gm) || []).reduce(function (n, f) { return Math.max(n, f.trim().length + 1); }, 3);
      fence = new Array(fence + 1).join(":");
      open = (before && !/\n$/.test(before) ? "\n" : "") + fence + (word || "spoiler") + "\n";
      close = "\n" + fence + (after && !/^\n/.test(after) ? "\n" : "");
    }
    var from = start + open.length;
    putText(ta, start, end, open + text + close, from, from + text.length);
  }

  // 把占位换成 md；md 为空时连同它那一行的换行一起去掉。用户已经删掉了占位就什么都不做。
  function replaceLine(ta, tag, md) {
    if (ta._ve) ta._ve.uploaded(tag, md);
    if (veOf(ta)) return;
    var v = ta.value, i = v.indexOf(tag);
    if (i < 0) return;
    var j = i + tag.length;
    if (!md && v.charAt(j) === "\n") j++;
    else if (!md && i > 0 && v.charAt(i - 1) === "\n") i--;
    var caret = ta.selectionStart, shift = md.length - (j - i);
    ta.value = v.slice(0, i) + md + v.slice(j);
    if (caret >= j) caret += shift; else if (caret > i) caret = i + md.length;
    ta.setSelectionRange(caret, caret);
    grow(ta);
    draftSoon(ta.form);
  }

  function uploadFiles(ta, btn, files) {
    // 图片和附件一样地选、粘贴、拖进来，看是什么分开传：没有 data-max 是不能传图片，没有 data-exts 是不能传附件。
    var form = ta.form, max = +btn.getAttribute("data-max") || 0, jobs = [], msg = "";
    var exts = (btn.getAttribute("data-exts") || "").split(" "), fileMax = +btn.getAttribute("data-file-max") || 0;
    for (var i = 0; i < files.length; i++) {
      var f = files[i], ext = (/\.([a-z0-9]+)$/i.exec(f.name || "") || ["", ""])[1].toLowerCase();
      var isImg = max > 0 && /^image\/(jpeg|png|gif|webp)$/.test(f.type);
      if (!isImg && !(fileMax && ext && exts.indexOf(ext) >= 0)) { msg = btn.getAttribute("data-bad"); continue; }
      if (f.size > (isImg ? max : fileMax)) { msg = btn.getAttribute(isImg ? "data-too-large" : "data-file-too-large"); continue; }
      var tag = "![" + btn.getAttribute("data-uploading") + " " + (f.name || "image").replace(/[^\p{L}\p{N} .-]/gu, "") + " #" + (++uploadSeq) + "]()";
      if (veOf(ta)) ta._ve.upload(tag); else insertLine(ta, tag);
      jobs.push({ file: f, tag: tag, to: isImg ? "/upload" : "/files" });
    }
    uploadMsg(form, msg);
    if (!jobs.length) return;
    uploadingCount(form, jobs.length);
    var failed = btn.getAttribute("data-failed");
    var next = function () {
      var job = jobs.shift();
      if (!job) return;
      var fd = new FormData();
      fd.append("file", job.file, job.file.name || "image");
      fetch(site(job.to), { method: "POST", body: fd, credentials: "same-origin", headers: { Accept: "application/json" } })
        .then(function (res) {
          return res.json().catch(function () { return {}; }).then(function (j) {
            if (!res.ok || !j.markdown) throw { msg: j.error || failed };
            return j;
          });
        })
        .then(function (j) { replaceLine(ta, job.tag, j.markdown); })
        .catch(function (e) {
          replaceLine(ta, job.tag, "");
          uploadMsg(form, (e && e.msg) || failed);
        })
        .then(function () {
          uploadingCount(form, -1);
          next();
        });
    };
    next();
  }

  // 骰子、剧透和表情菜单要 JS 才能插入，没开 JS 时不显示。表情面板取回来以后填上"最近用过"。
  function showDiceMenus(root) {
    (root || document).querySelectorAll("[data-dice-menu], [data-spoiler-menu], [data-emoji-menu], [data-hide-tool]:not([data-off])").forEach(function (m) { m.hidden = false; });
    if (root && root.matches && root.matches("[data-emoji-picker]")) fillRecent(root);
    else (root || document).querySelectorAll("[data-emoji-picker]").forEach(fillRecent);
  }

  // ---- 表情面板 ----

  var recentKey = base + "emoji-recent", recentMax = 16; // 同一个域名下装了几个论坛时各记各的

  // 在光标处插入一段文字（表情的代码）；输入框还没点过时加在最后。
  function insertInline(ta, text) {
    var v = ta.value, start = v.length, end = v.length;
    if (ta.hasAttribute("data-touched")) { start = ta.selectionStart; end = ta.selectionEnd; }
    putText(ta, start, end, text, start + text.length, start + text.length);
  }

  // ---- 写 @ 时提示名字 ----

  // 在能 @ 人的输入框（data-at 是正在哪个主题里写，发新帖是 0）里打了 @，光标下面列几个人，点一下或者回车补全。
  // 名单由服务器给（GET /mentions）：先这个帖子里的，再我关注的，再全站。前面是英文字母、数字和 ._-+/=@ 的不算，和服务器认 @ 的规矩一样。
  var atRe = /(?:^|[^A-Za-z0-9._\-+/=@])@([\p{L}\p{N}_-]{0,20})$/u;
  var at = { box: null, say: null, ta: null, q: "", from: -1, off: -1, seq: 0, timer: 0, busy: false, got: {}, since: 0 };

  // 打字的地方对应的输入框：普通模式的编辑框（id 是输入框的加上 -ve）也算它的。
  function atBox(el) {
    if (!el || !el.matches) return null;
    if (el.matches("[data-at]")) return el;
    var ta = el.classList.contains("ve") && document.getElementById(el.id.replace(/-ve$/, ""));
    return ta && ta.hasAttribute("data-at") ? ta : null;
  }

  // 光标前面正在写的 @：打到了哪几个字、@ 在第几个字、在屏幕上的哪里。不是在写 @ 时是 null。
  function atNow(ta) {
    var ve = veOf(ta), m;
    if (ve) {
      var hit = ve.typing(atRe);
      return hit && { q: hit.q, from: hit.from, rect: hit.rect };
    }
    var end = ta.selectionStart, v = ta.value.slice(0, end);
    if (end !== ta.selectionEnd || !(m = atRe.exec(v.slice(-40)))) return null;
    // 代码里的 @ 不是在叫人
    if ((v.match(/^ {0,3}```/gm) || []).length % 2 || (v.slice(v.lastIndexOf("\n") + 1).match(/`/g) || []).length % 2) return null;
    return { q: m[1], from: end - m[1].length - 1 };
  }

  // 输入框里第 i 个字在屏幕上的位置：输入框自己不说，照着它的样子排一份看不见的来量。
  function charRect(ta, i) {
    var cs = getComputedStyle(ta), d = document.createElement("div"), one = document.createElement("span"), line = ta.tagName === "INPUT";
    ["direction", "boxSizing", "borderTopWidth", "borderRightWidth", "borderBottomWidth", "borderLeftWidth", "borderStyle", "paddingTop", "paddingRight", "paddingBottom", "paddingLeft",
      "fontStyle", "fontVariant", "fontWeight", "fontStretch", "fontSize", "lineHeight", "fontFamily", "textAlign", "textIndent", "letterSpacing", "wordSpacing", "tabSize"].forEach(function (k) { d.style[k] = cs[k]; });
    d.style.cssText += ";position:absolute;top:0;left:0;visibility:hidden;overflow-wrap:break-word;white-space:" + (line ? "pre" : "pre-wrap");
    if (!line) d.style.width = ta.clientWidth + parseFloat(cs.borderLeftWidth) + parseFloat(cs.borderRightWidth) + "px"; // 滚动条不算
    d.textContent = ta.value.slice(0, i);
    one.textContent = ta.value.charAt(i) || ".";
    d.appendChild(one);
    document.body.appendChild(d);
    var a = d.getBoundingClientRect(), b = one.getBoundingClientRect(), t = ta.getBoundingClientRect(), z = pageZoom();
    d.remove();
    var x = t.left + b.left - a.left - ta.scrollLeft * z, y = t.top + b.top - a.top - ta.scrollTop * z;
    if (line) return { left: x, top: t.top, bottom: t.bottom }; // 一行的贴着框，不贴着字
    return { left: x, top: y, bottom: y + b.height };
  }

  function atOpen() { return !!at.box && !at.box.hidden; }
  function atItems() { return at.box ? Array.from(at.box.querySelectorAll(".at-one:not([hidden])")) : []; }

  function atClose() {
    clearTimeout(at.timer);
    at.seq++;
    if (at.box) at.box.hidden = true;
    if (at.ta) [at.ta, at.ta._ve && at.ta._ve.el].forEach(function (e) { if (e) ["aria-controls", "aria-activedescendant", "aria-autocomplete"].forEach(function (a) { e.removeAttribute(a); }); });
    at.ta = null;
    at.from = -1;
  }

  function atPoint(li) {
    atItems().forEach(function (x) { x.setAttribute("aria-selected", x === li ? "true" : "false"); });
    var ve = veOf(at.ta), e = ve ? ve.el : at.ta;
    e.setAttribute("aria-autocomplete", "list");
    e.setAttribute("aria-controls", "at-list");
    e.setAttribute("aria-activedescendant", li.id);
  }

  // 小框放在 @ 的下面；下面露不全（手机的键盘挡着）、上面更宽敞时放上面。
  function atPlace(now) {
    var r = now.rect || charRect(at.ta, now.from), b = at.box, z = pageZoom(), vv = window.visualViewport;
    var top = vv ? vv.offsetTop : 0, bottom = vv ? vv.offsetTop + vv.height : window.innerHeight, w = document.documentElement.clientWidth;
    b.style.left = b.style.top = "0px";
    var o = b.getBoundingClientRect(), up = bottom - r.bottom < o.height + 14 && r.top - top > bottom - r.bottom;
    var x = Math.max(8, Math.min(r.left - 12, w - 8 - o.width)), y = up ? r.top - o.height - 6 : r.bottom + 6;
    b.style.left = Math.round((x - o.left) / z) + "px";
    b.style.top = Math.round((y - o.top) / z) + "px";
  }

  function atShow(html) {
    var now = at.ta && atNow(at.ta);
    if (!now || now.from !== at.from || !html.trim()) { if (at.box) at.box.hidden = true; return; }
    if (!at.box) {
      at.box = document.createElement("div");
      at.box.className = "at-pop";
      at.say = document.createElement("p");
      at.say.className = "sr-only";
      at.say.setAttribute("role", "status");
      document.body.append(at.box, at.say);
      // 点名单时光标留在输入框里，手机上键盘也不收起来
      at.box.addEventListener("mousedown", function (e) { e.preventDefault(); });
      at.box.addEventListener("mousemove", function (e) { var li = e.target.closest(".at-one"); if (li && li.getAttribute("aria-selected") !== "true") atPoint(li); });
      at.box.addEventListener("click", function (e) { var li = e.target.closest(".at-one"); if (li) atPick(li); });
    }
    at.box.innerHTML = html;
    var say = at.box.querySelector("[data-say]");
    if (!say) { at.box.innerHTML = ""; at.box.hidden = true; return; } // 不是名单：前面的网关插了别的页面
    at.box.hidden = false;
    atPoint(atItems()[0]);
    atPlace(now);
    say = say.getAttribute("data-say");
    if (at.say.textContent !== say) at.say.textContent = say;
  }

  // 打了字：先在列着的人里去掉对不上的（新的名单还没回来，这时按回车不能用错人），再去问。
  function atLook(ta) {
    var now = atNow(ta);
    if (!now || now.from === at.off && at.offTa === ta) { if (!now) at.off = -1; atClose(); return; }
    at.off = -1;
    if (at.ta !== ta || at.from !== now.from) atClose();
    at.ta = ta;
    at.from = now.from;
    at.q = now.q;
    var key = now.q.toLowerCase(), where = ta.getAttribute("data-at") + "&p=" + (ta.getAttribute("data-at-post") || 0) + "&q=";
    if (atOpen()) {
      atItems().forEach(function (li) { li.hidden = li.getAttribute("data-name").toLowerCase().indexOf(key) < 0; });
      var left = atItems(), on = left.filter(function (li) { return li.getAttribute("aria-selected") === "true"; })[0];
      if (left.length) { atPoint(on || left[0]); atPlace(now); } else at.box.hidden = true;
    }
    clearTimeout(at.timer);
    var seq = ++at.seq;
    if (Date.now() - at.since > 60000) { at.got = {}; at.since = Date.now(); } // 问过的记一分钟：刚来回帖的人也要能列出来
    if (at.got[where + key] !== undefined) { atShow(at.got[where + key]); return; }
    for (var i = 1; i < key.length; i++) if (at.got[where + key.slice(0, i)] === "") { atShow(""); return; } // 前几个字就没有人，再多打也没有
    at.timer = setTimeout(function () {
      fetch(site("/mentions?t=" + where + encodeURIComponent(key)), { credentials: "same-origin", headers: { "X-Requested-With": "fetch" } }).then(function (r) {
        return r.status === 200 && !r.redirected ? r.text() : null;
      }).then(function (html) {
        if (html !== null) at.got[where + key] = html.trim();
        if (seq === at.seq) atShow(html || "");
      }).catch(function () { /* 断网了：不提示，照样能自己打 */ });
    }, key ? 120 : 0);
  }

  function atPick(li) {
    var ta = at.ta, now = ta && atNow(ta), name = "@" + li.getAttribute("data-name");
    if (!now) { atClose(); return; }
    at.busy = true;
    var ve = veOf(ta);
    if (ve) ve.complete(now.q.length + 1, name);
    else {
      var end = now.from + now.q.length + 1, gap = ta.value.charAt(end) === " "; // 后面本来就空着的，不再多空一格
      replaceRange(ta, now.from, end, name + (gap ? "" : " "), now.from + name.length + 1, now.from + name.length + 1);
    }
    at.busy = false;
    atClose();
  }

  document.addEventListener("input", function (e) {
    var ta = !at.busy && atBox(e.target);
    if (!ta) return;
    // 电脑上用输入法拼字时，候选字就排在光标下面，先让开；手机的键盘打英文也算在拼字，照常提示。
    if (e.isComposing && finePointer) { if (at.box) at.box.hidden = true; return; }
    atLook(ta);
  });
  document.addEventListener("compositionend", function (e) {
    var ta = atBox(e.target);
    if (ta) setTimeout(function () { if (e.target.isConnected && document.activeElement === e.target) atLook(ta); }, 10); // 等编辑框自己收拾完
  });
  // 在捕获阶段：比编辑框的回车、评论框的发送先拿到。
  document.addEventListener("keydown", function (e) {
    if (!atOpen() || e.isComposing || e.keyCode === 229 || atBox(e.target) !== at.ta) return;
    var items = atItems(), i = items.findIndex(function (li) { return li.getAttribute("aria-selected") === "true"; });
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") atPoint(items[(i + (e.key === "ArrowDown" ? 1 : items.length - 1)) % items.length]);
    else if ((e.key === "Enter" || e.key === "Tab") && !e.shiftKey && items[i]) atPick(items[i]);
    else if (e.key === "Escape") { at.off = at.from; at.offTa = at.ta; atClose(); } // 这一个 @ 不再提示
    else return;
    e.preventDefault();
    e.stopPropagation();
  }, true);
  // 光标挪到别处去了、不在写了，就收起来。
  function atLeft() {
    if (!at.ta) return;
    var now = at.ta.isConnected && atNow(at.ta);
    if (!now || now.from !== at.from || now.q !== at.q) atClose();
  }
  document.addEventListener("keyup", function (e) { if (/^(Arrow(Left|Right)|Home|End|Page)/.test(e.key)) atLeft(); });
  document.addEventListener("click", function (e) { if (at.ta && !(at.box && at.box.contains(e.target))) setTimeout(atLeft, 0); });
  document.addEventListener("focusout", function (e) { if (at.ta && atBox(e.target) === at.ta) atClose(); });
  document.addEventListener("htmx:afterSwap", atLeft);
  ["scroll", "resize"].forEach(function (k) {
    var move = function (e) {
      if (!atOpen() || e.target.nodeType === 1 && at.box.contains(e.target)) return;
      var now = atNow(at.ta);
      if (now) atPlace(now);
    };
    window.addEventListener(k, move, { capture: true, passive: true });
    if (window.visualViewport) window.visualViewport.addEventListener(k, function () { move({ target: window }); });
  });

  function emoTab(picker, id) {
    if (!picker) return;
    picker.querySelectorAll("[data-emo-tab]").forEach(function (b) {
      var on = b.getAttribute("data-emo-tab") === id;
      b.classList.toggle("on", on);
      b.setAttribute("aria-selected", on ? "true" : "false");
    });
    picker.querySelectorAll("[data-emo-pane]").forEach(function (p) { p.hidden = p.getAttribute("data-emo-pane") !== id; });
  }

  // "最近用过"只记在这台设备上（localStorage），存的是代码。
  function recentCodes() {
    try {
      var a = JSON.parse(localStorage.getItem(recentKey) || "[]");
      return Array.isArray(a) ? a.filter(function (c) { return typeof c === "string"; }) : [];
    } catch (err) { return []; }
  }

  function rememberEmoji(code) {
    var a = recentCodes().filter(function (c) { return c !== code; });
    a.unshift(code);
    try { localStorage.setItem(recentKey, JSON.stringify(a.slice(0, recentMax))); } catch (err) { /* 存不了就不记 */ }
  }

  // 把最近用过的表情从面板里各页复制一份过来：已经删掉、停用的表情面板里没有，自然就不显示了。
  function fillRecent(picker) {
    var pane = picker.querySelector('[data-emo-pane="recent"]'), tab = picker.querySelector('[data-emo-tab="recent"]');
    if (!pane || !tab) return;
    var grid = pane.querySelector(".emo-grid"), all = {};
    picker.querySelectorAll('[data-emo-pane]:not([data-emo-pane="recent"]) [data-emoji]').forEach(function (b) {
      var c = b.getAttribute("data-emoji");
      if (!all[c]) all[c] = b;
    });
    grid.textContent = "";
    recentCodes().forEach(function (c) { if (all[c]) grid.appendChild(all[c].cloneNode(true)); });
    tab.hidden = !grid.children.length;
    if (grid.children.length) emoTab(picker, "recent");
    var menu = picker.closest("[data-emoji-menu]");
    if (menu) revealPop(menu);
  }

  // 面板在输入框下面弹出，打开时（和取回来变高以后）把它滚进屏幕里。
  function revealPop(menu) {
    var pop = menu.querySelector(".emo-pop");
    if (pop && menu.open) pop.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }
  document.addEventListener("toggle", function (e) {
    if (e.target.matches && e.target.matches("[data-emoji-menu]") && e.target.open) revealPop(e.target);
  }, true);

  // 点开的小框（删除、举报、打赏、加表情……）贴着按钮的一边，按钮在哪不一定：窄屏上会有一截在屏幕外面，挪回来。
  document.addEventListener("toggle", function (e) {
    var d = e.target, pop = d.open && d.matches && d.matches(".act-menu, .rx-add") && d.querySelector(":scope > .act-pop, :scope > .rx-menu");
    if (!pop) return;
    pop.style.translate = "";
    var r = pop.getBoundingClientRect(), w = document.documentElement.clientWidth, gap = 8;
    var x = r.right > w - gap ? w - gap - r.right : 0;
    if (r.left + x < gap) x = gap - r.left;
    if (x) pop.style.translate = Math.round(x / pageZoom()) + "px";
  }, true);

  // "提醒我"、删账号的框往下弹（"自己选时间"展开还会长一截）：底下露不出来时跟着滚一点。
  document.addEventListener("toggle", function (e) {
    var menu = e.target.open && e.target.closest && e.target.closest(".remind-menu[open], .um-del[open]");
    if (menu) menu.querySelector(".remind-pop, .um-pop").scrollIntoView({ block: "nearest", behavior: "smooth" });
  }, true);

  showUploadButtons();
  showDiceMenus();
  document.addEventListener("htmx:load", function (e) { showUploadButtons(e.detail.elt); showDiceMenus(e.detail.elt); labelVideos(e.detail.elt); coverSpoilers(e.detail.elt); });

  // 视频封面的读屏文字（"播放视频（会连接到 bilibili.com）"）。存进数据库的正文里没有要翻译的字，这里按界面语言补上。
  function labelVideos(root) {
    var tpl = document.body.getAttribute("data-video-label");
    if (!tpl) return;
    (root || document).querySelectorAll("a.video-cover:not([aria-label])").forEach(function (a) {
      var host = a.querySelector(".video-host");
      a.setAttribute("aria-label", tpl.replace("{host}", host ? host.textContent : ""));
    });
  }
  labelVideos();

  // 盖住的一句话：读屏念"剧透，点开显示"，不念里面的字；点一下，或者聚焦以后按回车、空格才露出来。
  function coverSpoilers(root) {
    var label = document.body.getAttribute("data-spoiler-label") || "";
    var each = function (s) {
      if (s.classList.contains("open")) return;
      s.setAttribute("role", "button");
      s.setAttribute("aria-label", label);
      s.title = label;
    };
    if (root && root.matches && root.matches(".spoiler")) each(root);
    (root || document).querySelectorAll(".spoiler").forEach(each);
  }
  function openSpoiler(e) {
    var s = e.target.closest && e.target.closest('.spoiler[role="button"]');
    if (!s) return;
    e.preventDefault(); // 剧透外面套着链接时，第一下只是揭开
    s.classList.add("open");
    s.removeAttribute("role");
    s.removeAttribute("aria-label");
    s.removeAttribute("title");
    s.setAttribute("tabindex", "-1"); // 焦点留在这里，再按 Tab 从这里往后走
  }
  coverSpoilers();
  document.addEventListener("click", openSpoiler);
  document.addEventListener("keydown", function (e) {
    if (e.key === "Enter" || e.key === " ") openSpoiler(e);
  });
  document.addEventListener("focusin", function (e) {
    if (e.target.tagName === "TEXTAREA") e.target.setAttribute("data-touched", "");
  });

  // ---- 编辑框上面的一行：加粗、引用这些按钮，和"预览" ----

  // 换掉输入框里 [start, end) 这一段，再选中 [from, to)。用 insertText 命令改，Ctrl+Z 还能退回去；浏览器不支持时直接改。
  function replaceRange(ta, start, end, text, from, to) {
    var v = ta.value, want = v.slice(0, start) + text + v.slice(end);
    ta.focus({ preventScroll: true });
    ta.setSelectionRange(start, end);
    try { document.execCommand(text ? "insertText" : "delete", false, text); } catch (err) { /* 下面直接改 */ }
    if (ta.value !== want) ta.value = want;
    ta.setSelectionRange(from, to);
    ta.setAttribute("data-touched", "");
    grow(ta);
    draftSoon(ta.form);
  }

  // 现在选中的是哪一段；输入框还没点过时算在最后。
  function selection(ta) {
    var n = ta.value.length;
    return ta.hasAttribute("data-touched") ? [ta.selectionStart, ta.selectionEnd] : [n, n];
  }

  // 位置 i 往前（dir 为 -1）或者往后连着几个 c。
  function runOf(v, i, dir, c) {
    var n = 0;
    while (v.charAt(dir < 0 ? i - 1 - n : i + n) === c) n++;
    return n;
  }
  // 两边各有 run 个星号时，n 个的那种（1 斜体、2 粗体）算不算已经加上了：三个是又粗又斜。
  function markOn(run, n) { return n === 1 ? run % 2 === 1 : run >= n; }

  // 加粗、斜体、删除线：选中的字两边加上记号，已经有了就去掉。选中好几行时一行一行地加（记号不能跨过空行）。
  function toggleMark(ta, mark, ph) {
    var v = ta.value, sel = selection(ta), s = sel[0], e = sel[1], c = mark.charAt(0), n = mark.length;
    while (s < e && /\s/.test(v.charAt(s))) s++;
    while (e > s && /\s/.test(v.charAt(e - 1))) e--;
    var t = v.slice(s, e);
    if (t.indexOf("\n") >= 0) {
      // 行首的引用、列表记号留在外面。
      var ls = t.split("\n").map(function (l) { return l.match(/^(\s*(?:>\s?|[-*+]\s+|\d{1,9}[.)]\s+)*)(.*?)(\s*)$/); });
      var has = function (x) { return x.length > 2 * n && markOn(Math.min(runOf(x, 0, 1, c), runOf(x, x.length, -1, c)), n); };
      var off = ls.every(function (m) { return !m[2] || has(m[2]); });
      var out = ls.map(function (m) {
        var x = m[2];
        if (x && off) x = x.slice(n, -n); else if (x && !has(x)) x = mark + x + mark;
        return m[1] + x + m[3];
      }).join("\n");
      replaceRange(ta, s, e, out, s, s + out.length);
      return;
    }
    if (markOn(Math.min(runOf(v, s, -1, c), runOf(v, e, 1, c)), n)) {
      replaceRange(ta, s - n, e + n, t, s - n, e - n);
    } else if (t.length > 2 * n && markOn(Math.min(runOf(t, 0, 1, c), runOf(t, t.length, -1, c)), n)) {
      replaceRange(ta, s, e, t.slice(n, -n), s, e - 2 * n);
    } else {
      t = t || ph;
      replaceRange(ta, s, e, mark + t + mark, s + n, s + n + t.length);
    }
  }

  // 引用、列表：选中的那几行（没选中时是光标所在的行）前面加上记号，都有了就去掉。
  function toggleLines(ta, mark, has) {
    var v = ta.value, sel = selection(ta), s = sel[0], e = sel[1];
    if (e > s && v.charAt(e - 1) === "\n") e--;
    var from = v.lastIndexOf("\n", s - 1) + 1, to = v.indexOf("\n", e);
    if (s === 0) from = 0;
    if (to < 0) to = v.length;
    var ls = v.slice(from, to).split("\n"), quote = mark === "> ";
    var full = ls.filter(function (l) { return l.trim(); });
    var off = full.length > 0 && full.every(function (l) { return has.test(l); });
    var out = ls.map(function (l) {
      if (off) return l.replace(has, "");
      if (!l.trim() && ls.length > 1) return quote ? ">" : l;
      return has.test(l) ? l : mark + l;
    }).join("\n");
    // 后面紧跟着的一行会被当成引用、列表的一部分，空一行隔开。
    var tail = !off && to < v.length && v.charAt(to + 1) !== "\n" && to + 1 < v.length && !has.test(v.slice(to + 1)) ? "\n" : "";
    replaceRange(ta, from, to, out + tail, sel[0] === sel[1] ? from + out.length : from, from + out.length);
  }

  function insertLink(ta, ph) {
    var v = ta.value, sel = selection(ta), s = sel[0], t = v.slice(s, sel[1]).replace(/\s*\n\s*/g, " ").trim();
    if (/^https?:\/\/\S+$/i.test(t)) { // 选中的是网址：补上文字
      replaceRange(ta, s, sel[1], "[" + ph + "](" + t + ")", s + 1, s + 1 + ph.length);
      return;
    }
    t = t || ph;
    var url = "https://";
    replaceRange(ta, s, sel[1], "[" + t + "](" + url + ")", s + t.length + 3, s + t.length + 3 + url.length);
  }

  // 代码：一行里的一段用反引号，好几行的放进代码块。里面本来就有反引号时，外面的多写几个。
  function toggleCode(ta, ph) {
    var v = ta.value, sel = selection(ta), s = sel[0], e = sel[1], t = v.slice(s, e);
    var most = (t.match(/`+/g) || []).reduce(function (n, x) { return Math.max(n, x.length); }, 0);
    var ticks = function (n) { return new Array(n + 1).join("`"); };
    if (t.indexOf("\n") >= 0) {
      var f = ticks(Math.max(3, most + 1));
      t = t.replace(/^\n+|\n+$/g, "");
      var head = (s > 0 && v.charAt(s - 1) !== "\n" ? "\n" : "") + f + "\n", tail = "\n" + f + (e < v.length && v.charAt(e) !== "\n" ? "\n" : "");
      replaceRange(ta, s, e, head + t + tail, s + head.length, s + head.length + t.length);
      return;
    }
    if (runOf(v, s, -1, "`") === 1 && runOf(v, e, 1, "`") === 1) {
      replaceRange(ta, s - 1, e + 1, t, s - 1, e - 1);
      return;
    }
    t = t || ph;
    var m = ticks(most + 1), pad = most ? " " : "";
    replaceRange(ta, s, e, m + pad + t + pad + m, s + m.length + pad.length, s + m.length + pad.length + t.length);
  }

  // 颜色、大小、特效、下划线：选中的字写成 [文字]{red big}（markdown/fx.go）。已经是这种写法了就只换同一类的那个名字，
  // 再点一次同一个就去掉。val 为空是"去掉这一类"。
  var fxKinds = [
    ["red", "orange", "yellow", "green", "cyan", "blue", "purple", "pink", "gray"], ["small", "big", "huge"],
    ["mark", "mark-green", "mark-blue", "mark-pink", "rainbow", "glow", "shake"], ["u"]
  ];
  function toggleFX(ta, kind, val, ph) {
    var v = ta.value, sel = selection(ta), s = sel[0], e = sel[1];
    while (s < e && /\s/.test(v.charAt(s))) s++;
    while (e > s && /\s/.test(v.charAt(e - 1))) e--;
    var group = fxKinds[kind], other = function (w) { return w && group.indexOf(w) < 0; };
    var after = v.slice(e).match(/^\]\{([^{}\n]*)\}/);
    if (after && v.charAt(s - 1) === "[") { // 选中的正好是方括号里的字
      var had = after[1].split(/\s+/), names = had.filter(other);
      if (val && had.indexOf(val) < 0) names.push(val);
      var t = v.slice(s, e), to = e + after[0].length;
      if (names.length) replaceRange(ta, s - 1, to, "[" + t + "]{" + names.join(" ") + "}", s, e);
      else replaceRange(ta, s - 1, to, t, s - 1, e - 1);
      return;
    }
    if (!val) return;
    var text = v.slice(s, e) || ph;
    // 只认一行里的：选中好几行时一行一行地加，行首的引用、列表、标题记号留在外面。
    var out = text.split("\n").map(function (l) {
      return l.replace(/^(\s*(?:>\s?|[-*+]\s+|\d{1,9}[.)]\s+|#{1,6}\s+)*)(.*?)(\s*)$/, function (_, a, b, c) { return b ? a + "[" + b + "]{" + val + "}" + c : a + c; });
    }).join("\n");
    var line = text.indexOf("\n") < 0;
    replaceRange(ta, s, e, out, line ? s + 1 : s, line ? s + 1 + text.length : s + out.length);
  }

  // 标题：光标所在的行（选中的每一行）前面写上 ##，已经是了就去掉。
  function toggleHead(ta, n) {
    var v = ta.value, sel = selection(ta), from = v.lastIndexOf("\n", sel[0] - 1) + 1, to = v.indexOf("\n", sel[1]);
    if (sel[0] === 0) from = 0;
    if (to < 0) to = v.length;
    var mark = n ? new Array(n + 1).join("#") + " " : "", ls = v.slice(from, to).split("\n");
    var off = ls.every(function (l) { return !l.trim() || mark && l.indexOf(mark) === 0; });
    var out = ls.map(function (l) { l = l.replace(/^#{1,6}\s+/, ""); return !off && (l.trim() || ls.length === 1) ? mark + l : l; }).join("\n");
    if (off && ls.length === 1 && !ls[0].trim()) out = mark;
    replaceRange(ta, from, to, out, from + out.length, from + out.length);
  }

  // 居中：选中的几行放进 :::center。
  function wrapCenter(ta, ph) {
    var v = ta.value, sel = selection(ta), from = v.lastIndexOf("\n", sel[0] - 1) + 1, to = v.indexOf("\n", sel[1]);
    if (sel[0] === 0) from = 0;
    if (to < 0) to = v.length;
    var had = v.slice(0, from).match(/(?:^|\n)(:{3,}(?:center|居中|置中)\n)$/i), end = v.slice(to).match(/^\n:{3,}(?=\n|$)/);
    if (had && end) { // 已经居中了：去掉
      replaceRange(ta, from - had[1].length, to + end[0].length, v.slice(from, to), from - had[1].length, to - had[1].length);
      return;
    }
    var t = v.slice(from, to) || ph, f = (t.match(/^ {0,3}:{3,}/gm) || []).reduce(function (n, x) { return Math.max(n, x.trim().length + 1); }, 3);
    f = new Array(f + 1).join(":");
    var head = f + "center\n";
    replaceRange(ta, from, to, head + t + "\n" + f, from + head.length, from + head.length + t.length);
  }

  function editorDo(ta, key, ph, val) {
    ph = ph || "";
    if (key === "undo" || key === "redo") { ta.focus({ preventScroll: true }); document.execCommand(key); }
    else if (key === "color") toggleFX(ta, 0, val, ph);
    else if (key === "size") toggleFX(ta, 1, val, ph);
    else if (key === "fx") toggleFX(ta, 2, val, ph);
    else if (key === "underline") toggleFX(ta, 3, "u", ph);
    else if (key === "head") toggleHead(ta, +val);
    else if (key === "center") wrapCenter(ta, ph);
    else if (key === "olist") toggleLines(ta, "1. ", /^\s*\d{1,9}[.)] +/);
    if (key === "bold") toggleMark(ta, "**", ph);
    else if (key === "italic") toggleMark(ta, "*", ph);
    else if (key === "strike") toggleMark(ta, "~~", ph);
    else if (key === "quote") toggleLines(ta, "> ", /^ {0,3}>(?: |$)?/);
    else if (key === "list") toggleLines(ta, "- ", /^\s*[-*+] +/);
    else if (key === "link") insertLink(ta, ph);
    else if (key === "code") toggleCode(ta, ph);
  }

  var editorOf = function (ta) { return ta && ta.id ? document.querySelector('[data-editor="#' + ta.id + '"]') : null; };

  function showEditors(root) {
    (root || document).querySelectorAll("[data-editor]").forEach(function (b) { b.hidden = false; });
  }
  showEditors();
  document.addEventListener("htmx:load", function (e) { showEditors(e.detail.elt); });

  // 三个标签：visual（"写"，普通模式，editor.js）、write（Markdown，就是原来的输入框）、preview（预览）。
  // 预览由服务器渲染，和发出去以后一个样；没改过的不重新取。bar._tab 是现在的，bar._back 是预览之前的。
  // 从 Markdown 进普通模式要先问服务器，等的时候还在输入框里；里面有表格这些改不了的，就留在 Markdown，说一声为什么。
  var tabKey = base + "editor-tab";
  function editorPref() {
    try { return localStorage.getItem(tabKey) || "visual"; } catch (err) { return "visual"; }
  }
  function editorWhy(bar, why) {
    var n = bar.querySelector("[data-ed-why]");
    if (!n) return;
    n.textContent = (why && n.getAttribute("data-" + why)) || "";
    n.hidden = !n.textContent;
  }
  function editorTab(bar, to, done) {
    var ta = $(bar.getAttribute("data-editor")), pane = bar.parentNode.querySelector("[data-ed-preview]"), cur = bar._tab || "write";
    if (!ta || !pane || to === cur) return;
    var ve = ta._ve;
    editorWhy(bar, "");
    var show = function () {
      if (cur !== "preview") bar._back = cur;
      bar._tab = to;
      bar.querySelectorAll("[data-ed-tab]").forEach(function (b) {
        var on = b.getAttribute("data-ed-tab") === to;
        b.classList.toggle("on", on);
        b.setAttribute("aria-pressed", on ? "true" : "false");
      });
      bar.classList.toggle("previewing", to === "preview");
      bar.classList.toggle("is-visual", to === "visual");
      pane.hidden = to !== "preview";
      if (done) done();
    };
    if (to === "preview") {
      var link = bar.querySelector("[data-ed-link]"), high = bar.offsetHeight;
      if (veOf(ta)) ve.sync();
      if (link) link.hidden = true;
      var box = veOf(ta) ? ve.el : ta, h = box.offsetHeight;
      box.hidden = true;
      show();
      pane.style.minHeight = h + high - bar.offsetHeight + "px"; // 页面不跟着跳
      editorPreview(bar, ta, pane);
      return;
    }
    if (to === "write") {
      if (veOf(ta)) ve.leave();
      ta.hidden = false;
      show();
      grow(ta);
      return;
    }
    if (!ve) return;
    if (ve.on) { ve.el.hidden = false; show(); return; }
    if (cur === "preview") editorTab(bar, "write");
    if (bar._entering) return;
    bar._entering = true;
    cur = "write";
    ta.classList.add("ed-wait");
    ve.enter(function (ok, why) {
      bar._entering = false;
      ta.classList.remove("ed-wait");
      if (ok) show(); else editorWhy(bar, why);
    });
  }

  function editorPreview(bar, ta, pane) {
    var say = function (text) {
      pane.textContent = "";
      var p = document.createElement("p");
      p.className = "ed-note";
      p.textContent = text;
      pane.appendChild(p);
      pane._src = null;
    };
    var src = ta.value, seq = pane._seq = (pane._seq || 0) + 1;
    if (!src.trim()) { say(pane.getAttribute("data-empty")); return; }
    if (pane._src === src) return;
    say(pane.getAttribute("data-loading"));
    var fd = new URLSearchParams(); // 服务器只收普通表单的格式
    fd.append("body", src);
    if (bar.hasAttribute("data-post")) fd.append("post", bar.getAttribute("data-post"));
    fetch(site("/preview"), { method: "POST", body: fd, credentials: "same-origin" })
      .then(function (r) {
        return r.text().then(function (t) {
          if (pane._seq !== seq) return;
          // 登录过期时会跳到登录页，那不是预览
          if (r.ok && !r.redirected) {
            pane.innerHTML = t;
            pane._src = src;
            labelVideos(pane);
            coverSpoilers(pane);
          } else {
            say(r.status === 422 || r.status === 429 ? t : pane.getAttribute("data-failed"));
          }
        });
      })
      .catch(function () { if (pane._seq === seq) say(pane.getAttribute("data-failed")); });
  }

  // 要往输入框里放东西、要它有焦点时，先从预览切回来。
  function writeMode(ta) {
    var bar = ta && editorOf(ta);
    if (bar && bar._tab === "preview") editorTab(bar, bar._back);
  }

  // 点按钮时输入框不丢焦点，选中的字还在（手机上键盘也不会收起来）。
  document.addEventListener("mousedown", function (e) {
    if (e.target.closest && e.target.closest("[data-ed], .ed-menu > summary")) e.preventDefault();
  });
  document.addEventListener("click", function (e) {
    var tab = e.target.closest && e.target.closest("[data-ed-tab]"), tool = e.target.closest && e.target.closest("[data-ed]");
    if (!tab && !tool) return;
    var bar = e.target.closest("[data-editor]"), ta = $(bar.getAttribute("data-editor"));
    if (!ta) return;
    if (tab) {
      var to = tab.getAttribute("data-ed-tab");
      editorTab(bar, to, function () { if (to !== "preview") focusBox(ta); });
      if (to !== "preview") try { localStorage.setItem(tabKey, to); } catch (err) { /* 存不了就下次还是默认的 */ }
      return;
    }
    writeMode(ta);
    var key = tool.getAttribute("data-ed"), val = tool.getAttribute("data-v"), ph = tool.getAttribute("data-ph"), menu = tool.closest("details");
    if (menu) menu.open = false;
    if (veOf(ta)) ta._ve.cmd(key, val, ph); else editorDo(ta, key, ph, val);
  });
  // 下面那一排（表情、图片、剧透、骰子）和楼层上的"回复""引用"也要往输入框里放东西。
  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("[data-upload], [data-dice-insert], [data-spoiler-insert], [data-emoji-target], [data-reply-floor], [data-draft-discard], [data-draft-swap]");
    if (!b) return;
    var form = b.closest("form") || $("#reply form");
    writeMode(form && form.querySelector("textarea"));
  }, true);
  // 空着就点发表：浏览器要指着输入框说"请填写"，藏着的输入框指不了。
  document.addEventListener("invalid", function (e) {
    var ta = e.target, bar = ta.tagName === "TEXTAREA" && editorOf(ta);
    writeMode(ta);
    if (!bar || !veOf(ta)) return;
    e.preventDefault(); // 普通模式里输入框一直藏着，自己说
    if (ta.form.querySelector("input:invalid, select:invalid, textarea:invalid") !== ta) return; // 前面还有没填的，先说那个
    editorWhy(bar, "need");
    focusBox(ta);
  }, true);
  // 标题里按回车：接着写正文，不是把帖子发出去（正文还在，回车一按就发了）。选字时的回车归输入法。
  document.addEventListener("keydown", function (e) {
    var t = e.target, ta = t.name === "title" && t.form && t.form.querySelector('textarea[name="body"]');
    if (!ta || e.key !== "Enter" || e.isComposing || e.keyCode === 229 || e.ctrlKey || e.metaKey) return;
    e.preventDefault();
    writeMode(ta);
    focusBox(ta);
  });
  // Ctrl/⌘ + B、I、K。
  document.addEventListener("keydown", function (e) {
    if (!(e.ctrlKey || e.metaKey) || e.shiftKey || e.altKey || e.isComposing || e.target.tagName !== "TEXTAREA") return;
    var key = { b: "bold", i: "italic", k: "link" }[(e.key || "").toLowerCase()], bar = key && editorOf(e.target);
    if (!bar || bar.hidden) return;
    e.preventDefault();
    var tool = bar.querySelector('[data-ed="' + key + '"]');
    editorDo(e.target, key, tool && tool.getAttribute("data-ph"));
  });

  // ---- 拆帖时勾楼层：按住 Shift 点，中间的一起勾上或者取消 ----
  (function () {
    var list = $("[data-pick-range]"), last = null;
    if (!list) return;
    list.addEventListener("click", function (e) {
      var box = e.target;
      if (box.type !== "checkbox") return;
      var all = Array.prototype.slice.call(list.querySelectorAll("input[type=checkbox]"));
      if (e.shiftKey && last && last !== box) {
        var a = all.indexOf(last), b = all.indexOf(box);
        all.slice(Math.min(a, b), Math.max(a, b) + 1).forEach(function (x) { x.checked = box.checked; });
      }
      last = box;
    });
  })();

  // ---- 横着滑的一排标签（版块、排序）：选中的那个先滑出来；哪一头还有没露出来的，那一头淡出去 ----
  document.querySelectorAll(".m-filter, .n-boards, .tide-tabs, .board-strip, .seg-sort, .tag-bar, .mod-tabs, .mg-tabs, .um-tabs, .stats-spans, .site-nav .wrap").forEach(function (row) {
    function mark() {
      var rest = row.scrollWidth - row.clientWidth, x = Math.abs(row.scrollLeft);
      row.classList.toggle("more-l", rest > 1 && x > 1);
      row.classList.toggle("more-r", rest > 1 && x < rest - 1);
    }
    var on = row.querySelector(".on");
    if (on && row.scrollWidth > row.clientWidth) {
      var a = on.getBoundingClientRect(), b = row.getBoundingClientRect();
      if (a.left < b.left || a.right > b.right) row.scrollLeft += (a.left - b.left - (b.width - a.width) / 2) / pageZoom();
    }
    mark();
    row.addEventListener("scroll", mark, { passive: true });
    window.addEventListener("resize", mark);
  });

  // ---- 外链图片点了才加载 ----
  // 私信、匿名主题和待审核里的外链图片是一张卡片（views/media.go）。点一张，这一段里的都加载：
  // 是同一个人放的，加载一张他就知道你的 IP 了。按着 Ctrl 这些键点，还是在新标签页打开原图。
  document.addEventListener("click", function (e) {
    var a = e.target.closest && e.target.closest("a, .img-held");
    var held = a && (a.closest(".img-held") || a.querySelector(".img-held"));
    if (!held || e.defaultPrevented || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    (held.closest(".post-body") || held.parentNode).querySelectorAll(".img-held").forEach(function (h) {
      var img = document.createElement("img");
      img.alt = h.getAttribute("data-held-alt");
      img.referrerPolicy = "no-referrer";
      img.src = h.getAttribute("data-held-src");
      h.replaceWith(img);
    });
  });

  // ---- 图片审查盖住的图 ----
  // 发帖的人自己和版主能点开（views/veil.go、举报队列）：就地换成原图，再点就是看大图。按着 Ctrl 这些键点，在新标签页打开。
  document.addEventListener("click", function (e) {
    var a = e.target.closest && e.target.closest("a[data-veil]");
    if (!a || e.defaultPrevented || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    var img = document.createElement("img");
    img.alt = "";
    img.src = a.href;
    a.textContent = "";
    a.appendChild(img);
    a.removeAttribute("data-veil");
    a.removeAttribute("aria-label");
    a.classList.remove("veil");
    a.classList.add("is-open");
  });

  // ---- 点图片看大图 ----
  // 正文里的图片都包着一层指向原图的链接（a.img-link）。点开以后放在 <dialog> 里看，左右键翻这一页上别的图；
  // 滚轮、双指、双击放大，拖着看。按着 Ctrl、⌘、Shift 点，或者浏览器没有 <dialog>，还是在新标签页打开原图。
  //
  // 星图里点开的也是它（bigWall）：右边多一栏写谁发的、说了什么、去帖子；翻到头了接着取下一批，两头不绕回来；
  // 按后退是关掉，从帖子里退回来时还开着。src 是从哪翻：items() 是现在有的图，more() 是后面还有没有，load(cb) 接着取。
  var bigWall = null;
  (function () {
    var box = $("#lightbox");
    if (!box || !box.showModal) return;
    var glow = box.querySelector("[data-lb-glow]"), side = box.querySelector("[data-lb-side]"), about = box.querySelector("[data-lb-about]"), raw = box.querySelector("[data-lb-raw]");
    var wall = null, back = null, away = false, told = {}, tap = 0;
    var stage = box.querySelector("[data-lb-stage]"), count = box.querySelector("[data-lb-n]"), open = box.querySelector("[data-lb-open]");
    var prev = box.querySelector('[data-lb="prev"]'), next = box.querySelector('[data-lb="next"]');
    var list = [], at = 0, img = null, z = 1, x = 0, y = 0, moved = false, points = {}, start = null, lastTap = 0;

    // 能翻到的图：盖着的剧透、收着的折叠块和没显示的（预览、屏蔽的人）都不算，不然翻着翻着就看到了。
    var visible = function (a) { return a.getClientRects().length > 0 && !a.closest('.spoiler[role="button"]') && !!a.querySelector("img"); };

    function place() {
      // 放大以后能拖着看，但不让图片整个拖出屏幕；没放大时放在正中间。
      var mx = Math.max(0, (img.offsetWidth * z - stage.clientWidth) / 2), my = Math.max(0, (img.offsetHeight * z - stage.clientHeight) / 2);
      x = Math.max(-mx, Math.min(mx, x));
      y = Math.max(-my, Math.min(my, y));
      img.style.transform = "translate(" + x + "px, " + y + "px) scale(" + z + ")";
      box.classList.toggle("zoomed", z > 1);
    }
    // 放大到 to 倍，屏幕上 (cx, cy) 那一点不动。
    function zoom(to, cx, cy) {
      to = Math.max(1, Math.min(8, to));
      var r = stage.getBoundingClientRect(), dx = cx - r.left - r.width / 2, dy = cy - r.top - r.height / 2;
      x = dx - (dx - x) * to / z;
      y = dy - (dy - y) * to / z;
      z = to;
      place();
    }

    function failed(text) {
      var p = document.createElement("p");
      p.className = "lb-failed";
      p.textContent = text;
      stage.textContent = "";
      stage.appendChild(p);
    }
    function draw(src, alt) {
      z = 1; x = 0; y = 0; points = {}; start = null;
      box.classList.remove("zoomed");
      stage.textContent = "";
      var im = img = document.createElement("img");
      im.alt = alt;
      im.draggable = false;
      im.addEventListener("load", function () { im.classList.add("ready"); });
      im.addEventListener("error", function () { if (im === img) failed(box.getAttribute("data-failed")); });
      im.src = src;
      if (im.complete) im.classList.add("ready");
      stage.appendChild(im);
      open.href = raw.href = src;
    }
    function show(i) {
      if (wall) return showWall(i);
      at = (i + list.length) % list.length;
      var a = list[at];
      draw(a.href, a.querySelector("img").alt);
      // "3 / 8 · 5 楼"：翻到别的楼层的图时知道是谁发的。
      var post = a.closest(".post"), floor = post && post.querySelector(".floor");
      count.textContent = [list.length > 1 ? (at + 1) + " / " + list.length : "", floor ? floor.textContent : ""].filter(Boolean).join(" · ");
      prev.hidden = next.hidden = list.length < 2;
    }

    // ---- 星图的 ----
    function ends() {
      prev.hidden = at === 0 && !away;
      next.hidden = at === list.length - 1 && !wall.more();
      count.textContent = wall.total ? (at + 1) + " / " + wall.total : "";
    }
    // 接着取下一批，取到了叫 then。
    function more(then) {
      var w = wall;
      w.then = then || w.then;
      if (w.busy) return;
      w.busy = true;
      w.load(function () {
        w.busy = false;
        if (w !== wall) return;
        list = w.items();
        ends();
        var f = w.then;
        w.then = null;
        if (f) f();
      });
    }
    function showWall(i) {
      if (away && i < at) i = at; // 看了一眼这层楼没放进星图的，往回是原来那张
      if (i < 0 || i >= list.length) {
        if (img && img.isConnected) place();
        if (i > 0 && wall.more()) more(function () { if (i < list.length) showWall(i); });
        return;
      }
      at = i;
      away = false;
      var it = list[at];
      draw(it.src, it.title);
      glow.src = it.thumb;
      ends();
      tell(it, it.pic);
      if (history.state && history.state.pic) history.replaceState({ pic: wall.from || it.pic, open: history.state.open }, "");
      if (list.length - at < 5 && wall.more()) more();
      // 先把下一张取来，翻的时候不用等
      var n = list[at + 1];
      if (n && !(navigator.connection || {}).saveData) setTimeout(function () { if (wall && list[at] === it) { new Image().src = n.src; ask(n.post); } }, 300);
    }
    // 旁边那一栏按楼层取，取过的记着。
    function ask(post) {
      return told[post] || (told[post] = fetch(site("/p/" + post + "/pics"), { credentials: "same-origin" }).then(function (r) {
        if (r.status === 404) return null;
        if (!r.ok) throw new Error(r.status);
        return r.text();
      }).catch(function (err) { delete told[post]; throw err; }));
    }
    function tell(it, pic) {
      var mark = function () {
        about.querySelectorAll("[data-lb-pic]").forEach(function (b) {
          var on = b.getAttribute("data-lb-pic") === pic;
          b.classList.toggle("on", on);
          if (on) b.setAttribute("aria-current", "true"); else b.removeAttribute("aria-current");
        });
      };
      if (about.getAttribute("data-post") === it.post) return mark();
      // 还没取来：先写上图块上就有的名字和标题
      var hold = setTimeout(function () {
        about.innerHTML = '<div class="lb-who"><span><b class="lb-name"></b><small>&nbsp;</small></span></div><h2></h2>';
        about.querySelector("b").textContent = it.by;
        about.querySelector("h2").textContent = it.title;
        about.removeAttribute("data-post");
      }, 60);
      var here = function () { clearTimeout(hold); return wall && list[at] === it; };
      ask(it.post).then(function (html) {
        if (!here()) return;
        side.scrollTop = 0;
        if (html === null) {
          about.textContent = "";
          about.removeAttribute("data-post");
          return failed(side.getAttribute("data-gone"));
        }
        about.innerHTML = html;
        about.setAttribute("data-post", it.post);
        mark();
      }).catch(here);
    }
    bigWall = function (src, i, from, quiet) {
      wall = src;
      wall.from = from;
      list = src.items();
      told = {};
      about.textContent = "";
      about.removeAttribute("data-post");
      box.classList.add("lb-wall");
      box.classList.remove("lb-plain");
      // 关掉时要后退一步，别让浏览器把页面滚回打开时的地方：先说好再加这一步，两步都算
      if ("scrollRestoration" in history) history.scrollRestoration = "manual";
      if (!quiet) history.pushState({ pic: from || list[i].pic, open: from || list[i].pic }, "");
      // 打开时点的是哪块，没翻过就关掉时页面不动；从帖子退回来的也算
      wall.here = history.state && history.state.open === history.state.pic ? src.origin || list[i].el : null;
      showWall(i);
      box.showModal();
      box.focus();
    };
    window.addEventListener("popstate", function (e) {
      if (e.state && e.state.pic) return;
      if (wall) { back = true; box.close(); }
      if ("scrollRestoration" in history) setTimeout(function () { history.scrollRestoration = "auto"; }, 50);
    });
    function closeWall() {
      var w = wall, it = list[at], el = w.origin || it && it.el;
      wall = null;
      list = [];
      box.classList.remove("lb-wall", "lb-plain");
      glow.removeAttribute("src");
      about.textContent = "";
      if (!back && history.state && history.state.pic) history.back();
      back = null;
      if (!el || !el.isConnected) return;
      var a = el.querySelector("a"), r = el.getBoundingClientRect(), top = $(".top");
      if (a) a.focus({ preventScroll: true });
      if (el !== w.here && (r.top < (top ? top.offsetHeight : 0) || r.bottom > window.innerHeight)) el.scrollIntoView({ block: "center", behavior: "instant" });
    }

    document.addEventListener("click", function (e) {
      var a = e.target.closest && e.target.closest("a.img-link");
      if (!a || e.defaultPrevented || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey || !visible(a)) return;
      e.preventDefault();
      list = Array.prototype.filter.call(document.querySelectorAll("a.img-link:not([data-veil])"), visible);
      show(Math.max(0, list.indexOf(a)));
      box.showModal();
      box.focus(); // 不然焦点在第一个链接"打开原图"上，按方向键时它外面会出现一个框
    });

    box.addEventListener("close", function () {
      stage.textContent = "";
      if (wall) return closeWall();
      // 翻到别的图了：关上以后停在那一张那里，焦点也在它上面。
      var a = list[at];
      if (a && a.isConnected) {
        a.focus({ preventScroll: true });
        a.scrollIntoView({ block: "nearest" });
      }
      list = [];
    });
    box.addEventListener("click", function (e) {
      var b = e.target.closest("[data-lb]"), k = b && b.getAttribute("data-lb"), one = wall && e.target.closest("[data-lb-pic]");
      if (one) { // 这层楼别的图：墙上有的翻过去，没有的（自己发过两次的）就在这里看
        var id = one.getAttribute("data-lb-pic"), n = list.findIndex(function (it) { return it.pic === id; });
        if (n >= 0) return showWall(n);
        away = true;
        draw(wall.url(one.getAttribute("data-full")), list[at].title);
        glow.src = one.querySelector("img").src;
        ends();
        return tell(list[at], id);
      }
      if (k === "prev") show(at - 1);
      else if (k === "next") show(at + 1);
      else if (k === "close") box.close();
      else if (!moved && (e.target === stage || e.target === box)) box.close(); // 点图片外面
    });
    box.addEventListener("keydown", function (e) {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
        if (list.length > 1) show(at + (e.key === "ArrowLeft" ? -1 : 1));
      } else if (e.key === "+" || e.key === "=" || e.key === "-") {
        var r = stage.getBoundingClientRect();
        zoom(z * (e.key === "-" ? 1 / 1.5 : 1.5), r.left + r.width / 2, r.top + r.height / 2);
      } else if (wall && (e.key === "ArrowUp" || e.key === "ArrowDown")) {
        side.scrollTop += e.key === "ArrowUp" ? -60 : 60;
      } else if (!/^(Arrow|Page)|^(Home|End)$/.test(e.key)) {
        return;
      }
      e.preventDefault(); // 后面的页面别跟着滚
    });
    box.addEventListener("wheel", function (e) {
      if (wall && side.contains(e.target)) return; // 旁边那一栏自己滚
      e.preventDefault();
      if (img && img.isConnected) zoom(z * Math.exp(-(e.deltaMode ? e.deltaY * 30 : e.deltaY) * 0.0022), e.clientX, e.clientY);
    }, { passive: false });

    // 手指、鼠标：一个点按着拖，没放大时左右划是翻页；两个点捏合放大；点两下放大、再点两下还原。
    var both = function () {
      var p = Object.keys(points).map(function (k) { return points[k]; });
      return { n: p.length, x: p.length > 1 ? (p[0].x + p[1].x) / 2 : p[0].x, y: p.length > 1 ? (p[0].y + p[1].y) / 2 : p[0].y, d: p.length > 1 ? Math.hypot(p[0].x - p[1].x, p[0].y - p[1].y) || 1 : 0 };
    };
    function begin() {
      var b = both();
      start = { px: b.x, py: b.y, d: b.d, z: z, x: x, y: y };
    }
    stage.addEventListener("pointerdown", function (e) {
      if (e.button) return;
      if (!Object.keys(points).length) moved = false;
      points[e.pointerId] = { x: e.clientX, y: e.clientY };
      try { stage.setPointerCapture(e.pointerId); } catch (err) { /* 不要紧 */ }
      if (Object.keys(points).length <= 2) begin();
    });
    stage.addEventListener("pointermove", function (e) {
      if (!points[e.pointerId] || !start || !img || !img.isConnected) return;
      points[e.pointerId] = { x: e.clientX, y: e.clientY };
      var b = both();
      if (Math.abs(b.x - start.px) > 6 || Math.abs(b.y - start.py) > 6 || b.n > 1) moved = true;
      if (b.n > 1) {
        x = start.x; y = start.y; z = start.z;
        zoom(start.z * b.d / start.d, b.x, b.y);
        x += b.x - start.px; y += b.y - start.py;
        place();
      } else if (z > 1) {
        x = start.x + b.x - start.px; y = start.y + b.y - start.py;
        place();
      } else if (moved && list.length > 1) {
        img.style.transform = "translate(" + (b.x - start.px) + "px, 0)";
      }
    });
    function end(e) {
      if (!points[e.pointerId]) return;
      var b = both(), dx = start ? b.x - start.px : 0, dy = start ? b.y - start.py : 0;
      delete points[e.pointerId];
      if (Object.keys(points).length) { begin(); return; }
      if (b.n > 1 || !img || !img.isConnected || e.type === "pointercancel") { if (img && img.isConnected) place(); return; }
      if (z === 1 && moved) {
        if (list.length > 1 && Math.abs(dx) > 50 && Math.abs(dx) > Math.abs(dy) * 1.2) show(at + (dx > 0 ? -1 : 1));
        else place();
        return;
      }
      if (moved) return;
      // 捕获了指针以后 click 都落在 stage 上，这里自己看点的是不是图片。
      var r = img.getBoundingClientRect(), on = e.clientX >= r.left && e.clientX <= r.right && e.clientY >= r.top && e.clientY <= r.bottom;
      if (!on) return;
      moved = true; // 点在图片上，不关
      var now = Date.now();
      clearTimeout(tap);
      if (now - lastTap < 320) { zoom(z > 1 ? 1 : 2.5, e.clientX, e.clientY); lastTap = 0; return; }
      lastTap = now;
      // 手机上字压在图上：点一下只看图，再点一下字回来
      if (wall && z === 1 && window.matchMedia("(max-width: 700px)").matches) tap = setTimeout(function () { box.classList.toggle("lb-plain"); }, 330);
    }
    stage.addEventListener("pointerup", end);
    stage.addEventListener("pointercancel", end);
  })();

  // 粘贴截图。剪贴板里同时有文字（比如从表格里复制）时按文字粘贴。
  document.addEventListener("paste", function (e) {
    var btn = uploadButtonFor(e.target), cd = e.clipboardData;
    if (!btn || !cd || !cd.files || !cd.files.length || cd.getData("text/plain")) return;
    e.preventDefault();
    uploadFiles(e.target, btn, cd.files);
  });

  // 把图片拖进输入框。
  var hasFiles = function (e) {
    var types = e.dataTransfer && e.dataTransfer.types;
    return !!types && Array.prototype.indexOf.call(types, "Files") >= 0;
  };
  document.addEventListener("dragover", function (e) {
    if (!uploadButtonFor(e.target) || !hasFiles(e)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "copy";
    e.target.classList.add("drop-on");
  });
  document.addEventListener("dragleave", function (e) {
    if (e.target.classList) e.target.classList.remove("drop-on");
  });
  document.addEventListener("drop", function (e) {
    var btn = uploadButtonFor(e.target);
    if (!btn || !hasFiles(e)) return;
    e.preventDefault();
    e.target.classList.remove("drop-on");
    uploadFiles(e.target, btn, e.dataTransfer.files);
  });

  // 图片、附件还没传完时先不发出去，免得帖子里留下"上传中"的占位。
  function holdIfUploading(form) {
    if (!form || form.tagName !== "FORM" || !uploadingCount(form)) return false;
    var b = form.querySelector("[data-upload]");
    uploadMsg(form, b ? b.getAttribute("data-wait") : "");
    return true;
  }
  document.addEventListener("submit", function (e) {
    if (holdIfUploading(e.target)) { e.preventDefault(); e.stopImmediatePropagation(); }
  }, true);
  document.addEventListener("htmx:beforeRequest", function (e) {
    if (holdIfUploading(e.detail.elt)) e.preventDefault();
    // 又发一条回帖：上一次的"内容打开了"收起来。
    var opened = $("#reply-opened");
    if (opened && e.detail.elt.contains && e.detail.elt.contains(opened)) opened.hidden = true;
  });

  // 搜索表单提交时去掉空的条件，地址里只剩 ?q=……，方便复制。
  document.addEventListener("formdata", function (e) {
    if (!e.target.classList || !e.target.classList.contains("search-form")) return;
    var empty = [];
    e.formData.forEach(function (v, k) { if (v === "" && k !== "q") empty.push(k); });
    empty.forEach(function (k) { e.formData.delete(k); });
  });

  // 地址带 #锚点、锚点是一个折叠块时把它展开（比如从举报队列点"处理作者"到个人主页的 #ban）。
  function openHash() {
    var id;
    try { id = decodeURIComponent(location.hash.slice(1)); } catch (e) { return; } // 别处来的 #% 这种坏锚点
    var el = id && document.getElementById(id);
    if (el && el.tagName === "DETAILS") el.open = true;
  }
  openHash();
  window.addEventListener("hashchange", openHash);

  // 服务器返回 HX-Retarget 一般表示出错了（错误文字放进别的地方）；只有回帖被压下来等审核时
  // 把占位卡放进 #held-posts，那是成功了。
  var requestFailed = function (e) {
    if (!e.detail.successful) return true;
    var rt = e.detail.xhr && e.detail.xhr.getResponseHeader("HX-Retarget");
    return !!rt && rt !== "#held-posts";
  };

  // 回帖成功后清空输入框。出错时保留内容。
  document.addEventListener("htmx:afterRequest", function (e) {
    var form = e.detail.elt;
    if (!form || !form.hasAttribute || !form.hasAttribute("data-reset-on-success")) return;
    if (requestFailed(e)) return;
    // reset 会把输入框恢复成页面打开时的内容（没开 JS 时点"引用"预填的那段），所以再清空一次。
    form.reset();
    clearReplyTo();
    form.querySelectorAll("textarea").forEach(function (ta) { writeMode(ta); ta.value = ""; if (ta._ve) ta._ve.clear(); });
    var err = form.querySelector(".form-error");
    if (err) err.textContent = "";
    uploadMsg(form, "");
    var ta = form.querySelector("textarea");
    if (ta) ta.style.height = "";
  });

  // ---- 发言时段：休息时间到点了，把"几点可以发言"换成"可以发言了，刷新页面"；后台的七天 ----
  var pageAt = Date.now();
  function restUntil(el, secs) {
    el._due = Date.now() + secs * 1000;
    restCheck(el);
  }
  function restCheck(el) {
    clearTimeout(el._restTimer);
    var left = el._due - Date.now();
    el.hidden = left <= 0;
    if (el.nextElementSibling) el.nextElementSibling.hidden = left > 0;
    // 慢速模式的"还要等多久"（[data-left]）每秒走一下，别的等到点再看。
    var b = left > 0 && el.isConnected && el.querySelector("[data-left]");
    if (b) b.textContent = clockLeft(Math.ceil(left / 1000));
    if (left > 0) el._restTimer = setTimeout(function () { restCheck(el); }, b ? left % 1000 || 1000 : Math.min(left, 864e5)); // 太久的定时器会马上到点，最多等一天再看
  }
  function clockLeft(n) { // 还有几秒写成 04:59、2:04:59
    var two = function (x) { return (x < 10 ? "0" : "") + x; }, h = Math.floor(n / 3600);
    return (h ? h + ":" : "") + two(Math.floor(n / 60) % 60) + ":" + two(n % 60);
  }
  function restStart(root) {
    root.querySelectorAll("[data-opens-in]").forEach(function (el) {
      if (el._due == null) restUntil(el, +el.getAttribute("data-opens-in") || 0);
    });
  }
  restStart(document);
  document.addEventListener("htmx:load", function (e) { restStart(e.detail.elt); }); // 回了一条以后换上来的
  document.addEventListener("visibilitychange", function () { // 电脑睡过去时定时器不走，回来再看一眼
    document.querySelectorAll("[data-opens-in]").forEach(restCheck);
  });
  // 发帖页换版块：换到在休息的版块时说什么时候能发，换到能发的就收起来。
  document.addEventListener("change", function (e) {
    var note = e.target.id === "board" && document.querySelector("[data-compose-rest]");
    if (!note) return;
    var opt = e.target.options[e.target.selectedIndex], text = opt && opt.getAttribute("data-rest");
    clearTimeout(note._restTimer);
    note.toggleAttribute("data-opens-in", !!text);
    note.hidden = note.nextElementSibling.hidden = true;
    if (!text) return;
    note.querySelector("span").textContent = text;
    restUntil(note, opt.getAttribute("data-opens") - (Date.now() - pageAt) / 1000);
  });
  document.addEventListener("click", function (e) {
    var a = e.target.closest && e.target.closest("a[data-reload]");
    if (!a || e.ctrlKey || e.metaKey || e.shiftKey) return;
    e.preventDefault();
    // 地址只差 # 后面的不会重新加载；提交失败的页面（地址是 /reply）重新加载会问要不要重发，所以先换成那个地址。
    history.replaceState(null, "", a.href);
    location.reload();
  });
  // 一天的时段改了，看看是不是到第二天才结束。
  function nextDay(row) {
    var t = row.querySelectorAll('input[type="time"]'), n = row.querySelector(".hours-next");
    if (n && t.length === 2) n.hidden = !(t[0].value && t[1].value && t[1].value <= t[0].value);
  }
  // 版块没选"单独设"时，收起来的七天不提交（填了一半的时间会拦住提交，又看不见是哪里）。
  function boardHours(sel) {
    var box = sel.form && sel.form.querySelector(".hours-own");
    if (box) box.querySelectorAll("input").forEach(function (i) { i.disabled = sel.value !== "own"; });
  }
  document.addEventListener("input", function (e) {
    var row = e.target.closest && e.target.closest(".hours-row");
    if (row) nextDay(row);
  });
  document.addEventListener("change", function (e) { if (e.target.id === "hours") boardHours(e.target); });

  // 头像图片打不开（比如恢复了一份不带图片的备份）：换回名字的第一个字和底色。
  function avatarBroken(img) {
    var av = img.parentNode;
    if (!av || !img.classList.contains("av-img")) return;
    av.classList.remove("av-pic");
    av.replaceChild(document.createTextNode(img.getAttribute("data-i") || ""), img);
  }
  document.addEventListener("error", function (e) { if (e.target.tagName === "IMG") avatarBroken(e.target); }, true);
  document.querySelectorAll("img.av-img").forEach(function (img) { if (img.complete && !img.naturalWidth) avatarBroken(img); });

  // 换头像：选了图片，先在上面那三个圆圈里看看样子。太大的当场就说，不用等传完。
  document.addEventListener("change", function (e) {
    var input = e.target, f = input.files && input.files[0];
    if (!input.hasAttribute || !input.hasAttribute("data-avatar-file")) return;
    var big = f && f.size > +input.getAttribute("data-max");
    input.setCustomValidity(big ? input.getAttribute("data-too-large") : "");
    if (big) input.reportValidity();
    if (!f || big) return;
    var r = new FileReader();
    r.onload = function () {
      document.querySelectorAll("[data-avatar-preview] .av").forEach(function (av) {
        var img = document.createElement("img");
        img.className = "av-img";
        img.alt = "";
        img.src = r.result;
        var old = av.querySelector(".av-img"); // 本来就是图片的，字记在它身上
        img.setAttribute("data-i", old ? old.getAttribute("data-i") : av.textContent.trim());
        av.textContent = "";
        av.appendChild(img);
        av.classList.add("av-pic");
      });
    };
    r.readAsDataURL(f);
  });
  // 后台填数字的框两边加上减一、加一。用键盘的按上下键就行，所以按钮不进 Tab 的顺序；没有脚本时就是普通的数字框。
  document.querySelectorAll(".admin-main .num-in > input[type=number]").forEach(function (n) {
    n.parentNode.classList.add("stepped");
    [-1, 1].forEach(function (d) {
      var b = document.createElement("button");
      b.type = "button";
      b.tabIndex = -1;
      b.setAttribute("aria-hidden", "true");
      b.disabled = n.disabled;
      b.textContent = d < 0 ? "\u2212" : "+";
      b.addEventListener("click", function () {
        if (d < 0) n.stepDown(); else n.stepUp();
        n.dispatchEvent(new Event("input", { bubbles: true }));
        n.dispatchEvent(new Event("change", { bubbles: true }));
      });
      n.parentNode.insertBefore(b, d < 0 ? n : null);
    });
  });
  // 数字长在图上的设置页：改了数字，图当场跟着变。填 0 的加上 no-名字、比 1 大的加上 many-名字（和 views 的 numsOff 一样算），
  // data-tl 的地方写上填的数。
  document.querySelectorAll("[data-nums]").forEach(function (fig) {
    var nums = fig.querySelectorAll("input[type=number]");
    function draw() {
      nums.forEach(function (n) {
        var v = Math.max(n.valueAsNumber || 0, 0);
        fig.classList.toggle("no-" + n.name, !v);
        fig.classList.toggle("many-" + n.name, v > 1);
        fig.querySelectorAll('[data-tl="' + n.name + '"]').forEach(function (el) { el.textContent = v; });
      });
    }
    fig.addEventListener("input", draw);
    draw();
  });
  // AI 审查：接上以后在上面选了别的服务商，把下面填密钥的那一块打开。
  document.querySelectorAll("details[data-open-with]").forEach(function (d) {
    d.closest("form").addEventListener("change", function (e) {
      if (e.target.name === d.getAttribute("data-open-with")) d.open = true;
    });
  });
  // 多人举报：没选"更多"时那个数字框是藏着的，停用它，免得里面填错的数把整张表单卡住。
  document.querySelectorAll("[data-rh-more]").forEach(function (more) {
    var f = more.form, n = f.elements.people_n;
    function sync() { n.disabled = !more.checked; }
    f.addEventListener("change", sync);
    sync();
  });
  document.querySelectorAll("select#hours").forEach(boardHours);
  // 后台里写了几个字、右边的预览：跟着填的变。
  function seeText(el, v) {
    v = v.trim();
    el.textContent = v || el.getAttribute("data-empty");
    el.classList.toggle("is-empty", !v);
  }
  document.querySelectorAll("[data-count-of]").forEach(function (n) {
    var t = document.getElementById(n.getAttribute("data-count-of"));
    t.addEventListener("input", function () { n.textContent = Array.from(t.value).length + " / " + t.maxLength; });
  });
  document.querySelectorAll("[data-see-in]").forEach(function (t) {
    t.addEventListener("input", function () {
      t.getAttribute("data-see-in").split(" ").forEach(function (id) { seeText(document.getElementById(id), t.value); });
    });
  });
  // 做勋章：左边大的那枚跟着选的图案、选的图片变。没选新图时是原来的图，勾了"恢复为图案"就是图案
  document.querySelectorAll("[data-badge-see]").forEach(function (see) {
    var f = see.closest("form"), img = see.querySelector("img"), was = img.getAttribute("src"), file = f.elements.image, off = f.elements.image_off;
    function show(src) { img.hidden = !src; if (src) img.src = src; }
    f.addEventListener("change", function (e) {
      if (e.target.name === "glyph") {
        var svg = e.target.parentNode.querySelector("svg").cloneNode(true);
        svg.setAttribute("width", 148);
        svg.setAttribute("height", 148);
        see.replaceChild(svg, see.querySelector("svg"));
      } else if (e.target === file || e.target === off) {
        var pic = file.files[0], r;
        if (!pic || !/^image\//.test(pic.type)) return show(off && off.checked ? "" : was);
        r = new FileReader();
        r.onload = function () { if (file.files[0] === pic) show(r.result); };
        r.readAsDataURL(pic);
      }
    });
  });
  // 导航和页脚：每行竖线前面的是名字（和 views.linkNames 一样）
  document.querySelectorAll("[data-links-form]").forEach(function (f) {
    f.addEventListener("input", function (e) {
      var see = f.closest(".dk-split").querySelector('[data-see="' + e.target.name + '"]');
      if (!see) return;
      var names = e.target.value.split("\n").map(function (l) { return l.split("|")[0].trim(); }).filter(Boolean);
      see.textContent = names.length ? "" : see.getAttribute("data-empty");
      see.classList.toggle("is-empty", !names.length);
      names.forEach(function (n) { var s = document.createElement("span"); s.textContent = n; see.appendChild(s); });
    });
  });
  document.querySelectorAll("[data-notice-form]").forEach(function (f) {
    var see = document.querySelector('[data-see="notice"]'), link = see.querySelector('[data-see="link"]');
    f.addEventListener("input", function () {
      see.classList.toggle("notice-warn", f.querySelector('[name=warn][value="1"]').checked);
      seeText(see.querySelector('[data-see="text"]'), f.elements.text.value);
      seeText(link, f.elements.link_text.value);
      link.classList.remove("is-empty");
      link.hidden = !f.elements.link_url.value.trim();
    });
  });

  // 后台的发言时段：改了哪天，时间轴照着重画；上面几个按钮按星期一的时间一次填好七天。
  document.querySelectorAll("[data-hours-week]").forEach(function (box) {
    var rows = [].slice.call(box.querySelectorAll(".hours-row")), pick = box.parentNode.querySelector("[data-hours-pick]");
    function read(row) {
      var i = row.querySelectorAll("input"), day = { on: i[0].checked && !!i[1].value && !!i[2].value };
      [i[1].value, i[2].value].forEach(function (v, k) { var p = v.split(":"); day[k ? "to" : "from"] = p[0] * 60 + +p[1]; });
      day.over = day.to <= day.from;
      return day;
    }
    function bar(row, name, from, to) {
      var r = row.querySelector(name);
      r.setAttribute("x", from / 14.4 + "%");
      r.setAttribute("width", (to - from) / 14.4 + "%");
    }
    function week(kind) { // 七天各是什么：[勾没勾, 开始, 结束]
      var one = rows[0].querySelectorAll("input"), from = one[1].value || "08:00", to = one[2].value || "23:00";
      if (kind === "late" && from === to) { from = "08:00"; to = "23:00"; }
      return rows.map(function (_, k) {
        if (kind === "all") return ["00:00", "00:00"];
        return [from, kind === "late" && (k === 4 || k === 5) ? "02:00" : to];
      });
    }
    function draw() {
      var days = rows.map(read);
      rows.forEach(function (row, k) {
        var d = days[k], y = days[(k + 6) % 7];
        bar(row, ".hr-on", d.on ? d.from : 0, d.on ? (d.over ? 1440 : d.to) : 0);
        bar(row, ".hr-tail", 0, y.on && y.over ? y.to : 0);
      });
      if (!pick) return;
      var found = false;
      ["all", "same", "late"].forEach(function (kind) {
        var want = week(kind), on = !found && rows.every(function (row, k) {
          var i = row.querySelectorAll("input");
          return i[0].checked && i[1].value === want[k][0] && i[2].value === want[k][1];
        });
        found = found || on;
        pick.querySelector('[data-pick="' + kind + '"]').setAttribute("aria-pressed", on);
      });
    }
    box.addEventListener("input", draw);
    if (pick) {
      pick.hidden = false;
      pick.addEventListener("click", function (e) {
        var b = e.target.closest("[data-pick]");
        if (!b) return;
        week(b.getAttribute("data-pick")).forEach(function (d, k) {
          var i = rows[k].querySelectorAll("input");
          i[0].checked = true;
          i[1].value = d[0];
          i[2].value = d[1];
          nextDay(rows[k]);
        });
        draw();
      });
    }
    draw();
  });
  document.querySelectorAll("[data-hours-copy]").forEach(function (b) {
    b.hidden = false;
    b.addEventListener("click", function () {
      var rows = b.closest(".hours-rows").querySelectorAll(".hours-row"), from = rows[0].querySelectorAll("input");
      rows.forEach(function (row) {
        row.querySelectorAll("input").forEach(function (i, k) {
          if (i.type === "checkbox") i.checked = from[k].checked;
          else i.value = from[k].value;
        });
        nextDay(row);
      });
    });
  });

  // ---- 草稿：发帖、回帖、编辑、私信时写到一半的东西，随手存在这台设备上（localStorage）----
  // 关了页面、断了网、登录过期了都不怕：下次打开同一个输入框时自动填回去，说一声"已恢复"，可以丢弃。
  // 表单上的 data-draft 是草稿的名字，存的时候前面加上登录的人（<body data-uid>），换个账号看不到。
  // 发出去以后删掉：HTMX 发的看响应成功没有；整页提交的，服务器在成功时发一个一分钟的 draft_done Cookie，
  // 值是草稿的名字，下一页打开时删掉那份草稿。出错重新显示表单时没有这个 Cookie，草稿留着。
  // 退出登录时清掉这个人的所有草稿；七天没动过的也删掉。
  //
  // 除了私信，再存一份到服务器（data-draft-sync），换台设备打开同一个地方能接着写。每存一次换一个版本号（rev），
  // 存的时候说是接着哪一版写的；服务器上的不是那一版，说明别处写过，它不改，回 409 和那一份。
  // 眼前的字不动，说一声"有更新的草稿"，点一下才换。没选之前（hold）不往服务器上存，那一份丢不了。
  //
  // 每个表单的情况放在 form._draft：f 写了什么，t 什么时候改的，s 服务器上那一版是什么时候改的（和 t 一样就是都存好了），
  // rev 服务器上那一版的版本号，p 发出去了、还没等到回话的几版 [[版本号, t], ...]，at 服务器上次回话时它的时间。
  // 这几样和内容一起存在 localStorage 里：关页面时最后发的那次等不到回话，下次打开靠 p 认出来是自己存的。
  var draftUID = document.body.getAttribute("data-uid"), draftTTL = 7 * 24 * 3600 * 1000;
  if (draftUID && base) draftUID = base + ":" + draftUID; // 同一个域名下的几个论坛各存各的

  function draftStore(key, value) {
    try {
      if (value == null) localStorage.removeItem(key); else localStorage.setItem(key, value);
      return true;
    } catch (e) { return false; } // 隐私模式、存满了
  }
  function draftKey(form) { return "draft:" + draftUID + ":" + form.getAttribute("data-draft"); }
  function draftForms(fn) { document.querySelectorAll("form[data-draft]").forEach(fn); }
  function draftSynced(form) { return form.hasAttribute("data-draft-sync"); }

  // 要存的输入框：有名字的文字框、多行框、下拉框、勾选框；隐藏字段、文件、密码、验证码不存。
  function draftField(el) {
    return !!el.name && !/^(hidden|file|password|submit|button|reset|image)$/.test(el.type) && el.name.indexOf("captcha") !== 0;
  }
  function draftFields(form) {
    return Array.prototype.filter.call(form.elements, function (el) { return draftField(el) && !el.disabled; });
  }
  function isCheck(el) { return el.type === "checkbox" || el.type === "radio"; }
  function fieldValue(el) { return isCheck(el) ? el.checked : el.value; }
  // 页面打开时的值（下拉框是打开时选中的那项）。
  function fieldDefault(el) {
    if (isCheck(el)) return el.defaultChecked;
    if (el.tagName === "SELECT") {
      for (var i = 0; i < el.options.length; i++) if (el.options[i].defaultSelected) return el.options[i].value;
      return el.options.length ? el.options[0].value : "";
    }
    return el.defaultValue;
  }
  function isText(el) { return el.tagName === "TEXTAREA" || /^(text|search|url|email|number|datetime-local|date|time)$/.test(el.type); }

  // 现在写了什么：[[同名的第几个, 名字, 值], ...]，没写东西是空的。
  // 有一个文字框不空、而且和页面打开时不一样才算写了，只换了版块、只勾了一下不算。
  // 只要改过的输入框：没动过的下次照样用页面给的，比如竞猜默认的截止时间。
  // _draftKept 是提交出错、服务器带回来的那几格：和页面打开时一样也算写的。
  // 发新帖的版块和标签是例外，没动过也记：不记的话，从草稿箱接着写时就换成别的版块了。
  function draftNow(form) {
    var n = {}, out = [], worth = false, fresh = form.getAttribute("data-draft") === "new";
    draftFields(form).forEach(function (el) {
      var i = n[el.name] = (n[el.name] + 1) || 0, v = fieldValue(el), mine = v !== fieldDefault(el) || el._draftKept;
      if (!mine && !(fresh && (el.id === "board" && v || el.id === "tag"))) return;
      out.push([i, el.name, v]);
      if (isText(el) && v.trim() !== "") worth = true;
    });
    return worth ? out : [];
  }

  // 把写的东西填进表单，返回改了几格。表单换了样子、找不到的不填。
  function draftFill(form, f) {
    var hit = 0;
    f.forEach(function (x) {
      var el = Array.prototype.filter.call(form.elements, function (e) { return draftField(e) && e.name === x[1]; })[x[0]];
      if (el && form.hasAttribute("data-draft-back")) el._draftKept = true; // 和带回来的一样也是写的
      if (!el || fieldValue(el) === x[2]) return;
      // 那个版块删了、现在不能发了：留着页面给的，别变成空白。
      if (el.tagName === "SELECT" && !Array.prototype.some.call(el.options, function (o) { return o.value === String(x[2]) && !o.disabled; })) return;
      if (isCheck(el)) el.checked = !!x[2]; else el.value = String(x[2]);
      hit++;
      grow(el);
      // 投票、竞猜的输入框收在折叠块里，填回了内容时展开。
      var det = el.closest("details");
      if (det && isText(el) && el.value.trim()) det.open = true;
      if (el.tagName === "SELECT") el.dispatchEvent(new Event("change", { bubbles: true }));
      if (el._ve) el._ve.reload();
    });
    return hit;
  }
  // 输入框回到页面打开时的样子。
  function draftReset(form) {
    form.reset();
    draftFields(form).forEach(function (el) {
      if (el._draftKept && isText(el)) el.value = "";
      el._draftKept = false;
      grow(el);
      if (el.tagName === "SELECT") el.dispatchEvent(new Event("change", { bubbles: true }));
      if (el._ve) el._ve.reload();
    });
  }

  function draftNote(form, state) {
    var n = form.querySelector("[data-draft-note]");
    if (!n) return;
    n.hidden = !state;
    n.setAttribute("data-state", state || "");
  }
  // 要写的人看一眼、点一下的几句（恢复了、别处有更新的……）留着，别的跟着存没存好变。
  function draftNoteSoft(form, state) {
    var n = form.querySelector("[data-draft-note]");
    if (n && /^(saved|synced|failed)?$/.test(n.getAttribute("data-state") || "")) draftNote(form, state);
  }

  function draftState(form) {
    return form._draft || (form._draft = { f: [], json: "[]", t: 0, s: 0, rev: "", p: [], at: 0, busy: 0, fails: 0, seq: 0, since: 0, asked: Date.now() });
  }
  function draftSet(d, f) { d.f = f; d.json = JSON.stringify(f); }

  // 读这台设备上的一份。以前的版本存的没有版本号，输入框按在表单里的第几个记，换成按同名的第几个。
  function draftRead(key) {
    var d = null;
    try { d = JSON.parse(localStorage.getItem(key) || "null"); } catch (e) { d = null; }
    if (!d || !Array.isArray(d.f) || !(Date.now() - d.t < draftTTL)) return null;
    if (d.v === 2) return d;
    var n = {};
    return {
      v: 2, t: d.t, s: 0, rev: "", p: [], at: 0,
      f: d.f.filter(function (x) { return String(x[1]).indexOf("captcha") !== 0; }).map(function (x) { return [n[x[1]] = (n[x[1]] + 1) || 0, x[1], x[2]]; })
    };
  }
  function draftWrite(form) {
    var d = form._draft;
    if (!draftUID) return false;
    return draftStore(draftKey(form), d.f.length ? JSON.stringify({ v: 2, t: d.t, s: d.s, rev: d.rev, p: d.p, at: d.at, f: d.f }) : null);
  }
  // 内容没变，只是知道了服务器上怎么样。另一个页面刚存过别的内容时不去盖它。
  function draftMark(form) {
    var r = draftRead(draftKey(form));
    if (r ? r.t === form._draft.t : !form._draft.f.length) draftWrite(form);
  }

  function draftSave(form) {
    if (!draftUID || !form.isConnected) return;
    clearTimeout(form._draftTimer);
    form._draftTimer = 0;
    var d = draftState(form), f = draftNow(form);
    if (JSON.stringify(f) === d.json) return;
    draftSet(d, f);
    d.t = Date.now();
    d.bad = !draftWrite(form);
    if (d.bad) d.json = ""; // 没存上，下次再试
    // 没存进去要照实说，别让人放心关掉。还要往服务器上存的，等存完再说。
    if (!f.length) draftNoteSoft(form, "");
    else if (d.bad) { if (!draftSynced(form) || d.off || d.fails) draftNoteSoft(form, "failed"); }
    else if (!draftNoteIs(form, "synced")) draftNoteSoft(form, "saved");
    draftUp(form);
  }
  function draftNoteIs(form, state) {
    var n = form.querySelector("[data-draft-note]");
    return !!n && n.getAttribute("data-state") === state;
  }

  // 输入以后停半秒再存，免得每个字都写一次。
  function draftSoon(form) {
    if (!draftUID || !form || !form.hasAttribute || !form.hasAttribute("data-draft")) return;
    clearTimeout(form._draftTimer);
    form._draftTimer = setTimeout(function () { draftSave(form); }, 500);
  }
  document.addEventListener("input", function (e) { draftSoon(e.target.form); });
  document.addEventListener("change", function (e) { draftSoon(e.target.form); });

  // ---- 草稿：往服务器上存 ----

  function draftRev() {
    var a = new Uint32Array(3);
    crypto.getRandomValues(a);
    return Array.prototype.map.call(a, function (n) { return ("0000000" + n.toString(16)).slice(-8); }).join("");
  }
  // 刚点了发表，还不知道成没成：先不存，不然发出去以后服务器上又多出一份。
  function draftSending(form) { return Date.now() - (form._draftSent || 0) < 60000; }

  // 停手三秒存一次；一直在写的，隔十五秒也存一次。
  function draftUp(form, wait) {
    var d = form._draft;
    if (!draftSynced(form) || d.off || d.hold) return;
    clearTimeout(d.up);
    d.since = d.since || Date.now();
    d.up = setTimeout(function () { draftPush(form); }, wait || Math.max(0, Math.min(3000, d.since + 15000 - Date.now())));
  }

  function draftPost(name, body, leaving) {
    var o = { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: body };
    // 关页面时带 keepalive 才发得完，但是最多 64 KB。再大的照普通的发，没发完也不要紧，这台设备上有，下次打开再传。
    if (leaving && new Blob([body]).size < 60000) o.keepalive = true;
    return fetch(site("/drafts/" + name), o).then(function (r) {
      if (r.status !== 200 && r.status !== 409) throw r.status;
      return r.json().then(function (c) { c.stale = r.status === 409; return c; });
    });
  }
  function draftBody(d, rev) { return JSON.stringify({ rev: rev, base: [d.rev].concat(d.p.map(function (x) { return x[0]; })), f: d.f }); }
  // 再试也没用的：帖子没了、登录过期了。
  function draftRefused(st) { return st >= 400 && st < 500 && st !== 408 && st !== 429; }

  function draftPush(form, leaving) {
    var d = form._draft;
    if (!draftUID || !d || !draftSynced(form) || !form.isConnected) return;
    clearTimeout(d.up);
    d.up = 0;
    if (d.off || d.hold || d.t === d.s || d.busy && !leaving) return; // 前一次还没回来的，回来以后接着存
    if (draftSending(form)) { draftUp(form, 5000); return; }
    d.since = 0;
    if (!d.f.length && !d.rev && !d.p.length) { d.s = d.t; return; } // 服务器上本来就没有
    var name = form.getAttribute("data-draft"), rev = draftRev(), t = d.t, body = draftBody(d, rev);
    d.p = d.p.concat([[rev, t]]).slice(-6);
    draftWrite(form); // 先记下发出去了哪一版
    d.busy++;
    draftPost(name, body, leaving).then(function (c) {
      d.busy--;
      if (form._draft !== d) {
        // 等着的时候已经发出去了：这一次要是后到的，服务器上又会多出一份，再删一次。
        if (!c.stale && c.rev === rev) draftPost(name, JSON.stringify({ rev: draftRev(), base: [rev], f: [] })).catch(function () {});
        return;
      }
      d.fails = 0;
      if (c.stale) { draftMeet(form, c); return; }
      d.seq++;
      d.rev = c.rev;
      d.s = t;
      d.at = c.now;
      d.p = d.p.filter(function (x) { return x[1] > t; });
      draftMark(form);
      draftNoteSoft(form, d.f.length ? "synced" : "");
      if (d.t !== d.s) draftUp(form);
    }, function (st) {
      d.busy--;
      if (form._draft !== d) return;
      if (draftRefused(st)) d.off = true; else draftUp(form, Math.min(300000, 15000 * Math.pow(2, d.fails)));
      d.fails++;
      if (d.f.length) draftNoteSoft(form, d.bad ? "failed" : "saved");
    });
  }

  // 服务器上的是不是这边存的那一版：上次知道的，或者发出去了、没等到回话的。
  function draftMine(d, c) {
    if (!c.rev) return false;
    if (c.rev === d.rev) return true;
    for (var i = d.p.length - 1; i >= 0; i--) {
      if (d.p[i][0] !== c.rev) continue;
      d.rev = c.rev;
      d.s = d.p[i][1];
      d.p = d.p.slice(i + 1);
      return true;
    }
    return false;
  }
  function draftSame(a, b) { return JSON.stringify(a || []) === JSON.stringify(b || []); }

  // 别处那份还没选要不要：先不往服务器上存，免得盖掉它。这时候就发出去的话，也让服务器留着它（draft_keep）。
  function draftHold(form, on) {
    var k = form.querySelector('input[name="draft_keep"]');
    form._draft.hold = on;
    if (on && !k) {
      k = document.createElement("input");
      k.type = "hidden";
      k.name = "draft_keep";
      k.value = "1";
      form.appendChild(k);
    } else if (!on && k) k.remove();
  }

  // 把服务器上的那份填进来。keep 是先不动这台设备上存着的。
  function draftTake(form, c, keep) {
    var d = form._draft, hit = draftFill(form, c.f || []);
    draftSet(d, draftNow(form));
    d.rev = c.rev;
    d.p = [];
    d.t = d.s = Date.now() - c.age;
    if (!keep) draftWrite(form);
    draftNote(form, hit ? "restored" : "");
  }

  // 页面开着的时候，服务器说它那里是 c：存的时候对不上，或者回到这一页时去问的。眼前的字不动。
  function draftMeet(form, c) {
    var d = form._draft, clean = d.t === d.s;
    d.seq++;
    d.at = c.now;
    if (draftMine(d, c)) { if (d.hold) draftHold(form, false); }
    else if (!c.rev) {
      if (d.hold) { draftHold(form, false); d.other = null; draftNote(form, d.f.length ? "saved" : ""); }
      d.rev = "";
      d.p = [];
      if (!d.f.length) d.s = d.t;
      else if (clean) draftNote(form, "gone"); // 在别处发出去了、删掉了。接着写的话当新的存
    } else if (draftSame(c.f, d.f)) {
      if (d.hold) { draftHold(form, false); d.other = null; draftNote(form, "synced"); }
      d.rev = c.rev;
      d.s = d.t;
      d.p = [];
    } else if (!d.t && !draftNow(form).length) draftTake(form, c); // 这边还没写过，直接填
    else if (!d.hold || d.top !== c.rev) {
      d.other = { f: c.f || [], t: Date.now() - c.age };
      d.top = c.rev;
      draftHold(form, true);
      draftNote(form, "newer");
    }
    draftMark(form);
    if (!d.hold && d.t !== d.s) draftUp(form);
  }

  // 回到这一页时去问一声：刚才可能在另一台设备上接着写了，或者发出去了。
  function draftCheck(form, now) {
    var d = form._draft;
    if (!draftUID || !d || !draftSynced(form) || d.off || d.busy || draftSending(form) || !now && Date.now() - d.asked < 10000) return;
    d.asked = Date.now();
    var seq = d.seq;
    fetch(site("/drafts/" + form.getAttribute("data-draft")), { credentials: "same-origin", cache: "no-store" }).then(function (r) {
      if (!r.ok) throw r.status;
      return r.json();
    }).then(function (c) {
      if (form._draft === d && d.seq === seq && !d.busy && !draftSending(form)) draftMeet(form, c);
    }).catch(function () {});
  }

  // "换成那份"：和眼前的对调，点错了还能换回来。
  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("[data-draft-swap], [data-draft-keep]"), form = b && b.closest("form[data-draft]");
    var d = form && form._draft, o = d && d.other;
    if (!o) return;
    if (b.hasAttribute("data-draft-swap")) {
      var had = draftNow(form), t = d.t, held = d.hold;
      draftReset(form);
      draftFill(form, o.f);
      draftSet(d, draftNow(form));
      if (held) {
        d.rev = d.top;
        d.p = [];
        d.t = d.s = o.t;
        draftHold(form, false);
      } else d.t = Date.now();
      d.other = had.length ? { f: had, t: t } : null;
      draftNote(form, d.other ? "other" : "restored");
      draftWrite(form);
      draftUp(form);
    } else {
      d.other = null;
      if (d.hold) {
        d.rev = d.top;
        d.p = [];
        d.t = Date.now();
        draftHold(form, false);
      }
      draftNote(form, d.f.length ? "saved" : "");
      draftWrite(form);
      if (d.t === d.s) draftNoteSoft(form, d.f.length ? "synced" : ""); else draftPush(form);
    }
    var ta = form.querySelector("textarea");
    if (ta && finePointer) focusBox(ta);
  });

  // 离开页面、切到后台、提交时把还没存的马上存下（提交失败、断网时还在）。
  function draftFlush() {
    draftForms(function (f) {
      if (f._draftTimer) draftSave(f);
      if (f._draft && f._draft.t !== f._draft.s) draftPush(f, true);
    });
  }
  function draftCheckAll() { draftForms(function (f) { draftCheck(f); }); }
  window.addEventListener("pagehide", draftFlush);
  document.addEventListener("visibilitychange", function () { if (document.visibilityState === "hidden") draftFlush(); else draftCheckAll(); });
  window.addEventListener("focus", draftCheckAll);
  window.addEventListener("online", function () {
    draftForms(function (f) { if (f._draft && f._draft.t !== f._draft.s) draftPush(f); });
  });
  // 点浏览器的后退、整页原样拿出来：刚才发出去了的（下一页已经把这台设备上的删了），不能再存一遍。
  window.addEventListener("pageshow", function (e) {
    if (!e.persisted) return;
    draftForms(function (f) {
      var d = f._draft;
      if (!d) return;
      if (f._draftSent && d.f.length && !draftRead(draftKey(f))) {
        d.s = d.t;
        d.rev = "";
        d.p = [];
        draftNote(f, "gone");
      }
      f._draftSent = 0;
      draftCheck(f, true);
    });
  });
  document.addEventListener("submit", function (e) {
    var f = e.target;
    if (f.hasAttribute && f.hasAttribute("data-draft")) {
      if (f._draftTimer) draftSave(f);
      if (!e.defaultPrevented || f.hasAttribute("hx-post")) f._draftSent = Date.now();
    }
    // 退出登录：这个人的草稿都清掉，下一个用这台电脑的人看不到。服务器上的留着，下次登录还在。
    if (draftUID && f.getAttribute && f.getAttribute("action") === site("/logout")) {
      draftFlush();
      draftEach(function (k) { return k.indexOf("draft:" + draftUID + ":") === 0; });
      draftStore("read:" + draftUID, null); // 看过哪些帖子也是
      draftUID = null; // 页面关掉时别又存回来
    }
  });

  // 删掉 localStorage 里 drop(名字, 内容) 为真的草稿。
  function draftEach(drop) {
    try {
      var keys = [];
      for (var i = 0; i < localStorage.length; i++) {
        var k = localStorage.key(i);
        if (k && k.indexOf("draft:") === 0 && drop(k, localStorage.getItem(k))) keys.push(k);
      }
      keys.forEach(function (k) { localStorage.removeItem(k); });
    } catch (e) { /* 读不了 localStorage 就算了 */ }
  }

  // 服务器说发出去了的那份草稿：删掉，Cookie 也删掉。
  function draftDone() {
    var m = document.cookie.match(/(?:^|;\s*)draft_done=([a-z0-9-]{1,40})/);
    if (!m) return;
    document.cookie = "draft_done=; path=" + cookiePath + "; max-age=0; samesite=lax" + (location.protocol === "https:" ? "; secure" : "");
    if (draftUID) draftStore("draft:" + draftUID + ":" + m[1], null);
  }

  // 打开页面时把草稿填回去：这台设备上的和服务器上的（页面带着，data-draft-cloud）对一对，用新的那份。
  // 和输入框里现在的内容一样就什么都不说。
  function draftOpen(form) {
    if (!draftUID) return;
    var d = draftState(form), key = draftKey(form), rec = draftRead(key), sync = draftSynced(form), c = null;
    if (rec) {
      draftSet(d, rec.f);
      d.t = rec.t;
      d.s = rec.s;
      d.rev = rec.rev;
      d.p = rec.p;
      d.at = rec.at;
    }
    try { c = sync ? JSON.parse(form.getAttribute("data-draft-cloud") || "null") : null; } catch (e) { c = null; }
    // 把这台设备上的填回去。填不进去的、和页面上一样的不算。
    function back() {
      var hit = draftFill(form, d.f);
      draftSet(d, draftNow(form));
      if (!d.f.length) draftStore(key, null);
      if (hit) draftNote(form, "restored");
    }

    // 点后退、恢复标签页时，浏览器给的可能是以前的页面，带着的也是以前的草稿。
    var nav = window.performance && performance.getEntriesByType ? performance.getEntriesByType("navigation")[0] : null;
    var past = !!nav && nav.type === "back_forward";
    // 提交出错，服务器把刚写的带回来了。
    if (form.hasAttribute("data-draft-back")) {
      d.f.concat(c && c.f || [], [[0, "board"], [0, "title"], [0, "body"]]).forEach(function (x) {
        var el = form.elements[x[1]];
        if (el && el.type && draftField(el)) el._draftKept = true;
      });
      if (!past) { // 眼前的最新
        draftSave(form);
        if (c) draftMeet(form, c);
        else if (sync) draftCheck(form, true);
        return;
      }
    }
    // 是以前的页面：先用这台设备上的，再去问。这台设备上没有，多半是后来发出去了，页面上留着的字不能又当成没发的存起来。
    if (!c || c.now < d.at || past) {
      if (rec) back();
      else if (past) setTimeout(function () { // 等浏览器把以前写的字填回来
        if (form._draft !== d || d.t) return;
        draftSet(d, draftNow(form));
        if (d.f.length) d.t = d.s = Date.now();
        clearTimeout(form._draftTimer);
        form._draftTimer = 0;
        if (sync) draftCheck(form, true);
      }, 0);
      if (sync && (rec || !past)) draftCheck(form, true);
      return;
    }

    var clean = d.t === d.s, at = Date.now() - c.age;
    d.at = c.now;
    if (draftMine(d, c)) back();
    else if (!c.rev && clean) { // 没有，或者已经在别处发出去、删掉了
      if (rec) draftStore(key, null);
      form._draft = null;
      draftState(form);
      return;
    } else if (!c.rev) {
      var gone = !!d.rev;
      d.rev = "";
      d.p = [];
      back();
      if (gone && d.f.length) draftNote(form, "gone");
    } else if (clean) draftTake(form, c);
    else if (draftSame(c.f, d.f)) {
      d.rev = c.rev;
      d.s = d.t;
      d.p = [];
      back();
    } else if (at > d.t) { // 两边都写过，别处的新
      var old = { f: d.f, t: d.t };
      draftTake(form, c, true);
      d.other = old;
      draftNote(form, "other");
    } else {
      back();
      d.other = { f: c.f || [], t: at };
      d.top = c.rev;
      draftHold(form, true);
      draftNote(form, "other");
    }
    if (rec && !d.other) draftMark(form);
    if (d.t !== d.s) draftUp(form);
  }

  // 别的地方写到一半、没存到服务器上的（断网时写的，以前的版本存的）：补存一次，换台设备也能看到。
  // 刚写的不管，可能正在另一个页面里写着。对不上的记个记号，等打开那个地方时再说。
  function draftBacklog() {
    var pre = "draft:" + draftUID + ":", todo = [], here = {};
    if (!draftUID) return;
    draftForms(function (f) { here[f.getAttribute("data-draft")] = true; });
    draftEach(function (k) {
      var name = k.slice(pre.length), r = k.indexOf(pre) === 0 && /^(new|(reply|edit)-\d+)$/.test(name) && !here[name] ? draftRead(k) : null;
      if (r && r.f.length && r.t !== r.s && !r.no && Date.now() - r.t > 600000) todo.push([k, name, r]);
      return false;
    });
    todo.slice(0, 5).forEach(function (x) {
      var k = x[0], r = x[2], rev = draftRev(), body = draftBody(r, rev), t = r.t;
      r.p = r.p.concat([[rev, t]]).slice(-6);
      draftStore(k, JSON.stringify(r));
      function done(fn) {
        var now = draftUID && draftRead(k);
        if (!now || now.t !== t) return; // 又写过了，或者发出去了
        fn(now);
        draftStore(k, JSON.stringify(now));
      }
      draftPost(x[1], body).then(function (c) {
        done(function (now) {
          now.at = c.now;
          if (!c.stale) { now.rev = c.rev; now.s = t; now.p = []; } else if (!draftMine(now, c)) now.no = 1;
        });
      }, function (st) { if (draftRefused(st)) done(function (now) { now.no = 1; }); });
    });
  }

  // "丢弃草稿"：输入框回到页面打开时的样子，服务器上的也删掉。
  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("[data-draft-discard]");
    var form = b && b.closest("form[data-draft]");
    if (!form) return;
    draftReset(form);
    clearTimeout(form._draftTimer); // 上面的 change 会排一次保存，这里不需要
    form._draftTimer = 0;
    var d = draftState(form);
    draftSet(d, []);
    d.t = Date.now();
    draftWrite(form);
    // 别处那份更新的还没选要不要：丢掉的只是眼前这份。
    if (d.hold) draftNote(form, "other");
    else {
      d.other = null;
      draftNote(form, "");
      draftPush(form);
    }
    var ta = form.querySelector("textarea");
    if (ta) focusBox(ta);
  });

  // HTMX 发的（回帖、私信）：成功了删掉草稿。出错时草稿留着。
  document.addEventListener("htmx:afterRequest", function (e) {
    var form = e.detail.elt;
    if (!form || !form.hasAttribute || !form.hasAttribute("data-draft")) return;
    var had = draftState(form);
    form._draftSent = 0;
    if (requestFailed(e)) { if (had.t !== had.s) draftUp(form); return; }
    clearTimeout(form._draftTimer);
    form._draftTimer = 0;
    clearTimeout(had.up);
    draftDone();
    if (draftUID) draftStore(draftKey(form), null);
    form._draft = null;
    var d = draftState(form);
    if (had.hold) { // 别处那份更新的服务器留着呢
      d.other = had.other;
      d.top = had.top;
      d.hold = true;
      d.t = Date.now();
    }
    draftNote(form, had.hold ? "other" : "");
  });

  draftDone();
  draftEach(function (k, v) {
    try { return !(Date.now() - JSON.parse(v).t < draftTTL); } catch (e) { return true; }
  });
  draftForms(draftOpen);
  if (draftUID) setTimeout(draftBacklog, 3000);

  // ---- 实时推送：别人回帖时提示"有 N 条新回复"，有新通知时马上刷新铃铛 ----
  // <body data-live> 是推送地址（帖子页订阅这个主题，登录了还订阅自己的通知）。浏览器不支持、
  // 服务器拒绝（连接满了）时什么都不做：铃铛照旧每两分钟刷新，新回复要刷新页面才看得到。
  var floorOf = function (li) { return parseInt(li.id.slice(1), 10) || 0; };
  var liveCut = -1; // 正在就地加载新楼层：楼层号大于它的楼先去掉，再按顺序加回来
  var live = (function () {
    var url = document.body.getAttribute("data-live");
    var posts = $("#posts"), pill = $("#live-pill");
    var me = document.body.getAttribute("data-me") || "";
    var known = posts ? parseInt(posts.getAttribute("data-last"), 10) || 0 : 0; // 知道的最新楼层
    var pending = []; // 推送来了、还没显示的楼层号
    // 只看某人时（data-by 是他写过的一层楼，data-by-author 是他的推送记号）只提示他的新发言。
    var by = posts ? posts.getAttribute("data-by") || "" : "", byAuthor = posts ? posts.getAttribute("data-by-author") || "" : "";
    var es = null, opened = false, idle = null;
    var has = function (f) { return !!document.getElementById("f" + f); };

    function show() {
      pending = pending.filter(function (f) { return !has(f); }).sort(function (a, b) { return a - b; });
      if (!pill) return;
      pill.hidden = pending.length === 0 || liveCut >= 0;
      var tpl = pending.length === 1 ? pill.getAttribute("data-one") : pill.getAttribute("data-many");
      pill.textContent = (tpl || "").replace("{n}", pending.length);
    }
    // 楼层 f 是新的：不在页面上、也没记下来过时记下来。
    function add(f) {
      if (posts && f > 1 && !has(f) && pending.indexOf(f) < 0) pending.push(f);
    }
    function askBy(after) {
      if (!window.fetch) return;
      fetch(site("/t/" + posts.getAttribute("data-thread") + "/new?floors=1&by=" + by + "&after=" + after), { credentials: "same-origin" })
        .then(function (r) { return r.ok ? r.json() : []; })
        .then(function (fs) { fs.forEach(add); show(); })
        .catch(function () { /* 下次重连再问 */ });
    }
    var bell = function () { if (window.htmx) htmx.trigger(document.body, "bell"); };
    var dm = function () { if (window.htmx) htmx.trigger(document.body, "dm"); };

    function connect() {
      if (!url || !window.EventSource || es) return;
      es = new EventSource(url);
      es.onopen = function () {
        // 重连（断线、切回前台、服务器重启）以后，断开期间的通知和私信可能漏了，刷新一次铃铛和信封。
        if (opened) { bell(); dm(); }
        opened = true;
      };
      // 连上时服务器先告诉我们最新楼层，断开期间漏掉的新回复在这里补上。
      es.addEventListener("floor", function (e) {
        var d;
        try { d = JSON.parse(e.data); } catch (err) { return; }
        if (by) {
          // 光知道最新到几楼，不知道是谁写的：断开期间有新回复时问一声里面有没有他的。
          if (d.last > known) askBy(known);
          known = Math.max(known, d.last);
          return;
        }
        for (var f = known + 1; f <= d.last && f - known <= 1000; f++) add(f);
        known = Math.max(known, d.last);
        show();
      });
      es.addEventListener("reply", function (e) {
        var d;
        try { d = JSON.parse(e.data); } catch (err) { return; }
        known = Math.max(known, d.floor);
        // 自己发的（这个标签页或者别的标签页）不提示。
        if (String(d.author) !== me && (!by || String(d.author) === byAuthor)) add(d.floor);
        show();
      });
      es.addEventListener("bell", bell);
      es.addEventListener("dm", dm);
    }
    function disconnect() {
      if (es) { es.close(); es = null; }
    }
    connect();
    // 切到后台一分钟就断开，切回来再连（HTTP/1.1 下一个站最多 6 条连接，别让后台的标签页占着）。
    document.addEventListener("visibilitychange", function () {
      clearTimeout(idle);
      if (document.hidden) idle = setTimeout(disconnect, 60000);
      else connect();
    });
    // 离开页面时断开；从往返缓存（后退）回来时重新连上。
    window.addEventListener("pagehide", disconnect);
    window.addEventListener("pageshow", function (e) { if (e.persisted) connect(); });

    // 点提示：第一条新楼层在这一页就地加载这一页里的新楼层（下一页的留着，再点一次翻过去），否则跳到它所在的页。
    if (pill && posts) pill.addEventListener("click", function () {
      show();
      if (!pending.length) return;
      var per = parseInt(posts.getAttribute("data-per"), 10) || 30;
      var page = parseInt(posts.getAttribute("data-page"), 10) || 1;
      var id = posts.getAttribute("data-thread"), first = pending[0];
      var pageOf = Math.floor((first - 1) / per) + 1;
      // 只看某人时他的新发言都接在最后面，不按楼层号分页。
      if ((!by && pageOf !== page) || !window.htmx) {
        location.href = site("/t/" + id + "?page=" + pageOf + "#f" + first);
        return;
      }
      liveCut = first - 1;
      show();
      htmx.ajax("GET", site("/t/" + id + "/new?after=" + liveCut + "&page=" + page + (by ? "&by=" + by : "")), { source: posts, target: posts, swap: "beforeend" })
        .then(function () { liveCut = -1; show(); }, function () { liveCut = -1; show(); });
    });
    return { show: show };
  })();

  // ---- 读到哪了 ----
  // 登录的人看帖时记着看到了第几层，告诉服务器，下次点标题接着看。一层楼的正文露到了底、停下来半秒才算看过。
  // 看过的在浏览器里也留一份（最近的两百个）：看完退回列表时，浏览器拿出来的是原来那一页，照着它把标记改对；
  // 在别的标签页里看完的也一样。
  (function () {
    var uid = document.body.getAttribute("data-uid"), key = "read:" + uid, posts = $("#posts");
    if (!uid) return;
    // [[主题, 楼层], …]，刚看的在最后
    function seen() {
      try { var a = JSON.parse(localStorage.getItem(key) || "[]"); return Array.isArray(a) ? a : []; } catch (e) { return []; }
    }
    function note(id, f) {
      var a = seen(), had = 0;
      a = a.filter(function (x) { if (x[0] === id) had = x[1]; return x[0] !== id; });
      a.push([id, Math.max(had, f)]);
      draftStore(key, JSON.stringify(a.slice(-200)));
    }

    // 列表里的一行：看到了第 f 层，去掉"没看过"、改"几条未读"、标题的链接指到下一层。
    function mark(li, f) {
      var id = li.getAttribute("data-rd"), last = +li.getAttribute("data-rd-last") || 1;
      f = Math.min(f, last);
      if (f <= +li.getAttribute("data-rd-at")) return;
      li.setAttribute("data-rd-at", f);
      li.classList.toggle("rd-done", f === last);
      var dot = li.querySelector(".rd-dot"), n = li.querySelector(".rd-n");
      if (dot) dot.remove();
      if (n) {
        n.hidden = f === last;
        n.textContent = n.getAttribute("data-tpl").replace("{n}", last - f);
      }
      var url = site("/t/" + id), page = Math.floor(f / 30) + 1; // 一页 30 层，下一层在第几页
      var to = f === last ? url : url + (page > 1 ? "?page=" + page : "") + "#f" + (f + 1);
      li.querySelectorAll("a[href]").forEach(function (a) {
        if (a.getAttribute("href").split(/[?#]/)[0] === url) a.setAttribute("href", to);
      });
    }
    function freshen() {
      var rows = document.querySelectorAll("[data-rd]"), at = {};
      if (!rows.length) return;
      seen().forEach(function (x) { at[x[0]] = x[1]; });
      rows.forEach(function (li) { mark(li, at[li.getAttribute("data-rd")] || 0); });
    }
    window.addEventListener("pageshow", freshen);
    window.addEventListener("storage", function (e) { if (e.key === key) freshen(); });

    if (!posts || !posts.hasAttribute("data-read")) return;
    var id = posts.getAttribute("data-thread"), per = parseInt(posts.getAttribute("data-per"), 10) || 30;
    var known = parseInt(posts.getAttribute("data-read"), 10) || 0, sent = known, pause = 0, timer = 0;
    // 打开这一页，服务器已经记下看到了这一页的第一层
    note(id, Math.max(known, ((parseInt(posts.getAttribute("data-page"), 10) || 1) - 1) * per + 1));

    function send() {
      clearTimeout(timer);
      timer = 0;
      if (known <= sent) return;
      var before = sent, to = known, body = new URLSearchParams({ to: to });
      sent = to;
      function lost() { if (sent === to) sent = before; } // 后面又发过的就不退回去
      // keepalive：页面关掉了也会发完。没发成的下次一起发。
      fetch(site("/t/" + id + "/read"), { method: "POST", credentials: "same-origin", keepalive: true, body: body })
        .then(function (r) { if (!r.ok) lost(); }, lost);
    }
    function look() {
      if (document.hidden) return;
      var f = known, bottom = window.innerHeight + 4;
      document.querySelectorAll(".posts > .post[id]").forEach(function (li) {
        var n = floorOf(li), body = li.querySelector(".post-body");
        if (n <= f) return;
        var box = (body && body.offsetHeight ? body : li).getBoundingClientRect(); // 屏蔽的人的正文折着，没有高度
        if (box.bottom <= bottom) f = n;
      });
      if (f <= known) return;
      known = f;
      note(id, f);
      if (!timer) timer = setTimeout(send, 1500);
    }
    function soon() {
      clearTimeout(pause);
      pause = setTimeout(look, 500);
    }
    window.addEventListener("scroll", soon, { passive: true });
    window.addEventListener("resize", soon);
    window.addEventListener("load", soon);
    window.addEventListener("pagehide", send);
    document.addEventListener("htmx:afterSettle", soon);
    document.addEventListener("visibilitychange", function () { if (document.hidden) send(); else soon(); });
    soon();
  })();

  // 就地加载新楼层：换进来之前先去掉页面上楼层号更大的楼（刚发的回帖），免得重复、乱序。
  document.addEventListener("htmx:beforeSwap", function (e) {
    var t = e.detail.target;
    if (liveCut < 0 || !t || t.id !== "posts" || !e.detail.shouldSwap) return;
    var path = (e.detail.pathInfo && e.detail.pathInfo.requestPath) || "";
    if (path.indexOf("/new?") < 0) return;
    t.querySelectorAll(":scope > .post").forEach(function (li) { if (floorOf(li) > liveCut) li.remove(); });
  });

  // 楼中楼整块换掉（展开、翻页、有新楼层）时，评论框里没写完的留着。自己发出去的那次不用。
  var halfDone = [];
  document.addEventListener("htmx:beforeSwap", function (e) {
    var t = e.detail.target, by = e.detail.requestConfig && e.detail.requestConfig.elt; // detail.elt 是要换掉的那块，不是发请求的
    if (!t || !e.detail.shouldSwap || !(t.id === "posts" || /^cm\d+$/.test(t.id))) return;
    halfDone = [];
    t.querySelectorAll(".cm-form").forEach(function (f) {
      var i = f.querySelector(".cm-input");
      if (f.hidden || f === by || !i.value.trim()) return;
      halfDone.push({ id: f.id, text: i.value, to: f.querySelector(".cm-reply-to").value, ph: i.placeholder, on: document.activeElement === i });
    });
  }, true); // 要赶在上面去掉楼层之前
  document.addEventListener("htmx:afterSwap", function () {
    halfDone.splice(0).forEach(function (x) {
      var f = document.getElementById(x.id), i = f && f.querySelector(".cm-input");
      if (!i || i.value) return;
      i.value = x.text;
      i.placeholder = x.ph;
      f.querySelector(".cm-reply-to").value = x.to;
      f.hidden = false;
      if (x.on) i.focus({ preventScroll: true });
    });
  });

  // 打赏、押注花掉了星砂：换上来的那一块写着新的余额，同一页上别的打赏框、竞猜、加悬赏里的余额和能点的数额跟着变。
  document.addEventListener("htmx:load", function (e) {
    var n = e.detail.elt, from = n !== document.body && n.matches && (n.matches("[data-have]") ? n : n.querySelector("[data-have]"));
    if (!from) return;
    var have = +from.getAttribute("data-have"), left = from.getAttribute("data-tips");
    document.querySelectorAll("[data-have]").forEach(function (b) {
      if (b === from) return;
      var say = function (kind, v) {
        b.querySelectorAll('[data-sand="' + kind + '"]').forEach(function (x) { x.textContent = v; });
      };
      b.setAttribute("data-have", have);
      say("have", have);
      if (b.hasAttribute("data-tips")) {
        if (left !== null) { b.setAttribute("data-tips", left); say("left", left); }
        var most = Math.min(have, +b.getAttribute("data-tips"));
        b.querySelectorAll(".tip-amt").forEach(function (x) { x.disabled = +x.value > most; });
      }
      b.querySelectorAll("[data-room]").forEach(function (i) {
        var top = Math.max(0, Math.min(have, +i.getAttribute("data-room"))), go = i.form && i.form.querySelector("button[type=submit]");
        i.max = top;
        if (top && +i.value > top) i.value = top; // 填着的比现在有的还多
        if (go) go.disabled = !top;
        say("most", top);
      });
    });
  });

  // 按键盘点的按钮（收藏、表情、投票……）换掉以后，光标还在新的那个上，不会掉回页面最前面。
  var wasOn = "";
  function sameButton(b) {
    var f = b.form;
    return [b.tagName, b.name, b.value, b.getAttribute("href"), b.getAttribute("hx-get"), f && f.getAttribute("action")].join("|");
  }
  document.addEventListener("htmx:beforeSwap", function (e) {
    var a = document.activeElement, t = e.detail.target;
    wasOn = t && a && !a.id && t.contains(a) && /^(BUTTON|A)$/.test(a.tagName) ? sameButton(a) : "";
  });
  document.addEventListener("htmx:afterSettle", function () {
    if (!wasOn || document.activeElement && document.activeElement !== document.body) { wasOn = ""; return; }
    Array.prototype.some.call(document.querySelectorAll("button, a[href]"), function (b) {
      if (sameButton(b) !== wasOn) return false;
      b.focus({ preventScroll: true });
      return true;
    });
    wasOn = "";
  });

  // 不刷新页面的操作（回帖、评论、表情、收藏……）没成功时说一声：断网、太快了、站点在维护，页面上本来什么都看不到。
  var failBox = $("#req-err"), failTimer = 0;
  function reqFailed(text) {
    clearTimeout(failTimer);
    failBox.hidden = !text;
    failBox.textContent = text || "";
    if (text) failTimer = setTimeout(function () { reqFailed(""); }, 8000);
  }
  if (failBox) {
    // 页面自己隔一会儿去问的（新通知、升级进度）不算：没人在等它。
    var say = function (e, k) {
      var c = e.detail.requestConfig, ev = c && c.triggeringEvent;
      if (c && c.verb === "get" && !(ev && /^(click|submit|input|change|toggle)$/.test(ev.type))) return;
      reqFailed(failBox.getAttribute("data-" + k));
    };
    // 点了链接正要走，没回来的请求会断掉，Safari 把它当成网断了：不是断网，不说。
    var leaving = 0;
    window.addEventListener("beforeunload", function () { leaving = Date.now(); });
    document.addEventListener("htmx:sendError", function (e) { if (Date.now() - leaving > 3000) say(e, "net"); });
    document.addEventListener("htmx:timeout", function (e) { say(e, "net"); });
    document.addEventListener("htmx:responseError", function (e) {
      var st = e.detail.xhr ? e.detail.xhr.status : 0;
      say(e, st === 429 ? "fast" : st === 502 || st === 503 || st === 504 ? "down" : st === 401 || st === 403 ? "denied" : st === 404 ? "gone" : "fail");
    });
    document.addEventListener("htmx:afterRequest", function (e) { if (e.detail.successful && !failBox.hidden) reqFailed(""); });
    failBox.addEventListener("click", function () { reqFailed(""); });
  }

  // 回帖被压下来等审核：占位卡追加进来以后，闪一下并滚到它。
  document.addEventListener("htmx:afterSwap", function (e) {
    if (!e.detail.target || e.detail.target.id !== "held-posts") return;
    var last = e.detail.target.lastElementChild;
    if (!last) return;
    last.classList.add("post-new");
    last.scrollIntoView({ block: "nearest", behavior: "smooth" });
  });

  // 新楼层追加进来以后，闪一下并滚到它（就地加载的一批新楼层都闪，滚到第一条）。
  document.addEventListener("htmx:afterSwap", function (e) {
    if (!e.detail.target || e.detail.target.id !== "posts") return;
    var posts = e.detail.target.querySelectorAll(":scope > .post");
    var fresh = [];
    if (liveCut >= 0) {
      posts.forEach(function (li) { if (floorOf(li) > liveCut) fresh.push(li); });
    } else if (posts.length) {
      fresh.push(posts[posts.length - 1]);
    }
    fresh.forEach(function (li) { li.classList.add("post-new"); });
    if (fresh[0]) fresh[0].scrollIntoView({ block: "nearest", behavior: "smooth" });
    live.show();
  });

  // 楼中楼整块换掉以后（展开、翻页、发表），刚发的评论滚到看得见的地方。
  document.addEventListener("htmx:load", function (e) {
    var el = e.detail.elt;
    if (!el.classList || !el.classList.contains("cm")) return;
    var fresh = el.querySelector(".cm-new");
    if (fresh) fresh.scrollIntoView({ block: "nearest", behavior: "smooth" });
  });

  // ---- Passkey：在账号设置里添加，在登录页用它登录 ----
  // 两步：先向服务器要一道题（JSON），交给浏览器的 navigator.credentials 让用户确认，再把结果发回去验证。
  // 二进制的字段在 JSON 里是 base64url，交给浏览器前要换成 ArrayBuffer，发回去时再换回来。
  var passkeyOK = !!(window.PublicKeyCredential && navigator.credentials && window.isSecureContext);
  var b64url = {
    dec: function (v) {
      v = v.replace(/-/g, "+").replace(/_/g, "/");
      while (v.length % 4) v += "=";
      var bin = atob(v), out = new Uint8Array(bin.length);
      for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
      return out.buffer;
    },
    enc: function (buf) {
      var u = new Uint8Array(buf), bin = "";
      for (var i = 0; i < u.length; i++) bin += String.fromCharCode(u[i]);
      return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
    }
  };
  function decodeIDs(list) {
    (list || []).forEach(function (c) { c.id = b64url.dec(c.id); });
  }
  function credentialJSON(c) {
    var r = c.response;
    var out = {
      id: c.id, rawId: b64url.enc(c.rawId), type: c.type,
      authenticatorAttachment: c.authenticatorAttachment || undefined,
      clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {},
      response: { clientDataJSON: b64url.enc(r.clientDataJSON) }
    };
    if (r.attestationObject) {
      out.response.attestationObject = b64url.enc(r.attestationObject);
      if (r.getTransports) out.response.transports = r.getTransports();
    } else {
      out.response.authenticatorData = b64url.enc(r.authenticatorData);
      out.response.signature = b64url.enc(r.signature);
      if (r.userHandle) out.response.userHandle = b64url.enc(r.userHandle);
    }
    return out;
  }
  // 发给服务器：form 为真时按表单编码，否则发 JSON。出错时抛出服务器给的说明。
  function postPasskey(url, body, form) {
    return fetch(url, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Accept": "application/json", "Content-Type": form ? "application/x-www-form-urlencoded" : "application/json" },
      body: form ? new URLSearchParams(body) : JSON.stringify(body)
    }).then(function (res) {
      return res.json().catch(function () { return {}; }).then(function (d) {
        if (!res.ok) throw new Error(d.error || res.status + " " + res.statusText);
        return d;
      });
    });
  }
  function passkeyMsg(box, el, err) {
    var name = err && err.name;
    var msg = name === "NotAllowedError" || name === "AbortError" ? box.getAttribute("data-msg-cancel")
      : name === "InvalidStateError" && box.getAttribute("data-msg-exists") ? box.getAttribute("data-msg-exists")
      : name === "SecurityError" ? box.getAttribute("data-msg-site")
      : (err && err.message) || "";
    el.textContent = msg;
    el.hidden = !msg;
  }

  var pkAdd = $("[data-passkey-add]");
  if (pkAdd) {
    if (!passkeyOK) {
      $(".pk-unsupported", pkAdd).hidden = false;
      $("button[type=submit]", pkAdd).disabled = true;
    }
    pkAdd.addEventListener("submit", function (e) {
      if (!passkeyOK) return;
      e.preventDefault();
      var st = $(".pk-status", pkAdd), btn = $("button[type=submit]", pkAdd);
      st.textContent = pkAdd.getAttribute("data-msg-wait");
      st.hidden = false;
      btn.disabled = true;
      postPasskey(pkAdd.action, new FormData(pkAdd), true)
        .then(function (d) {
          var o = d.publicKey;
          o.challenge = b64url.dec(o.challenge);
          o.user.id = b64url.dec(o.user.id);
          decodeIDs(o.excludeCredentials);
          return navigator.credentials.create({ publicKey: o });
        })
        .then(function (c) { return postPasskey(site("/settings/passkeys"), credentialJSON(c)); })
        .then(function (d) { location.href = site(d.redirect); })
        .catch(function (err) { passkeyMsg(pkAdd, st, err); btn.disabled = false; });
    });
  }

  var pkLogin = $("[data-passkey-login]");
  if (pkLogin && passkeyOK) {
    pkLogin.hidden = false;
    var pkBtn = $(".pk-btn", pkLogin), pkSt = $(".pk-status", pkLogin);
    pkBtn.addEventListener("click", function () {
      pkSt.textContent = pkLogin.getAttribute("data-msg-wait");
      pkSt.hidden = false;
      pkBtn.disabled = true;
      postPasskey(site("/login/passkey/options"), { next: pkLogin.getAttribute("data-next") || "/" }, true)
        .then(function (d) {
          var o = d.publicKey;
          o.challenge = b64url.dec(o.challenge);
          decodeIDs(o.allowCredentials);
          return navigator.credentials.get({ publicKey: o });
        })
        .then(function (c) { return postPasskey(site("/login/passkey"), credentialJSON(c)); })
        .then(function (d) { location.href = site(d.redirect || "/"); })
        .catch(function (err) { passkeyMsg(pkLogin, pkSt, err); pkBtn.disabled = false; });
    });
  }

  // ---- 装到桌面、推送 ----
  // 后台脚本（sw.js）只在开推送、或者从桌面图标打开时才装，平时看帖的人用不着它。
  var installed = navigator.standalone === true || !!(window.matchMedia && matchMedia("(display-mode: standalone)").matches);
  function sw() {
    return navigator.serviceWorker.register(site("/sw.js?lang=" + document.documentElement.lang), { scope: site("/") }).then(function () { return navigator.serviceWorker.ready; });
  }
  if (installed && "serviceWorker" in navigator) sw().catch(function () { /* 没有它也能用 */ });
  // 装到桌面的，图标上的数字跟着铃铛和信封走。
  if (installed && navigator.setAppBadge) (function () {
    var last = -1;
    function count() {
      var n = 0;
      document.querySelectorAll(".bell-count").forEach(function (x) { n += parseInt(x.textContent, 10) || 0; });
      if (n === last) return;
      last = n;
      (n ? navigator.setAppBadge(n) : navigator.clearAppBadge()).catch(function () { });
    }
    count();
    document.addEventListener("htmx:afterSettle", count);
  })();
  (function () {
    var box = $("[data-push]");
    if (!box) return;
    var ios = /iP(hone|ad|od)/.test(navigator.userAgent) || (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);
    var state = $(".push-state", box), sub = null;
    var btn = function (k) { return $("[data-push-do=" + k + "]", box); };
    var say = function (t) { state.textContent = box.getAttribute("data-t-" + t) || t; };
    function show(k, err) {
      box.setAttribute("data-state", k);
      say(err || k);
      btn("on").hidden = k !== "off";
      btn("off").hidden = btn("test").hidden = k !== "on";
    }
    function post(what, s) {
      return fetch(site("/push/" + what), { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(s) })
        .then(function (r) { return r.json(); })
        .then(function (d) { if (!d.ok) throw { say: d.error }; return d; });
    }
    var key = b64url.dec(box.getAttribute("data-push"));
    // 数据库换过、密钥变了的，以前开的那个用不了，要重新开。
    function same(s) {
      var k = s.options && s.options.applicationServerKey;
      return !k || b64url.enc(k) === box.getAttribute("data-push");
    }
    if (!window.isSecureContext) { show("http"); return; }
    if (!("serviceWorker" in navigator) || !window.PushManager || !window.Notification) { show(ios && !installed ? "ios" : "none"); return; }
    if (Notification.permission === "denied") { show("denied"); return; }
    say("wait");
    navigator.serviceWorker.getRegistration(site("/")).then(function (reg) { return reg ? reg.pushManager.getSubscription() : null; }).then(function (s) {
      if (!s || !same(s)) return show("off");
      sub = s;
      return post("check", s).then(function (d) { show(d.on ? "on" : "off"); });
    }).catch(function () { show("off"); });
    function busy(b) { box.querySelectorAll("button").forEach(function (x) { x.disabled = b; }); }
    btn("on").addEventListener("click", function () {
      busy(true);
      say("wait");
      Notification.requestPermission().then(function (p) {
        if (p !== "granted") { show(p === "denied" ? "denied" : "off"); return; }
        return sw().then(function (reg) {
          return reg.pushManager.getSubscription().then(function (s) {
            if (s && same(s)) return s;
            return Promise.resolve(s && s.unsubscribe()).then(function () {
              return reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key }).catch(function (e) { throw { say: e.name === "AbortError" ? "blocked" : "fail" }; });
            });
          });
        }).then(function (s) { sub = s; return post("on", s); }).then(function () { show("on"); });
      }).catch(function (e) { show("off", e.say || "fail"); }).then(function () { busy(false); });
    });
    btn("off").addEventListener("click", function () {
      busy(true);
      post("off", sub).then(function () { return sub.unsubscribe(); }).then(function () { sub = null; show("off"); })
        .catch(function (e) { say(e.say || "fail"); }).then(function () { busy(false); });
    });
    btn("test").addEventListener("click", function () {
      busy(true);
      post("test", sub).then(function () { say("sent"); }).catch(function (e) { say(e.say || "fail"); }).then(function () { busy(false); });
    });
  })();
  (function () {
    var b = $("[data-install]"), ask = null;
    if (!b) return;
    if (installed) { $("#install").hidden = true; return; }
    window.addEventListener("beforeinstallprompt", function (e) { e.preventDefault(); ask = e; b.hidden = false; });
    b.addEventListener("click", function () { if (ask) { ask.prompt(); ask = null; b.hidden = true; } });
  })();

  // ---- 私信对话页 ----
  // 新消息（自己发的、推送来了去取的）追加在后面，"更早的消息"插在前面。每次换完整理一遍：去掉重复的
  // （发送和推送可能同时取到同一条），乱了序时按 ID 排好；日子分隔线和时间换成访客自己的时区；
  // 同一个人五分钟内接着说的贴在一起。尽量不挪动已有的消息（里面可能有视频，挪动会重新加载）。
  var dmList = $("[data-dm-list]");
  if (dmList) (function () {
    var box = dmList.closest("[data-dm-scroll]");
    var pad2 = function (n) { return (n < 10 ? "0" : "") + n; };
    var dayKey = function (d) { return d.getFullYear() + "-" + pad2(d.getMonth() + 1) + "-" + pad2(d.getDate()); };
    var lang = document.documentElement.lang || undefined;
    var midOf = function (li) { return parseInt(li.getAttribute("data-mid"), 10) || 0; };
    function dayLabel(d) {
      var now = new Date(), yest = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1);
      if (dayKey(d) === dayKey(now)) return dmList.getAttribute("data-today");
      if (dayKey(d) === dayKey(yest)) return dmList.getAttribute("data-yesterday");
      var o = { month: "long", day: "numeric", weekday: "short" };
      if (d.getFullYear() !== now.getFullYear()) o.year = "numeric";
      return d.toLocaleDateString(lang, o);
    }
    function lastMid() {
      var n = parseInt(dmList.getAttribute("data-dm-after"), 10) || 0;
      dmList.querySelectorAll(":scope > .dm-msg").forEach(function (li) { n = Math.max(n, midOf(li)); });
      return n;
    }
    function tidy() {
      var seen = {}, msgs = [];
      dmList.querySelectorAll(":scope > .dm-msg").forEach(function (li) {
        var id = midOf(li);
        if (seen[id]) li.remove(); else { seen[id] = true; msgs.push(li); }
      });
      var sorted = msgs.every(function (li, i) { return i === 0 || midOf(msgs[i - 1]) < midOf(li); });
      if (!sorted) {
        msgs.sort(function (a, b) { return midOf(a) - midOf(b); });
        msgs.forEach(function (li) { dmList.appendChild(li); });
      }
      dmList.querySelectorAll(":scope > .dm-day").forEach(function (li) { li.remove(); });
      var prev = null, prevDay = "", prevT = 0;
      msgs.forEach(function (li) {
        var tm = li.querySelector(".dm-time"), d = tm ? new Date(tm.getAttribute("datetime")) : null;
        var t = d && !isNaN(d) ? d.getTime() : 0, key = t ? dayKey(d) : prevDay;
        if (t) tm.textContent = pad2(d.getHours()) + ":" + pad2(d.getMinutes());
        if (t && key !== prevDay) {
          var sep = document.createElement("li"), span = document.createElement("span");
          sep.className = "dm-day";
          span.textContent = dayLabel(d);
          sep.appendChild(span);
          dmList.insertBefore(sep, li);
        }
        li.classList.toggle("dm-cont", !!prev && key === prevDay && prev.getAttribute("data-from") === li.getAttribute("data-from") && t - prevT < 300000);
        prev = li; prevDay = key; prevT = t;
      });
    }
    var toBottom = function () { if (box) box.scrollTop = box.scrollHeight; };
    var atBottom = function () { return !box || box.scrollHeight - box.scrollTop - box.clientHeight < 80; };

    tidy();
    var hashed = location.hash && document.getElementById(location.hash.slice(1));
    if (hashed && dmList.contains(hashed)) hashed.scrollIntoView({ block: "center" }); else toBottom();
    // 图片加载出来以后高度变了：还没往上翻过时再贴到底。
    var touched = false;
    if (box) box.addEventListener("scroll", function () { if (!atBottom()) touched = true; }, { passive: true });
    window.addEventListener("load", function () { if (!touched && !hashed) toBottom(); });

    // 取新消息、发消息时带上页面上最新一条的 ID。
    document.addEventListener("htmx:configRequest", function (e) {
      var elt = e.detail.elt;
      if (elt === dmList || (elt.classList && elt.classList.contains("dm-compose"))) e.detail.parameters.after = lastMid();
    });
    var st = null;
    document.addEventListener("htmx:beforeSwap", function (e) {
      var t = e.detail.target;
      if (!t || !e.detail.shouldSwap || !dmList.contains(t) && t !== dmList) return;
      var elt = e.detail.requestConfig && e.detail.requestConfig.elt;
      st = { older: t !== dmList, h: box ? box.scrollHeight : 0, top: box ? box.scrollTop : 0, near: atBottom(), mine: !!(elt && elt.classList && elt.classList.contains("dm-compose")) };
    });
    document.addEventListener("htmx:afterSwap", function () {
      if (!st) return;
      var s = st;
      st = null;
      tidy();
      if (!box) return;
      // 往前翻：保持原来看着的位置；收到新的：本来就在底下（或者是自己发的）时贴到底。
      if (s.older) box.scrollTop = s.top + (box.scrollHeight - s.h);
      else if (s.near || s.mine) toBottom();
    });
  })();

  // 时间的悬停提示换成访客自己时区的时间（服务器存的是 UTC）。
  function localTimes(root) {
    (root || document).querySelectorAll("time[datetime]").forEach(function (el) {
      var d = new Date(el.getAttribute("datetime"));
      if (!isNaN(d)) el.title = d.toLocaleString(document.documentElement.lang || undefined, { dateStyle: "medium", timeStyle: "short" });
    });
  }
  document.addEventListener("htmx:load", function (e) { localTimes(e.detail.elt); });
  localTimes();

  // 只读的链接框（管理员生成的重置密码链接、邀请链接）：点一下全选，方便复制。
  document.addEventListener("focusin", function (e) {
    if (e.target.matches && e.target.matches("[data-select]")) e.target.select();
  });

  // 复制按钮：data-copy-text 是要复制的字，data-copy 指向一个输入框（复制它的内容）。
  // 浏览器不让用剪贴板（不是 HTTPS 也不是 localhost）时按钮一直藏着，手动选中复制。
  function showCopyButtons(root) {
    if (!navigator.clipboard || !window.isSecureContext) return;
    (root || document).querySelectorAll("[data-copy],[data-copy-text]").forEach(function (b) { b.hidden = false; });
  }
  showCopyButtons();
  document.addEventListener("htmx:load", function (e) { showCopyButtons(e.detail.elt); });

  // 长文章的目录：1 楼有三个以上的小标题时，在右栏列出来，读到哪一节哪一节亮着。
  var toc = [];
  function showTOC() {
    var nav = $("[data-toc]"), body = $(".posts-op .post-body");
    toc = [];
    if (!nav) return;
    var list = $("ol", nav), heads = body ? body.querySelectorAll("h1, h2, h3") : [];
    list.textContent = "";
    nav.hidden = heads.length < 3;
    if (nav.hidden) return;
    heads.forEach(function (h, i) {
      h.id = h.id || "sec-" + (i + 1);
      var li = document.createElement("li"), a = document.createElement("a");
      a.href = "#" + h.id;
      a.textContent = h.textContent.trim();
      if (h.tagName === "H3") li.className = "sub";
      li.appendChild(a);
      list.appendChild(li);
      toc.push({ head: h, link: a });
    });
    markTOC();
  }
  function markTOC() {
    if (!toc.length) return;
    var line = parseFloat(getComputedStyle(toc[0].head).scrollMarginTop) + 8 || 90, now = 0;
    toc.forEach(function (x, i) { if (x.head.getBoundingClientRect().top <= line) now = i; });
    toc.forEach(function (x, i) {
      if (i === now) x.link.setAttribute("aria-current", "true"); else x.link.removeAttribute("aria-current");
    });
    var nav = $("[data-toc] ol"), a = toc[now].link; // 目录自己有滚动条时跟着走
    if (a.offsetTop < nav.scrollTop || a.offsetTop + a.offsetHeight > nav.scrollTop + nav.clientHeight) nav.scrollTop = a.offsetTop - 40;
  }
  var tocTick = false;
  window.addEventListener("scroll", function () {
    if (tocTick || !toc.length) return;
    tocTick = true;
    requestAnimationFrame(function () { tocTick = false; markTOC(); });
  }, { passive: true });
  showTOC();
  document.addEventListener("htmx:afterSwap", showTOC);
  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("button[data-copy],button[data-copy-text]");
    if (!b) return;
    var text = b.getAttribute("data-copy-text");
    if (text === null) {
      var src = $(b.getAttribute("data-copy"));
      text = src ? src.value : "";
    }
    if (!text) return;
    navigator.clipboard.writeText(text).then(function () {
      b.classList.add("copied");
      clearTimeout(b._copied);
      b._copied = setTimeout(function () { b.classList.remove("copied"); }, 1600);
    });
  });

  // "用默认文本起稿"（后台的隐私政策、用户协议）：输入框空着才显示，点了把自带的文本填进去，接着改。
  document.querySelectorAll("button[data-fill]").forEach(function (b) {
    var t = $(b.getAttribute("data-fill"));
    if (!t) return;
    var sync = function () { b.hidden = t.value.trim() !== ""; };
    sync();
    t.addEventListener("input", sync);
    b.addEventListener("click", function () {
      if (t.value.trim() !== "") return;
      t.value = b.getAttribute("data-fill-text") || "";
      grow(t);
      sync();
      t.focus();
      t.setSelectionRange(0, 0);
      t.scrollTop = 0;
    });
  });

  document.querySelectorAll("textarea").forEach(function (t) { if (t.value) grow(t); });

  // 后台的敏感词表：标题旁边的个数跟着输入变。和保存时一样，空行、# 开头的行、重复的词不算
  // （重复只按大小写和空白粗略地比，全角半角、中间的标点不同的，保存以后才去掉）。
  document.querySelectorAll("[data-word-count]").forEach(function (n) {
    var t = $(n.getAttribute("data-word-count"));
    if (!t) return;
    t.addEventListener("input", function () {
      var seen = {}, c = 0, sel = n.getAttribute("data-word-count"), from = $('[data-word-first="' + sel + '"]'), to = $('[data-word-to="' + sel + '"]');
      if (from) from.textContent = "";
      if (to) to.textContent = "";
      t.value.split("\n").forEach(function (line) {
        var all = line.trim(), w = all, at = t.name === "replace" ? all.indexOf("=") : -1;
        if (!w || w.charAt(0) === "#") return;
        if (at >= 0) w = w.slice(0, at);
        w = w.replace(/\s+/g, " ").trim();
        if (!w || seen[w.toLowerCase()]) return;
        // 图上画的是第一个词，替换的还有换成什么（没写就是一个字一个"＊"，和 forum.WordSub.Shown 一样）
        if (!c && from) from.textContent = w;
        if (!c && to) to.textContent = at >= 0 && all.slice(at + 1).replace(/\s+/g, " ").trim() || "＊".repeat(Array.from(w).length);
        seen[w.toLowerCase()] = true;
        c++;
      });
      n.textContent = c === 0 ? n.getAttribute("data-zero") : c === 1 ? n.getAttribute("data-one") : n.getAttribute("data-many").replace("%d", c);
    });
  });

  // 缪斯风格首页状态栏上的时钟：换成访客本地的时间，一秒走一下。
  var clock = $("[data-clock]");
  if (clock) {
    var pad = function (n) { return (n < 10 ? "0" : "") + n; };
    var tick = function () {
      var now = new Date();
      clock.textContent = now.getFullYear() + "/" + pad(now.getMonth() + 1) + "/" + pad(now.getDate()) + " " + pad(now.getHours()) + ":" + pad(now.getMinutes()) + ":" + pad(now.getSeconds());
    };
    tick();
    setInterval(tick, 1000);
  }

  // ---- 手机号登录 ----
  // 要跳转的表单只交一次。连点两下时，第一下其实已经办好了，浏览器却只显示第二下的结果：注册说"用户名有人用了"、
  // 改密码被退回登录页，加悬赏、给人加星砂会算两次。由 htmx 提交的有自己的一套（hx-sync），不归这里管。
  // [data-once] 是要等一阵的，按钮马上变样；别的过半秒还没跳走才变。[data-many] 是交完还留在这一页的（下载文件），不拦。
  // 后退回到这一页、等了很久没反应时恢复。
  function onceForm(f) {
    if (!f.hasAttribute || f.hasAttribute("data-many")) return false;
    if (f.hasAttribute("data-once")) return true;
    return (f.getAttribute("method") || "").toLowerCase() === "post" && !f.hasAttribute("hx-post") && !f.hasAttribute("target");
  }
  function sentForm(f, on) {
    clearTimeout(f._sentSoon);
    f.toggleAttribute("data-sent", on);
    if (on && !f.hasAttribute("data-once")) f._sentSoon = setTimeout(function () { sentLook(f, true); }, 500);
    else sentLook(f, on);
  }
  function sentLook(f, on) {
    f.querySelectorAll("button[type=submit]").forEach(function (b) {
      b.classList.toggle("busy", on);
      if (!b.hasAttribute("data-busy")) return;
      if (on) b._label = b.textContent;
      if (on || b._label) b.textContent = on ? b.getAttribute("data-busy") : b._label; // 要等一会儿的按钮说在做什么
    });
  }
  document.addEventListener("submit", function (e) {
    var f = e.target;
    if (!onceForm(f)) return;
    if (f.hasAttribute("data-sent")) { e.preventDefault(); return; }
    sentForm(f, true);
    setTimeout(function () { if (e.defaultPrevented) sentForm(f, false); }, 0); // 人机验证没做完，被别处拦下了
    setTimeout(function () { sentForm(f, false); }, 20000);
  });
  // 连点"下注"：第一下很快回来，卡片换成了"加注"，第二下正好点在上面，又押一笔。同一个竞猜 1 秒里只收一次。
  var lastBet = {};
  document.addEventListener("submit", function (e) {
    if (!e.target.matches || !e.target.matches(".wager-form")) return;
    var k = e.target.getAttribute("action"), now = Date.now();
    if (now - (lastBet[k] || 0) < 1000) { e.preventDefault(); e.stopImmediatePropagation(); return; }
    lastBet[k] = now;
  }, true);
  window.addEventListener("pageshow", function (e) {
    if (e.persisted) document.querySelectorAll("form[data-sent]").forEach(function (f) { sentForm(f, false); });
  });

  // "再发一条"按钮（[data-cooldown] 是还要等几秒）：数到 0 才能按。
  document.querySelectorAll("button[data-cooldown]").forEach(function (b) {
    var text = b.textContent, until = Date.now() + Number(b.getAttribute("data-cooldown")) * 1000;
    var tick = function () {
      var n = Math.ceil((until - Date.now()) / 1000);
      b.disabled = n > 0;
      b.textContent = n > 0 ? b.getAttribute("data-msg").replace("{n}", n) : text;
      if (n <= 0) clearInterval(timer);
    };
    var timer = setInterval(tick, 500);
    tick();
  });

  // ---- 人机验证 ----
  // 图形验证码（[data-captcha-pic]）：填满 5 个数字先问服务器一句对不对，不对就地换一张，
  // 不用等整张表单交上去再退回来、密码重输。交表单时服务器还会核对一遍。
  function captchaPic(root) {
    var input = $("input[name=captcha_answer]", root), img = $("img", root), tok = $("input[name=captcha_token]", root);
    var hint = $(".hint", root), again = $("[data-captcha-new]", root);
    var asked = 0;
    function say(cls, text) {
      root.classList.toggle("ok", cls === "ok");
      root.classList.toggle("bad", cls === "bad");
      hint.textContent = text;
    }
    function ask(answer) {
      var n = ++asked;
      return fetch(site("/captcha/check"), {
        method: "POST",
        credentials: "same-origin",
        body: new URLSearchParams({ token: tok.value, answer: answer, place: root.getAttribute("data-action") })
      }).then(function (res) { return res.json(); }).then(function (d) {
        if (n !== asked) return;
        if (d.token) {
          tok.value = d.token;
          img.src = site("/captcha/" + d.token);
          input.value = "";
        }
        if (d.ok) say("ok", root.getAttribute("data-msg-ok"));
        else say("bad", d.msg || "");
      }).catch(function () {}); // 问不了就算了，交表单时再核对
    }
    input.required = true;
    again.hidden = false;
    again.addEventListener("click", function () {
      ask("").then(function () { input.focus(); });
    });
    input.addEventListener("input", function (e) {
      if (e.isComposing) return;
      // 中文输入法会打出全角的数字。
      var v = input.value.replace(/[０-９]/g, function (c) { return String.fromCharCode(c.charCodeAt(0) - 0xfee0); }).replace(/\D/g, "").slice(0, 5);
      if (v !== input.value) input.value = v;
      if (v.length === 5) ask(v);
      else { asked++; say("", ""); }
    });
  }
  document.querySelectorAll("[data-captcha-pic]").forEach(captchaPic);

  // 后台批量处理：全选这一页；勾了几个，按钮上（用户管理是按钮前面）写几个。
  document.querySelectorAll("form.mg").forEach(function (form) {
    var all = form.querySelector("[data-pick-all]");
    var go = form.querySelector(".mg-act button, [data-pick-go]"), num = form.querySelector("[data-pick-n]");
    if (!all || !go) return;
    var gos = form.querySelectorAll(".mg-act button"); // 回收站里有两个：恢复、彻底删除
    var word = go.textContent;
    var boxes = Array.prototype.slice.call(form.querySelectorAll("input[name=id]:not(:disabled)"));
    var box = $("input", all);
    var sync = function () {
      var n = boxes.filter(function (b) { return b.checked; }).length;
      box.checked = n > 0 && n === boxes.length;
      box.indeterminate = n > 0 && n < boxes.length;
      go.disabled = n === 0;
      gos.forEach(function (b) { b.disabled = n === 0; });
      if (num) { num.textContent = n; num.hidden = n === 0; } else go.textContent = n ? word + " (" + n + ")" : word;
    };
    all.hidden = boxes.length === 0;
    box.addEventListener("change", function () {
      boxes.forEach(function (b) { b.checked = box.checked; });
      sync();
    });
    boxes.forEach(function (b) { b.addEventListener("change", sync); });
    window.addEventListener("pageshow", sync);
    sync();
  });

  // 数据统计的图：指到、点到一根柱子，或者用左右键，显示是哪天、多少。图本身是服务器画好的。
  function chartShow(col) {
    var svg = col.ownerSVGElement, plot = svg.parentNode, tip = plot.querySelector(".chart-tip");
    if (!tip) {
      // 有浮层就不用浏览器自己的提示了，不然会叠两个
      svg.querySelectorAll("title").forEach(function (t) { t.remove(); });
      tip = document.createElement("div");
      tip.className = "chart-tip";
      tip.setAttribute("aria-live", "polite");
      tip.appendChild(document.createElement("b"));
      tip.appendChild(document.createElement("span"));
      plot.appendChild(tip);
    }
    svg.querySelectorAll(".is-on").forEach(function (c) { if (c !== col) c.classList.remove("is-on"); });
    col.classList.add("is-on");
    tip.firstChild.textContent = col.getAttribute("data-val");
    tip.lastChild.textContent = col.getAttribute("data-when");
    tip.hidden = false;
    // 放在柱子的旁边，不挡住它；左右都不出图
    var mid = plot.clientWidth * parseFloat(col.getAttribute("data-mid")) / 100, w = tip.offsetWidth;
    var left = mid + 14 + w > plot.clientWidth ? mid - 14 - w : mid + 14;
    tip.style.left = Math.max(0, Math.min(left, plot.clientWidth - w)) + "px";
  }
  function chartHide(svg) {
    var tip = svg.parentNode.querySelector(".chart-tip");
    if (tip) tip.hidden = true;
    svg.querySelectorAll(".is-on").forEach(function (c) { c.classList.remove("is-on"); });
  }
  if (document.querySelector("[data-chart]")) {
    document.addEventListener("pointerover", function (e) {
      var col = e.target.closest && e.target.closest(".chart-col");
      document.querySelectorAll("[data-chart]").forEach(function (svg) {
        if (col && svg.contains(col)) chartShow(col);
        else if (!svg.contains(e.target) && svg !== document.activeElement) chartHide(svg);
      });
    });
    document.addEventListener("focusin", function (e) {
      if (!e.target.matches || !e.target.matches("[data-chart]") || e.target.querySelector(".is-on")) return;
      var cols = e.target.querySelectorAll(".chart-col");
      if (cols.length) chartShow(cols[cols.length - 1]);
    });
    document.addEventListener("focusout", function (e) {
      if (e.target.matches && e.target.matches("[data-chart]")) chartHide(e.target);
    });
    document.addEventListener("keydown", function (e) {
      var svg = e.target;
      if (!svg.matches || !svg.matches("[data-chart]")) return;
      if (e.key === "Escape") return chartHide(svg);
      var cols = Array.prototype.slice.call(svg.querySelectorAll(".chart-col"));
      var at = cols.indexOf(svg.querySelector(".is-on"));
      var to = { ArrowLeft: at < 0 ? cols.length - 1 : at - 1, ArrowRight: at + 1, Home: 0, End: cols.length - 1 }[e.key];
      if (to === undefined) return;
      e.preventDefault();
      if (cols[to]) chartShow(cols[to]);
    });
  }

  // Cloudflare Turnstile：要验证的页面最后加载它的脚本（显式渲染），加载完调用 window.ssTurnstile，把每个 [data-captcha]
  // 渲染成验证框。验证过了它往表单里加一个隐藏的令牌输入框，跟着表单交给服务器核对。
  // 加载不出来时，备着图形验证码的换成图，没备着的说一声。
  var captchas = document.querySelectorAll("[data-captcha]");
  function captchaNote(box, text) {
    var p = $(".captcha-wait", box);
    if (!p) return;
    p.textContent = text;
    p.hidden = !text;
  }
  function captchaSwap(box, say) {
    var field = box.closest(".captcha-field"), alt = field && $("template[data-captcha-alt]", field);
    if (!alt) return null;
    var btn = $("[data-captcha-swap]", field), msg = btn.getAttribute("data-msg");
    if (window.turnstile && box.getAttribute("data-widget")) window.turnstile.remove(box.getAttribute("data-widget"));
    var pic = alt.content.firstElementChild.cloneNode(true);
    box.replaceWith(pic);
    btn.remove();
    alt.remove();
    captchaPic(pic);
    if (say) $(".hint", pic).textContent = msg;
    return pic;
  }
  function captchaFailed(box) {
    if (box.isConnected && !captchaSwap(box, true)) captchaNote(box, box.getAttribute("data-msg-fail"));
  }
  if (captchas.length) {
    captchas.forEach(function (box) {
      captchaNote(box, $(".captcha-wait", box) ? $(".captcha-wait", box).textContent : ""); // "正在加载"
      var btn = $("[data-captcha-swap]", box.closest(".captcha-field"));
      if (btn) {
        btn.hidden = false;
        btn.addEventListener("click", function () {
          var pic = captchaSwap(box, false);
          if (pic) $("input[name=captcha_answer]", pic).focus();
        });
      }
      // 过了一阵还没出来：多半是连不上 Cloudflare，或者被拦广告的插件挡了。
      setTimeout(function () {
        if (!box.hasAttribute("data-rendered")) captchaFailed(box);
      }, 10000);
    });
    var cf = document.querySelector("script[src^='https://challenges.cloudflare.com/']");
    if (cf) cf.addEventListener("error", function () { captchas.forEach(captchaFailed); });
    // 还没过验证就点了提交：拦下来提醒一句，不然服务器也是退回来，密码还得重输一遍。
    document.addEventListener("submit", function (e) {
      var box = e.target.querySelector && e.target.querySelector("[data-captcha][data-rendered]");
      if (!box || !window.turnstile) return;
      if (window.turnstile.getResponse(box.getAttribute("data-widget") || undefined)) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      captchaNote(box, box.getAttribute("data-msg-todo"));
    }, true);
  }
  window.ssTurnstile = function () {
    var mode = document.documentElement.getAttribute("data-mode");
    captchas.forEach(function (box) {
      if (box.hasAttribute("data-rendered") || !box.isConnected) return;
      box.setAttribute("data-rendered", "");
      captchaNote(box, "");
      var id = window.turnstile.render(box, {
        sitekey: box.getAttribute("data-captcha"),
        action: box.getAttribute("data-action"),
        language: box.getAttribute("data-lang") || "auto",
        theme: mode === "dark" || mode === "light" ? mode : "auto",
        callback: function () { captchaNote(box, ""); },
        "error-callback": function () { captchaFailed(box); }
      });
      if (id) box.setAttribute("data-widget", id);
    });
  };

  // ---- 星图：每天的图拼满、滑到了才下载、一块块升上来、快到底时接着取 ----
  // 一次只下载看得见的和下面一屏的图。
  // 自动接着取几批就停下，等人点"再看一些"：不然页脚永远够不着，流量也没个头。
  (function () {
    var box = $("#pics"), more = $("#pics-more");
    if (!box || !more) return;
    var list = function (el, sel) { return Array.prototype.slice.call(el.querySelectorAll(sel)); };
    var tiles = function () { return list(box, ".pic"); };
    var pic = function (t) { return t.querySelector(".pic-img[data-src]"); };
    var url = function (src) { return src.charAt(0) === "/" ? site(src) : src; };
    // 大格子用大一号的图；手机上的大格子也不宽，小的够清楚；开了省流量模式的全用小的
    var src = function (t) {
      var img = pic(t), wide = t.offsetWidth > 320 && !(navigator.connection || {}).saveData;
      var big = wide && t.classList.contains("big") && img.getAttribute("data-big");
      return url(big || img.getAttribute("data-src"));
    };
    var load = function (t) {
      var img = pic(t);
      if (!img || img.src) return;
      var done = function () { img.classList.add("ready"); };
      img.addEventListener("load", done);
      img.addEventListener("error", done);
      img.src = src(t);
    };
    if (!window.IntersectionObserver || !window.fetch || !window.CSS || !CSS.supports("width", "1cqw")) {
      tiles().forEach(function (t) { pic(t).loading = "lazy"; load(t); });
      return;
    }

    var AUTO = 4, left = AUTO, busy = false, n = 0;
    var num = function (name) { return parseFloat(getComputedStyle(box.querySelector(".pics")).getPropertyValue(name)) || 0; };

    // 拼图：两格高算一条，一条里从左到右排几组，刚好排满 n 格宽，所以整块没有洞。一组是下面的一种：
    //   大 2×2；高 1×2；叠 上下两张小的；宽 上下两张 2×1 的；混 上面一张 2×1，下面两张小的
    // 每条用哪几组、哪张图放哪格，挑裁掉最少的；从后往前算，最后一条也能刚好排满。
    var KIND = { big: [2, 1], tall: [1, 1], pair: [1, 2], wide: [2, 2], mix: [2, 3] }; // [占几格宽, 用几张]
    var mixes = {}; // 列数 -> 所有的搭配
    function combos(n) {
      if (mixes[n]) return mixes[n];
      var out = [], names = Object.keys(KIND);
      (function go(at, room, c, k) {
        if (at === names.length) { if (k) out.push({ c: c, k: k, room: room }); return; }
        var kd = KIND[names[at]];
        for (var i = 0; i * kd[0] <= room; i++) go(at + 1, room - i * kd[0], c.concat(i), k + i * kd[1]);
      })(0, n, [], 0);
      return (mixes[n] = out);
    }
    var lost = function (r, want) { return 1 - Math.min(r / want, want / r); }; // 裁掉多少
    // 把从 at 开始的 c.k 张分到 c 的格子里：最高的放高格，最扁的放宽格，剩下的里挑合适的放大格
    function deal(ps, at, c, cell) {
      var big = c.c[0], tall = c.c[1], wide = c.c[3] * 2 + c.c[4];
      var by = ps.slice(at, at + c.k).sort(function (a, b) { return a.r - b.r || a.i - b.i; });
      var out = { tall: by.splice(0, tall), wide: wide ? by.splice(-wide) : [], cost: 0 };
      var bad = function (p) { return lost(p.r, cell) * .8 + (p.big ? 0 : .9) + (p.i - at) * .02; };
      by.sort(function (a, b) { return bad(a) - bad(b); });
      out.big = by.splice(0, big);
      out.small = by;
      out.big.forEach(function (p) { out.cost += lost(p.r, cell) * 1.8 + (p.big ? 0 : .9); });
      out.tall.forEach(function (p) { out.cost += lost(p.r, cell / 2) * 1.15; });
      out.wide.forEach(function (p) { out.cost += lost(p.r, cell * 2) * 1.4 + .1; });
      out.small.forEach(function (p) { out.cost += lost(p.r, cell); });
      return out;
    }
    function pack(grid) {
      var ts = list(grid, ".pic"), m = ts.length, cell = 1 / (num("--shape") || num("--c") || 1), all = combos(n), best = [], i; // 标题写在图下面的（简约），图比格子扁，另外给 --shape
      var ps = ts.map(function (t, i) {
        var img = pic(t);
        return { t: t, i: i, r: img.getAttribute("width") / img.getAttribute("height"), big: !!img.getAttribute("data-big") };
      });
      best[m] = { sum: 0 };
      for (i = m - 1; i >= 0; i--) {
        all.forEach(function (c) {
          if (i + c.k > m || (c.room && i + c.k < m)) return; // 只有最后一条可以不满
          var d = deal(ps, i, c, cell);
          var sum = d.cost + best[i + c.k].sum + c.room * 1.5 + Math.pow(c.k - n - 1, 2) * .08 + (c.c[0] ? 0 : i ? .35 : 1.2);
          if (!best[i] || sum < best[i].sum) best[i] = { sum: sum, c: c, d: d };
        });
      }
      var band = 0;
      var put = function (p, row, col, h, w) {
        p.t.style.gridArea = row + " / " + col + " / span " + h + " / span " + w;
        p.t.classList.toggle("big", h === 2 && w === 2);
        p.t.firstElementChild.firstElementChild.style.backgroundColor = p.t.getAttribute("data-tone");
      };
      var said = {};
      for (i = 0; i < m; i += best[i].c.k, band++) {
        var b = best[i], row = band * 2 + 1, col = 1, groups = [];
        ["big", "wide", "mix", "tall", "pair"].forEach(function (name) {
          for (var k = b.c.c[Object.keys(KIND).indexOf(name)]; k > 0; k--) groups.push(name);
        });
        // 大图一条在左、一条在右、一条在中间
        if (band % 3 === 1) groups.reverse();
        if (band % 3 === 2 && groups.length > 2) groups.unshift(groups.pop());
        ["big", "tall", "wide", "small"].forEach(function (k) { b.d[k].sort(function (x, y) { return x.i - y.i; }); });
        groups.forEach(function (g) {
          if (g === "big") put(b.d.big.shift(), row, col, 2, 2);
          else if (g === "tall") put(b.d.tall.shift(), row, col, 2, 1);
          else if (g === "pair") { put(b.d.small.shift(), row, col, 1, 1); put(b.d.small.shift(), row + 1, col, 1, 1); }
          else {
            put(b.d.wide.shift(), row, col, 1, 2);
            if (g === "wide") put(b.d.wide.shift(), row + 1, col, 1, 2);
            else { put(b.d.small.shift(), row + 1, col, 1, 1); put(b.d.small.shift(), row + 1, col + 1, 1, 1); }
          }
          col += KIND[g][0];
        });
      }
      ts.forEach(function (t) { // 同一层楼有两张大的，标题只写一次
        var big = t.classList.contains("big"), post = t.getAttribute("data-post");
        t.classList.toggle("again", big && !!said[post]);
        if (big) said[post] = true;
      });
      var told = {}; // 标题一直写着的风格（简约）：同一层楼的几张，最前面那张写
      ts.slice().sort(function (a, b) { return a.style.gridRowStart - b.style.gridRowStart || a.style.gridColumnStart - b.style.gridColumnStart; }).forEach(function (t) {
        var post = t.getAttribute("data-post");
        t.classList.toggle("same", !!told[post]);
        told[post] = true;
      });
    }
    function layout() {
      n = num("--n") || 3;
      list(box, ".pics").forEach(pack);
      tiles().forEach(function (t) { // 小格子变成大格子的，换成大一号的图
        var img = pic(t), want = t.classList.contains("big") && img.src && src(t);
        if (!want || want === url(img.getAttribute("data-src")) || img.src.slice(-want.length) === want) return;
        var im = new Image();
        im.onload = function () { img.src = want; };
        im.src = want;
      });
    }

    var near = new IntersectionObserver(function (es) {
      es.forEach(function (e) { if (e.isIntersecting) { near.unobserve(e.target); load(e.target); } });
    }, { rootMargin: "60% 0px 100% 0px" });
    var seen = new IntersectionObserver(function (es) {
      es = es.filter(function (e) { return e.isIntersecting; });
      es.sort(function (a, b) { return a.boundingClientRect.top - b.boundingClientRect.top || a.boundingClientRect.left - b.boundingClientRect.left; });
      es.forEach(function (e, i) {
        seen.unobserve(e.target);
        e.target.style.setProperty("--d", Math.min(i * 45, 270) + "ms");
        e.target.classList.add("in");
      });
    }, { rootMargin: "0px 0px -5% 0px" });
    var end = new IntersectionObserver(function (es) {
      if (es[es.length - 1].isIntersecting && left > 0) next();
    }, { rootMargin: "0px 0px 100% 0px" });
    var watch = function (ts) { ts.forEach(function (t) { near.observe(t); seen.observe(t); }); };

    function add(html) {
      var doc = new DOMParser().parseFromString(html, "text/html");
      var fresh = [], grids = [];
      list(doc, ".pics-day").forEach(function (g) {
        var ts = list(g, ".pic"), prev = box.lastElementChild, day = g.getAttribute("data-from"), to = g.getAttribute("data-to");
        if (prev && day && to === prev.getAttribute("data-to") && (day === to || day === prev.getAttribute("data-from"))) {
          list(g, ".pics-body").forEach(function (b) { prev.appendChild(document.adoptNode(b)); }); // 还是上一批最后那一段，接着放
        } else box.appendChild(document.adoptNode(g));
        fresh = fresh.concat(ts);
        ts.forEach(function (t) { if (grids.indexOf(t.parentNode) < 0) grids.push(t.parentNode); });
      });
      if (n) grids.forEach(pack);
      var bar = doc.querySelector("#pics-more");
      more.replaceChildren.apply(more, bar ? Array.prototype.slice.call(bar.childNodes) : []);
      if (window.htmx) fresh.forEach(function (t) { window.htmx.process(t); });
      return fresh;
    }
    // waits 是看大图时翻到头了，等着这一批的。
    var waits = [];
    var told = function () { waits.splice(0).forEach(function (f) { f(); }); };
    function next(then) {
      var a = more.querySelector("a");
      if (then) waits.push(then);
      if (!a) return told();
      if (busy) return;
      busy = true;
      left--;
      a.setAttribute("aria-busy", "true");
      fetch(a.href + "&part=1", { credentials: "same-origin" }).then(function (r) {
        if (!r.ok) throw new Error(r.status);
        return r.text();
      }).then(function (html) {
        watch(add(html));
        busy = false;
        end.unobserve(more); // 还在屏幕附近的话，重新看一次才会再叫
        end.observe(more);
        told();
      }).catch(function () {
        busy = false;
        left = 0; // 断网了：留着按钮，点一下整页打开
        a.removeAttribute("aria-busy");
        a.setAttribute("data-plain", "");
        told();
      });
    }

    // 点图先看大图，接着翻的是墙上的下一张；盖着"+56"的那张，接着翻的是那个帖子里更早的。
    var item = function (t) {
      var text = function (sel) { var el = t.querySelector(sel); return el ? el.textContent.trim().replace(/\s+/g, " ") : ""; };
      var who = text(".pic-by").split(" · ");
      return { el: t, pic: t.getAttribute("data-pic"), post: t.getAttribute("data-post"), src: url(t.getAttribute("data-full")), thumb: url(pic(t).getAttribute("data-src")), title: text(".pic-title"), by: who.length > 1 ? who[0] : "" }; // 个人星图的图块上只写了时间
    };
    var whole = function () {
      return {
        url: url,
        items: function () { return tiles().map(item); },
        more: function () { var a = more.querySelector("a"); return !!a && !a.hasAttribute("data-plain"); },
        load: next
      };
    };
    var chain = function (t) {
      var got = [item(t)], link = t.getAttribute("data-rest"), first = got[0].pic;
      return {
        url: url,
        origin: t,
        total: 1 + parseInt(t.getAttribute("data-rest-n"), 10),
        items: function () { return got; },
        more: function () { return !!link; },
        load: function (then) {
          fetch(site(link) + "&part=1", { credentials: "same-origin" }).then(function (r) {
            if (!r.ok) throw new Error(r.status);
            return r.text();
          }).then(function (html) {
            var doc = new DOMParser().parseFromString(html, "text/html"), a = doc.querySelector("#pics-more a");
            var fresh = list(doc, ".pic").map(item), i = first ? fresh.findIndex(function (it) { return it.pic === first; }) : -1;
            first = "";
            got = got.concat(fresh.slice(i + 1));
            link = a ? a.getAttribute("href").slice(site("").length) : "";
          }).catch(function () { link = ""; }).then(then);
        }
      };
    };
    var open = function (t, quiet) {
      if (quiet || !t.getAttribute("data-rest")) return bigWall(whole(), tiles().indexOf(t), "", quiet);
      bigWall(chain(t), 0, t.getAttribute("data-pic"));
    };
    box.addEventListener("click", function (e) {
      var a = e.target.closest(".pic-a");
      if (!a || !bigWall || e.defaultPrevented || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
      e.preventDefault();
      open(a.parentNode);
    });
    // 从帖子里退回来、按前进：大图还开着
    var reopen = function (state) {
      if (!state || !state.pic || !bigWall || $("#lightbox").open) return;
      var t = tiles().filter(function (t) { return t.getAttribute("data-pic") === state.pic; })[0];
      if (t) return open(t, true);
      // 开着大图时刷新，那张又在后面几批里：当成没开着，不然再点开别的，按后退关不掉
      history.replaceState(null, "");
      if ("scrollRestoration" in history) history.scrollRestoration = "auto";
    };
    window.addEventListener("popstate", function (e) { reopen(e.state); });

    // 个人星图上面的时间线：那个月已经在下面了就滚过去，不在的才重新打开
    var line = $("#wall");
    if (line) line.addEventListener("click", function (e) {
      var a = e.target.closest("[data-month]"), m = a && a.getAttribute("data-month");
      if (!a || e.ctrlKey || e.metaKey || e.shiftKey) return;
      var day = list(box, ".pics-day").filter(function (d) { return d.getAttribute("data-to") <= m && m <= d.getAttribute("data-from"); })[0];
      if (!day) return;
      e.preventDefault();
      day.querySelector(".pics-date").scrollIntoView({ block: "start" });
    });
    // 按版块看的那一排在手机上左右滑，正看着的那个滚到看得见的地方
    var on = $(".pics-row a.on");
    if (on && on.offsetLeft + on.offsetWidth > on.parentNode.clientWidth) on.parentNode.scrollLeft = on.offsetLeft - 60; // 选中的在右边看不见时才滑过去
    more.addEventListener("click", function (e) {
      var a = e.target.closest("a");
      if (!a || a.hasAttribute("data-plain") || e.ctrlKey || e.metaKey || e.shiftKey) return;
      e.preventDefault();
      left = AUTO;
      next();
    });

    // 版主拿掉的：这层楼的几张一起拿走，剩下的重新排。
    box.addEventListener("htmx:afterRequest", function (e) {
      var t = e.target.closest && e.target.closest(".pic");
      if (!t || !e.detail.successful) return;
      tiles().forEach(function (o) {
        if (o.getAttribute("data-post") !== t.getAttribute("data-post")) return;
        var grid = o.parentNode, day = o.closest(".pics-day");
        o.remove();
        if (grid.firstElementChild) return;
        grid.parentNode.remove();
        if (!day.querySelector(".pic")) day.remove();
      });
      if (box.querySelector(".pics")) layout();
    });

    // 点进帖子再退回来：翻过的都还在，停在原来的地方。浏览器自己留着整页时不用管，没留着时用存下来的。
    var key = "pics:" + location.pathname + location.search;
    window.addEventListener("pagehide", function () {
      var keep = box.cloneNode(true);
      keep.querySelectorAll("[style]").forEach(function (el) { el.removeAttribute("style"); });
      keep.querySelectorAll(".pic").forEach(function (t) { t.className = "pic"; });
      keep.querySelectorAll(".pic-img[data-src]").forEach(function (i) { i.className = "pic-img"; i.removeAttribute("src"); });
      try { sessionStorage.setItem(key, JSON.stringify({ html: keep.innerHTML, more: more.outerHTML, y: window.scrollY, left: left })); } catch (err) { /* 存不下就算了 */ }
    });
    var nav = window.performance && performance.getEntriesByType && performance.getEntriesByType("navigation")[0];
    var old = null;
    try { old = nav && nav.type === "back_forward" ? JSON.parse(sessionStorage.getItem(key)) : null; } catch (err) { /* 坏了当没有 */ }
    if (old) {
      box.replaceChildren();
      add(old.html + old.more);
      left = old.left;
    }
    if (!box.querySelector(".pics")) return end.observe(more);
    box.classList.add("on");
    layout();
    if (old) {
      if ("scrollRestoration" in history) history.scrollRestoration = "manual";
      window.scrollTo(0, old.y);
      var bottom = window.innerHeight;
      tiles().forEach(function (t) { if (t.getBoundingClientRect().top < bottom) t.classList.add("still", "in"); });
    }
    watch(tiles());
    end.observe(more);
    reopen(history.state);
    if (window.ResizeObserver) new ResizeObserver(function () { if (box.querySelector(".pics") && num("--n") !== n) layout(); }).observe(box);
  })();

  // 发帖框下面的"不放进星图"：正文里有图了才露出来。
  document.querySelectorAll("[data-pics-no]").forEach(function (row) {
    var ta = $(row.getAttribute("data-pics-no"));
    if (!ta) return;
    var show = function () { row.hidden = ta.value.indexOf("![") < 0 && !row.querySelector("input").checked; };
    ta.addEventListener("input", show);
    ta.form.addEventListener("reset", function () { setTimeout(show); });
    row._show = show;
    show();
  });

  // ---- 后台的充值、会员、群通知：表单旁边的预览跟着填的变 ----
  // day 是从 data-now 那一刻往后数 n 天是哪一天，写法和服务器上的 niceDate 一样。
  function day(form, n) {
    var o = { year: "numeric", month: "short", day: "numeric" }, d = new Date(+form.getAttribute("data-now") + n * 864e5), z = form.getAttribute("data-zone");
    if (z && z !== "Local") o.timeZone = z;
    try { return d.toLocaleDateString(document.documentElement.lang || "zh-CN", o); } catch (_) { return d.toLocaleDateString(); }
  }
  function whole(input) { return input && /^\d+$/.test(input.value.trim()) ? +input.value : 0; }
  function preview(sel, draw) {
    document.querySelectorAll(sel).forEach(function (form) {
      form.addEventListener("input", function () { draw(form); });
      form.addEventListener("change", function () { draw(form); });
      draw(form);
    });
  }
  preview("[data-topup-form]", function (form) {
    var a = whole(form.elements.amount), n = whole(form.elements.count), d = whole(form.elements.days), sum = $("[data-tk-sum]", form);
    var big = $("[data-tk-amount]", form);
    big.textContent = a || "0";
    big.classList.toggle("tk-long", big.textContent.length > 5);
    $("[data-tk-valid]", form).textContent = d ? form.getAttribute("data-valid").replace("%d", d) : form.getAttribute("data-forever");
    if (n) $("[data-tk-make]", form).textContent = form.getAttribute("data-make").replace("%d", n);
    sum.hidden = !(a && n);
    sum.textContent = form.getAttribute("data-sum").replace("%d", a * n);
  });
  preview("[data-topup-where]", function (form) {
    var note = $("[data-tk-note]", form);
    $("[data-tk-buy]", form).hidden = !form.elements.url.value.trim();
    note.textContent = form.elements.note.value.trim();
    note.hidden = !note.textContent;
  });
  preview("[data-vip-give]", function (form) {
    var p = form.elements.days, b = $("[data-vip-do]", form), out = $("[data-vip-until]", form), long = +form.getAttribute("data-long");
    if (!p) return;
    var n = p.value === "other" ? whole(form.elements.other) : +p.value;
    if (!out.hasAttribute("data-was")) { out.setAttribute("data-was", out.textContent); if (b) b.setAttribute("data-was", b.textContent); }
    out.textContent = !n || n > long ? out.getAttribute("data-was") : n === long ? form.getAttribute("data-forever") : form.getAttribute("data-until").replace("%s", day(form, n));
    if (b) b.textContent = n && n < long ? form.getAttribute("data-do").replace("%d", n) : b.getAttribute("data-was");
  });
  preview("[data-vip-form]", function (form) {
    var name = $("[data-vip-name]", form), about = $("[data-vip-about]", form);
    name.textContent = form.elements.name.value.trim() || name.getAttribute("data-empty");
    about.textContent = form.elements.about.value.trim();
    about.hidden = !about.textContent;
  });
  // 群通知：发哪几样，看选的是哪一套，或者自己勾的；最多露三条。
  preview("[data-hook-form]", function (form) {
    var none = $("[data-hook-none]", form), title = $("[data-hook-title]", form), set = $('[name="set"]:checked', form), n = 0;
    if (title && form.elements.name) title.textContent = form.elements.name.value.trim() || "…";
    if (!none) return;
    var es = set && set.value !== "pick" ? set.getAttribute("data-events").split(" ") : [].map.call(form.querySelectorAll('[name="event"]:checked'), function (x) { return x.value; });
    form.querySelectorAll("[data-hook-eg]").forEach(function (x) {
      x.hidden = n > 2 || es.indexOf(x.getAttribute("data-hook-eg")) < 0;
      if (!x.hidden) n++;
    });
    none.hidden = n > 0;
  });
  // 登录方式：右边登录页上的按钮，名字跟着写的变。
  preview("[data-si-form]", function (form) {
    var name = $("[data-si-name]", form);
    if (name) name.textContent = form.elements.name.value.trim() || name.getAttribute("data-empty");
  });
  // API 令牌：名字和头像跟着写的变。头像的颜色和服务器一样，按名字算（FNV-1a）。
  preview("[data-api-form]", function (form) {
    var name = form.elements.name.value.trim() || "…", h = 0x811c9dc5;
    new TextEncoder().encode(name.toLowerCase()).forEach(function (b) { h = Math.imul(h ^ b, 0x01000193); });
    form.querySelectorAll("[data-ak-name]").forEach(function (x) { x.textContent = name; });
    form.querySelectorAll("[data-ak-av]").forEach(function (x) {
      x.textContent = Array.from(name)[0].toUpperCase();
      x.className = "av av-" + (h >>> 0) % 8;
    });
  });
  // 没动过"发什么"时，选自己的程序就换成全部，选别的换回来。
  document.querySelectorAll(".hk-new").forEach(function (form) {
    var first = $('[name="set"]:checked', form), touched = false;
    form.addEventListener("change", function (e) {
      if (e.target.name === "set") touched = true;
      if (e.target.name !== "for" || touched || !first) return;
      var to = e.target.value === "json" ? $('[name="set"][value="all"]', form) : first;
      if (to.checked) return;
      to.checked = true;
      to.dispatchEvent(new Event("input", { bubbles: true }));
    });
  });
  // 充值码的卡片："抄码"直接抄走还没用的，"看谁用了"就地点开。
  document.addEventListener("click", function (e) {
    var a = e.target.closest && e.target.closest("a[data-opens],a[data-copy-from]");
    if (!a || e.ctrlKey || e.metaKey || e.shiftKey || e.button) return;
    if (a.hasAttribute("data-opens")) {
      var box = $(a.getAttribute("data-opens") + " > details");
      if (!box) return;
      e.preventDefault();
      box.open = true;
      $("summary", box).focus({ preventScroll: true });
      box.scrollIntoView({ block: "nearest", behavior: "smooth" });
      return;
    }
    if (!navigator.clipboard || !window.isSecureContext) return; // 抄不了的就下载
    e.preventDefault();
    if (a._busy) return;
    a._busy = true;
    var was = a.textContent, n = 0, got = fetch(a.href, { credentials: "same-origin" }).then(function (r) {
      if (!r.ok) throw new Error(r.status);
      return r.text();
    }).then(function (t) {
      t = t.trim();
      n = t ? t.split(/\r?\n/).length : 0;
      return t;
    });
    // Safari 只认点的那一下，等取回来再抄就不让了：先把"等一下就有"交给它。
    var put = window.ClipboardItem && navigator.clipboard.write
      ? navigator.clipboard.write([new ClipboardItem({ "text/plain": got.then(function (t) { return new Blob([t], { type: "text/plain" }); }) })]).catch(function () { return got.then(function (t) { return navigator.clipboard.writeText(t); }); })
      : got.then(function (t) { return navigator.clipboard.writeText(t); });
    put.then(function () {
      a.textContent = a.getAttribute("data-copied").replace("%d", n);
      setTimeout(function () { a.textContent = was; a._busy = false; }, 2200);
    }, function () { a._busy = false; location.href = a.href; });
  });

  // 商城后台：填着名字、价钱，选了图，"商城里看到的"马上跟着变。图只在这台设备上看，点了保存才传上去。
  document.querySelectorAll("[data-shop-form]").forEach(function (form) {
    var first = form.querySelector("[data-shop-pic] .sh-pic"), kept = first ? first.getAttribute("src") : ""; // 存着的那张
    var pic = kept, picked = form.querySelector("[data-shop-picked]"), file = form.querySelector("[data-shop-file]");
    var label = form.querySelector("[data-shop-file-name]"), was = label && label.textContent;
    function each(sel, fn) { form.querySelectorAll(sel).forEach(fn); }
    function val(n) { var i = form.elements[n]; return i ? i.value.trim() : ""; }
    function num(n, none) { var v = val(n); return v === "" || isNaN(v) ? none : +v; }
    function say(k, n) { return form.getAttribute("data-" + k).replace("%d", n); }
    function text(sel, v) { each(sel, function (e) { e.textContent = v; if (!e.hasAttribute("data-empty")) e.hidden = !v; }); }
    function draw() {
      var kind = val("kind") || form.getAttribute("data-kind"), price = num("price", 0), how = val("pic"), f = [];
      text("[data-shop-name]", val("name"));
      text("[data-shop-about]", val("about"));
      text("[data-shop-price]", price);
      each("[data-shop-paid]", function (e) { e.hidden = price <= 0; });
      each("[data-shop-free]", function (e) { e.hidden = price > 0; });
      // 和 shopFacts 一样：几天、还剩几件、每人几件、几级起，最要紧的写在图上
      var left = kind === "code" ? +form.getAttribute("data-codes") : num("stock", -1);
      if (kind === "vip") f.push(say("days", num("days", 0)));
      if (kind === "tint") f.push(say("lasts", num("days", 0)));
      if (kind === "bump") f.push(say("daily"));
      if (kind === "tint" || kind === "bump") left = 0; // 件数那一格藏着，填过的不算
      if (left > 0) f.push(say("left", left));
      if (!/^(badge|bump|tint)$/.test(kind) && num("per_user", 0) > 0) f.push(say("per", num("per_user", 0)));
      if (num("min_level", 0) > 0) f.push(say("level", num("min_level", 0)));
      text("[data-shop-chip]", f[0] || "");
      each("[data-shop-facts]", function (e) {
        e.textContent = "";
        f.slice(1).forEach(function (x) { var i = document.createElement("span"); i.textContent = x; e.appendChild(i); });
        e.hidden = f.length < 2;
      });
      each("[data-shop-art]", function (e) {
        e.classList.toggle("sh-mine", how !== "none" && !!pic);
        e.classList.toggle("sh-full", how === "full" && !!pic);
      });
      var medals = $("#shop-medals"), m = medals && medals.content.querySelector('[data-badge="' + num("badge", 0) + '"]');
      if (m) each(".sh-art.sh-badge > .sh-own, .sh-opt .sh-art.sh-badge", function (e) {
        if (e.querySelector(".sh-pic") || e.hasAttribute("data-shop-pic")) return;
        e.textContent = "";
        Array.prototype.forEach.call(m.children, function (c) { e.appendChild(c.cloneNode(true)); });
      });
    }
    // show 换成 src 这张；空的是没有图，只剩自带的图案。
    function show(src, how) {
      pic = src;
      each("[data-shop-art], [data-shop-pic]", function (e) {
        var i = e.querySelector(".sh-pic");
        if (!src) { if (i) i.remove(); return; }
        if (!i) { i = document.createElement("img"); i.className = "sh-pic"; i.alt = ""; e.insertBefore(i, e.querySelector(".sh-chip")); }
        i.src = src;
      });
      each('.sh-opt [name="pic"]', function (i) {
        if (i.value !== "none") i.closest(".sh-opt").hidden = !src;
        i.checked = i.value === how;
      });
      draw();
    }
    // 和服务器上的 upload.ShopPic 一样：裁掉四周的空白，还有百分之一以上是透明的就是图标。返回裁好的图；不是图标的返回空的。
    function iconOf(im) {
      var k = Math.min(1, 120 / Math.max(im.naturalWidth, im.naturalHeight)), c = document.createElement("canvas");
      var w = c.width = Math.max(1, Math.round(im.naturalWidth * k)), h = c.height = Math.max(1, Math.round(im.naturalHeight * k)), x, y, a, n = 0;
      var g = c.getContext("2d");
      g.drawImage(im, 0, 0, w, h);
      var d = g.getImageData(0, 0, w, h).data, x0 = w, y0 = h, x1 = -1, y1 = -1;
      for (y = 0; y < h; y++) for (x = 0; x < w; x++) if (d[(y * w + x) * 4 + 3] > 8) { x0 = Math.min(x0, x); x1 = Math.max(x1, x); y0 = Math.min(y0, y); y1 = Math.max(y1, y); }
      for (y = y0; y <= y1; y++) for (x = x0; x <= x1; x++) { a = d[(y * w + x) * 4 + 3]; if (a < 128) n++; }
      if (n * 100 < (x1 - x0 + 1) * (y1 - y0 + 1)) return "";
      var sx = x0 / k, sy = y0 / k, sw = (x1 - x0 + 1) / k, sh = (y1 - y0 + 1) / k, q = Math.min(1, 480 / Math.max(sw, sh));
      c.width = Math.max(1, Math.round(sw * q)); c.height = Math.max(1, Math.round(sh * q));
      c.getContext("2d").drawImage(im, sx, sy, sw, sh, 0, 0, c.width, c.height);
      return c.toDataURL();
    }
    form.addEventListener("input", draw);
    // 选了道具，替他填上名字、说明、价钱和几天；自己改过的不动，换到别的种类时拿掉。
    var mine = {}, blank = { name: "", about: "", price: "0", days: "30" };
    form.addEventListener("change", function (e) {
      if (e.target.name === "kind") Object.keys(blank).forEach(function (k) {
        var i = form.elements[k], v = e.target.getAttribute("data-" + k) || blank[k];
        if (i && (i.value === "" || i.value === blank[k] || i.value === mine[k])) mine[k] = i.value = v;
      });
      if (e.target.name === "pic" && file && file.files.length) picked.value = "1";
      if (e.target !== file) draw();
    });
    if (file) file.addEventListener("change", function () {
      var f = file.files[0], big = f && f.size > +file.getAttribute("data-max");
      file.setCustomValidity(big ? file.getAttribute("data-too-large") : "");
      if (big) file.reportValidity();
      label.textContent = f ? f.name : was;
      picked.value = "";
      if (!f || big) return show(kept, form.getAttribute("data-pic"));
      var r = new FileReader();
      r.onload = function () {
        var im = new Image();
        im.onload = function () {
          var icon = "";
          try { icon = iconOf(im); } catch (e) { /* 有的浏览器不让读，当照片，站长自己能改 */ }
          if (file.files[0] !== f) return; // 又换了一张
          picked.value = "1";
          show(icon || r.result, icon ? "icon" : "full");
        };
        im.src = r.result; // 浏览器认不出的，保存时由服务器说
      };
      r.readAsDataURL(f);
    });
  });

  // 后台"发通知""欢迎私信"：填的字写进右边的预览（[data-show] 是那一块的 id），顺便数写了几个字（写进 [data-len] 指的那一块）。
  // 没填时预览里是原来的占位字。
  document.querySelectorAll("[data-show], [data-len]").forEach(function (el) {
    var out = document.getElementById(el.getAttribute("data-show") || ""), n = document.getElementById(el.getAttribute("data-len") || ""), blank = out && out.getAttribute("data-blank");
    function draw() {
      var v = el.value.trim().replace(/\s+/g, " ");
      if (out) {
        out.textContent = v || blank;
        out.classList.toggle("sx-blank", !v);
      }
      if (n) n.textContent = Array.from(el.value).length + " / " + n.getAttribute("data-max");
    }
    el.addEventListener("input", draw);
    draw();
  });

  // [data-put] 的按钮把一段字放进 [data-into] 指的输入框里光标那里（"欢迎私信"的"＋ 名字"）。
  document.querySelectorAll("[data-put]").forEach(function (b) {
    var ta = document.getElementById(b.getAttribute("data-into"));
    if (!ta) return;
    ta.addEventListener("focus", function () { ta.setAttribute("data-touched", ""); });
    b.addEventListener("click", function () {
      var at = selection(ta), text = b.getAttribute("data-put"), end = at[0] + text.length;
      replaceRange(ta, at[0], at[1], text, end, end);
    });
  });

  // editor.js（发帖框的普通模式）要用的。
  window.ssApp = {
    site: site, draftSoon: draftSoon, uploadFiles: uploadFiles, uploadButtonFor: uploadButtonFor, insertQuote: insertQuote,
    editorTab: editorTab, editorPref: editorPref, editorWhy: editorWhy
  };
})();
