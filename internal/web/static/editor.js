// 沉星 · 发帖框的普通模式：像 Word 一样直接看到粗体、颜色、大小，不出现 Markdown 的符号。
//
// 帖子存的还是 Markdown。输入框（textarea）一直在表单里，只是藏起来：在这里改一下，就把内容变成 Markdown 写回去，
// 所以发表、存草稿、预览都不用改。没有这个脚本，或者浏览器太旧时，还是原来的输入框。
//
// 中间有一层"模型"，两边都通过它转：
//
//   read   把 HTML（服务器渲染的、编辑器里的、粘贴进来的）读成一块一块：一行字、标题、引用、列表、代码……
//   write  把模型写成 Markdown
//   build  把模型变成编辑器里的样子
//
// 已有的 Markdown 进普通模式时，先请服务器渲染成 HTML 再 read；为了不丢东西，马上再 write 一遍、请服务器渲染，
// 和原来的读出来一样才用普通模式，不一样（比如有表格）就留在 Markdown 模式，说一声为什么。
//
// 颜色、大小用浏览器自带的 execCommand 加，它只会写 <font color size face>，所以每种颜色、大小、特效对应一个
// 固定的值，样子由 CSS 按这个值画（app.css 里 .ve font[...]）。撤销是自己记的，浏览器自带的管不住下面这些改动。
(function () {
  "use strict";
  var app = window.ssApp;
  if (!app || !window.getSelection || !document.execCommand || !window.DOMParser) return;

  var base = app.site("");
  var COLORS = ["red", "orange", "yellow", "green", "cyan", "blue", "purple", "pink", "gray"];
  var SIZES = { small: "2", big: "5", huge: "6" };
  var LOOKS = ["mark", "mark-green", "mark-blue", "mark-pink", "rainbow", "glow", "shake"];
  var colorHex = function (c) { return "#0f000" + (COLORS.indexOf(c) + 1); }; // 0 是"不要颜色"
  var ZW = "\u200b";
  var HEAD = "h1, h2, h3, h4, h5, h6";

  // ---- read：HTML → 模型 ----
  // 一块：{t:"line", r:[…]}、{t:"gap"}（空一行）、h、quote、list、pre、hr、box（剧透、回复可见的折叠块）、center、dice。
  // 一行字是几段 r：{x:文字, m:格式}、{img, alt, ti}、{e:表情代码, src}、{raw:原样的 Markdown}。
  // 格式 m：b i s u k（代码） p（剧透） a（链接） at（链接的提示） c（颜色） z（大小） f（特效）。

  var BLOCK = /^(P|DIV|H[1-6]|BLOCKQUOTE|[UO]L|LI|D[LTD]|PRE|HR|TABLE|T(HEAD|BODY|FOOT|R|D|H)|CAPTION|DETAILS|SUMMARY|SECTION|ARTICLE|HEADER|FOOTER|MAIN|ASIDE|NAV|FIGURE|FIGCAPTION|FORM|ADDRESS|FIELDSET|CENTER)$/;
  var SKIP = /^(SCRIPT|STYLE|TEMPLATE|TITLE|META|LINK|NOSCRIPT|HEAD|SVG|IFRAME|OBJECT|BUTTON|SELECT|INPUT|TEXTAREA|AUDIO|CANVAS)$/;
  var isBlock = function (n) { return n.nodeType === 1 && BLOCK.test(n.tagName); };
  var kidsOf = function (n) { return Array.prototype.slice.call(n.childNodes); };
  var has = function (n, c) { return n.nodeType === 1 && n.classList.contains(c); };
  var unbase = function (u) { return base && u.indexOf(base + "/") === 0 ? u.slice(base.length) : u; };

  function Unsupported() {}

  function mix(m, add) {
    var o = {};
    Object.keys(m).forEach(function (k) { o[k] = m[k]; });
    Object.keys(add).forEach(function (k) { if (add[k]) o[k] = add[k]; else delete o[k]; });
    return o;
  }

  function classMarks(n) {
    var add = {};
    n.classList.forEach(function (c) {
      if (c.indexOf("fx-") !== 0) return;
      c = c.slice(3);
      if (COLORS.indexOf(c) >= 0) add.c = c; else if (SIZES[c]) add.z = c; else if (LOOKS.indexOf(c) >= 0) add.f = c;
    });
    return add;
  }

  // 直接贴的网址、邮箱，服务器加上的链接：显示的字就是地址。
  function sameURL(text, href) {
    var is = function (u) { return text === u || "http://" + text === u || "mailto:" + text === u; };
    if (is(href)) return true;
    try { return /^[!-~]+$/.test(text) && is(decodeURIComponent(href)); } catch (e) { return false; }
  }

  // 行内元素给里面的字加上什么格式。
  function marksOf(n, m, o) {
    var t = n.tagName, add = {};
    if (t === "B" || t === "STRONG") add.b = 1;
    else if (t === "I" || t === "EM") add.i = 1;
    else if (t === "S" || t === "STRIKE" || t === "DEL") add.s = 1;
    else if (t === "U" || t === "INS") add.u = 1;
    else if (t === "CODE" || t === "KBD" || t === "SAMP" || t === "TT") add.k = 1;
    else if (t === "MARK") add.f = "mark";
    else if (t === "FONT") {
      var c = (n.getAttribute("color") || "").toLowerCase(), z = n.getAttribute("size"), f = n.getAttribute("face");
      if (/^#0f000\d$/.test(c)) add.c = COLORS[+c.charAt(6) - 1] || "";
      if (z && o.ed) add.z = Object.keys(SIZES).filter(function (k) { return SIZES[k] === z; })[0] || "";
      if (f && /^['"]?fx-/.test(f)) { f = f.replace(/['"]|fx-/g, ""); add.f = LOOKS.indexOf(f) >= 0 ? f : ""; }
    } else if (t === "SPAN") {
      add = classMarks(n);
      if (has(n, "spoiler") || has(n, "ve-sp")) add.p = 1;
    } else if (t === "A") {
      var href = n.getAttribute("href") || "", text = n.textContent.trim();
      // @ 提及、点开看原图的外套：都由服务器自己加，这里只留里面的
      if (has(n, "mention") || has(n, "img-link")) return m;
      if (o.strict || /^(https?:|mailto:|\/(?!\/)|#)/i.test(href)) {
        add.a = unbase(href);
        add.at = n.getAttribute("title") || "";
        if (!add.at && sameURL(text, href)) add.au = ++autos; // 见 unlink
      }
    } else if (o.strict && t !== "IMG" && t !== "BR") throw new Unsupported();
    if (o.paste) {
      var css = n.getAttribute("style") || "";
      if (/font-weight:\s*(bold|[6-9]00)/i.test(css)) add.b = 1; else if (/font-weight:\s*(normal|[1-5]00)/i.test(css)) add.b = 0;
      if (/font-style:\s*italic/i.test(css)) add.i = 1;
      if (/text-decoration[^;]*line-through/i.test(css)) add.s = 1;
      if (/text-decoration[^;]*underline/i.test(css) && t !== "A") add.u = 1;
    }
    return mix(m, add);
  }

  function inline(n, m, out, o) {
    if (n.nodeType === 1 && has(n, "veil")) return; // 图片审查盖住的图：那团颜色不是图，不带进编辑框
    if (n.nodeType === 3) {
      var t = n.data.replace(/[\u200b\ufeff]/g, "");
      if (o.ed) {
        t.split("\n").forEach(function (l, i) { if (i) out.push({ nl: 1 }); if (l) out.push({ x: l, m: m }); });
      } else if ((t = t.replace(/[ \t\r\n\f]+/g, " "))) out.push({ x: t, m: m });
      return;
    }
    if (n.nodeType !== 1 || SKIP.test(n.tagName.toUpperCase())) return;
    if (n.tagName === "BR") { out.push({ nl: 1 }); return; }
    if (has(n, "ve-up")) { out.push({ raw: n.getAttribute("data-md"), m: {} }); return; }
    if (n.tagName === "IMG") {
      m = mix(m, { k: 0 }); // 行内代码里只能有字：图片放进去了也算在外面，不然存的时候就丢了
      var alt = n.getAttribute("alt") || "", src = unbase(n.getAttribute("src") || "");
      if ((has(n, "emoji") || has(n, "sticker")) && /^:[^\s:]+:$/.test(alt)) {
        out.push({ e: alt, src: n.getAttribute("src"), big: has(n, "sticker"), m: m });
      } else if (!src && o.strict) out.push({ raw: "![" + alt + "]()", m: {} }); // 还在上传的占位
      else if (o.strict || /^https?:\/\//i.test(src) || /^\/(?!\/)/.test(src)) out.push({ img: src, alt: alt, ti: n.getAttribute("title") || "", m: m });
      return;
    }
    var inner = marksOf(n, m, o);
    kidsOf(n).forEach(function (c) { inline(c, inner, out, o); });
  }

  // 直接贴的网址、邮箱（au）只留下字，服务器会自己加上链接。可是光看字认不出同一个链接的得照链接留着：
  // 前后紧挨着的字会连进去的、结尾的标点不算在里面的、localhost 和 IP 地址。
  var autos = 0;
  function unlink(r) {
    var bare = function (x) { return key(mix(x.m, { a: 0, at: 0, au: 0 })); };
    var near = function (x, k, re) { return x && x.x !== undefined && !x.m.a === !x.m.au && bare(x) === k ? re.exec(x.x)[0] : ""; };
    for (var i = 0, j; i < r.length; i = j) {
      j = i + 1;
      var m = r[i].m;
      if (!m || !m.au) continue;
      for (var t = r[i].x; j < r.length && r[j].m && r[j].m.au === m.au; j++) t = bare(r[j]) === bare(r[i]) ? t + r[j].x : undefined;
      var ok = false, k = bare(r[i]), p = near(r[i - 1], k, /\S*$/);
      if (t && !m.k) (p + t + near(r[j], k, /^\S*/)).replace(TOKEN, function (u, at, s) {
        if (at !== p.length) return "";
        var url = /^https?:/i.test(u), web = url || /^www\./i.test(u), v = web ? trimURL(u) : u, last = p.charAt(p.length - 1);
        if (!url && stuck(last)) return "";
        if (!web || isSelf(v)) ok = v === t;
        else ok = !(url && p) && !GLUE.test(last) && (!url || u.length === s.length) && (SITE.exec(u) || [])[0] === t; // www.a.com---：服务器只认前半截
        return "";
      });
      for (var q = i; q < j; q++) r[q].m = mix(r[q].m, ok ? { a: 0, at: 0, au: 0 } : { au: 0 });
    }
  }

  // 去掉两头的空白；连着的空格在网页上只显示一个，编辑器里打了几个就用不换行的空格留住。
  function tidy(r, o) {
    r = r.filter(function (x) { return x.x !== ""; });
    unlink(r);
    var before = " ";
    r.forEach(function (x) {
      if (x.x === undefined) { before = "x"; return; }
      x.x = x.x.replace(/[ \t]/g, function (_, i) {
        var p = i ? x.x.charAt(i - 1) : before;
        return /[ \t\u00a0]/.test(p) ? (o.ed ? "\u00a0" : "") : " ";
      });
      if (x.x) before = x.x.charAt(x.x.length - 1);
    });
    while (r.length && r[r.length - 1].x !== undefined) {
      var last = r[r.length - 1];
      last.x = last.x.replace(/[ \u00a0]+$/, "");
      if (last.x) break;
      r.pop();
    }
    r = r.filter(function (x) { return x.x !== ""; });
    // 前后格式一样的接起来
    return r.reduce(function (a, x) {
      var p = a[a.length - 1];
      if (p && p.x !== undefined && x.x !== undefined && key(p.m) === key(x.m)) p.x += x.x; else a.push(x);
      return a;
    }, []);
  }
  var KEYS = ["p", "a", "at", "c", "z", "f", "u", "s", "b", "i", "k"];
  function key(m) { return KEYS.map(function (k) { return m[k] || ""; }).join("\u0001"); }

  function lines(runs, out, o) {
    if (!runs.length) return;
    if (runs[runs.length - 1].nl) runs.pop(); // 最后的换行只是占位
    var cur = [], put = function () {
      var r = tidy(cur, o);
      out.push(r.length ? { t: "line", r: r } : { t: "gap" });
      cur = [];
    };
    runs.forEach(function (x) { if (x.nl) put(); else cur.push(x); });
    put();
  }
  function oneLine(n, m, o) {
    var runs = [];
    kidsOf(n).forEach(function (c) { inline(c, m, runs, o); });
    return tidy(runs.map(function (x) { return x.nl ? { x: " ", m: {} } : x; }), o);
  }

  function blocks(parent, m, o, skip) {
    var out = [], runs = [];
    var flush = function () { lines(runs, out, o); runs = []; };
    kidsOf(parent).forEach(function (c) {
      if (c === skip) return;
      if (isBlock(c)) { flush(); block(c, m, out, o); }
      else if (c.nodeType === 1 && !SKIP.test(c.tagName.toUpperCase()) && c.querySelector && Array.prototype.some.call(c.querySelectorAll("*"), isBlock)) {
        flush(); // 粘贴进来的：行内的标签里面套着段落
        out.push.apply(out, blocks(c, marksOf(c, m, o), o));
      } else if (c.nodeType !== 3 || runs.length || /[^ \t\r\n\f]/.test(c.data)) inline(c, m, runs, o);
    });
    flush();
    return out;
  }

  function preText(n) {
    var s = "";
    kidsOf(n).forEach(function (c) {
      if (c.nodeType === 3) s += c.data;
      else if (c.nodeType === 1) {
        if (c.tagName === "BR") s += "\n";
        else { if (isBlock(c) && s && !/\n$/.test(s)) s += "\n"; s += preText(c); }
      }
    });
    return s;
  }

  function block(n, m, out, o) {
    var t = n.tagName, add = function (b) { out.push(b); };
    if (t === "P") {
      add({ t: "gap" });
      out.push.apply(out, blocks(n, m, o));
      add({ t: "gap" });
    } else if (/^H[1-6]$/.test(t)) {
      var r = oneLine(n, m, o);
      add(r.length ? { t: "h", n: +t.charAt(1), r: r } : { t: "gap" });
    } else if (t === "BLOCKQUOTE") {
      var q = norm(blocks(n, m, o));
      if (q.length) add({ t: "quote", kids: q });
    } else if (t === "UL" || t === "OL") {
      var items = [], loose = false;
      kidsOf(n).forEach(function (c) {
        if (c.nodeType !== 1) return;
        if (c.tagName === "UL" || c.tagName === "OL") { // 有的浏览器把下一级列表直接放在列表里
          if (!items.length) items.push([]);
          block(c, m, items[items.length - 1], o);
          return;
        }
        if (c.tagName !== "LI") { if (o.strict) throw new Unsupported(); return; }
        if (kidsOf(c).some(function (x) { return x.tagName === "P"; })) loose = true;
        items.push(blocks(c, m, o));
      });
      items = items.map(norm).filter(function (k) { return k.length; });
      if (items.length) add({ t: "list", ol: t === "OL", from: +n.getAttribute("start") || (n.hasAttribute("start") ? 0 : 1), loose: loose, items: items });
    } else if (t === "LI") { // 不在列表里的一项：浏览器取消下一级列表时会这样，挨着的几项是同一个列表
      var it = norm(blocks(n, m, o)), up = n.previousElementSibling, pl = out[out.length - 1];
      if (!it.length) return;
      if (up && up.tagName === "LI" && pl && pl.t === "list") pl.items.push(it);
      else add({ t: "list", ol: false, from: 1, items: [it] });
    } else if (t === "PRE") {
      add({ t: "pre", lang: n.getAttribute("data-lang") || "", x: preText(n).replace(/\u200b/g, "").replace(/\n$/, "") });
    } else if (t === "HR") add({ t: "hr" });
    else if (has(n, "ve-box") && n.firstChild && n.firstChild !== n.lastChild) {
      add({ t: "box", hide: n.getAttribute("data-box") === "hide", title: n.firstChild.textContent.replace(/\s+/g, " ").trim(), kids: norm(blocks(n.lastChild, m, o)) });
    } else if (has(n, "spoiler-box") || has(n, "reply-only")) {
      add({ t: "box", hide: has(n, "reply-only"), title: n.firstElementChild ? n.firstElementChild.textContent.trim() : "", kids: norm(blocks(n, m, o, n.firstElementChild)) });
    } else if (has(n, "fx-center") || t === "CENTER") {
      var k = norm(blocks(n, m, o));
      if (k.length) add({ t: "center", kids: k });
    } else if ((has(n, "dice") || has(n, "ve-dice")) && n.getAttribute("data-dice")) add({ t: "dice", x: n.getAttribute("data-dice") });
    else if (has(n, "video") && videoURL(n)) {
      add({ t: "gap" });
      add({ t: "line", r: [{ x: videoURL(n), m: {} }] });
      add({ t: "gap" });
    } else if (o.strict) {
      throw new Unsupported(); // 表格这些
    } else if (t === "TR") { // 粘贴进来的表格：一行一行的字
      var cells = [];
      kidsOf(n).forEach(function (c) { if (c.nodeType === 1) { var x = oneLine(c, m, o); if (x.length) { if (cells.length) cells.push({ x: " \u00a0 ", m: {} }); cells = cells.concat(x); } } });
      if (cells.length) add({ t: "line", r: cells });
    } else out.push.apply(out, blocks(n, m, o));
  }

  // 一块视频的网址。粘贴进来的别的网页也会有叫 video 的块，里面没有我们的播放器时是空的。
  function videoURL(n) {
    var v = n.querySelector("a.video-cover, video");
    return v ? v.getAttribute("href") || v.getAttribute("src") || "" : "";
  }

  // 空行只在两行字中间才有意思：别的块前后本来就隔开。
  function norm(bs) {
    return bs.filter(function (b, i) {
      if (b.t !== "gap") return true;
      if (i && bs[i - 1].t === "gap") return false;
      var j = i;
      while (j < bs.length && bs[j].t === "gap") j++;
      return i > 0 && j < bs.length && bs[i - 1].t === "line" && bs[j].t === "line";
    });
  }
  function read(root, o) { return norm(blocks(root, {}, o)); }

  // ---- write：模型 → Markdown ----

  var PUNCT = /[!-/:-@[-`{-~]/;
  var CJK = /[\u3000-\u30ff\u3400-\u9fff\uac00-\ud7af\uf900-\ufaff\ufe30-\ufe4f\uff00-\uffef]/;
  var isSpace = function (c) { return c === "" || /\s/.test(c); };
  var isMark = function (c) { return /[\p{P}\p{S}]/u.test(c) && !CJK.test(c); };
  var isWord = function (c) { return c !== "" && !isSpace(c) && !isMark(c) && !CJK.test(c) || /[\u3400-\u9fff]/.test(c); };
  var times = function (s, n) { return new Array(n + 1).join(s); };
  var most = function (s, re) { return (s.match(re) || []).reduce(function (n, x) { return Math.max(n, x.length); }, 0); };

  function walk(bs, fn) {
    bs.forEach(function (b) {
      if (b.r) fn(b.r);
      if (b.kids) walk(b.kids, fn);
      if (b.items) b.items.forEach(function (k) { walk(k, fn); });
    });
  }

  // 哪些符号在这一篇里会被当成记号：只有一个星号、一条波浪线时不用转义，原文看着干净。
  var F = {};
  function flags(bs) {
    var all = "", m = {};
    walk(bs, function (r) {
      r.forEach(function (x) {
        if (x.x !== undefined && !x.m.k) all += x.x;
        else if (x.x !== undefined) all += "x";
        KEYS.forEach(function (k) { if (x.m[k]) m[k] = 1; });
      });
      all += "\n";
    });
    var n = function (re) { return (all.match(re) || []).length; };
    F = {
      "*": m.b || m.i || n(/\*/g) > 1, "`": m.k || n(/`/g) > 1, "_": n(/_/g) > 1,
      "~": m.s || n(/~+/g) > 1, "|": m.p || n(/\|\|/g) > 1, "[": /\]\s*[({:[]/.test(all)
    };
    F["]"] = F["["];
  }

  // 普通文字里会被当成记号的字前面加反斜杠。p、n 是前后紧挨着的字，br 表示在方括号里、括号又不成对。
  function plain(s, p, n, br) {
    var out = "";
    for (var i = 0; i < s.length; i++) {
      var c = s.charAt(i), a = i ? s.charAt(i - 1) : p, z = i < s.length - 1 ? s.charAt(i + 1) : n, e = false;
      switch (c) {
        case "\\": e = i === s.length - 1 || PUNCT.test(z); break;
        case "_": e = F._ && !(isWord(a) && isWord(z)); break;
        case "*": case "`": case "~": e = F[c]; break;
        case "|": // 紧挨着剧透的 || 时反斜杠不够用：三个竖线连着就不认了
          if (!i && p === "|" || i === s.length - 1 && n === "|") { out += "&#124;"; continue; }
          e = F[c];
          break;
        case "[": case "]": e = F[c] || br; break;
        case "!": e = i === s.length - 1 && /[[*~]/.test(z); break; // 后面一段可能写成 [文字]{b}，连起来就成了图片
        case "<": e = /[A-Za-z/!?]/.test(z); break;
        case "&": e = /^&(#\d+|#x[\da-f]+|[a-z][a-z\d]*);/i.test(s.slice(i)); break;
      }
      out += (e ? "\\" : "") + c;
    }
    return out;
  }

  // 网址、邮箱、@名字、:表情: 里的下划线这些不能转义。直接贴的网址前面是空白时服务器自己认，挨着字时写成 <网址>；
  // www. 开头的和邮箱只在紧挨着记号时才要这样，不然记号会被当成地址的一部分。
  // 网址里成对的 [] {} 也算（?f[a]=1、/{id}/），单个的和 [/url] 这样的不算。
  var TOKEN = /(?:https?:\/\/|www\.)[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+(?:[A-Za-z0-9\-._~:/?#@!$&'()+,;=%^]|\[[\w%.-]*\]|\{[\w%.-]*\})*|[A-Za-z0-9._+-]+@(?:[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z0-9]+|@(?:(?!https?:\/\/)[\p{L}\p{N}_-]){2,20}|:(?:(?!https?:)[\p{L}\p{N}_]){1,24}:/giu;
  var GLUE = /[[\]*~`|_#<>\\]/;
  // 前后是空白时服务器自己认得的网址：域名最后一截是小写字母（IP 地址不认）。
  var SELF = /^https?:\/\/[-\w@:%.+~#=]{1,256}\.[a-z]+(?::\d+)?(?:[/#?]|$)/;
  // 服务器不算在网址里的结尾标点。
  function trimURL(t) {
    t = t.replace(/[?!.,:;'~&^]+$/, "");
    while (/\)$/.test(t) && t.split(")").length > t.split("(").length) t = t.slice(0, -1).replace(/[?!.,:;'~&^]+$/, "");
    return t;
  }
  // www. 开头的和邮箱，前面是字母、斜杠这些时服务器不认（https:// 开头的挨着字时写成 <网址>，不用管）。
  var stuck = function (c) { return /[!-~]/.test(c) && !GLUE.test(c) && !/[:,;"(]/.test(c); };
  var isSelf = function (t) { return SELF.test(t.replace(/^www/i, "http://$&")); };
  var SITE = /^(?:https?:\/\/|www\.)[-\w@:%.+~#=]{1,256}\.[a-z]+/;
  function textMd(s, p, n, br, link) {
    var out = "", at = 0, last = function () { return out ? out.charAt(out.length - 1) : p; };
    s.replace(TOKEN, function (t, i) {
      var url = /^https?:/i.test(t), www = /^www\./i.test(t), mail = /^[^@:]+@/.test(t) && !www;
      if (url || www) t = trimURL(t);
      if (link && (url || www || mail)) return "";
      var a = i > at ? s.charAt(i - 1) : last(), to = i + t.length, z = to < s.length ? s.charAt(to) : n;
      var mark = url && (!isSpace(a) || !isSpace(z) && !CJK.test(z) || /&[#\da-z]+(;|$)|[[\]{}]|_$/i.test(t)); // 结尾的下划线服务器不算在网址里
      if ((url || www) && !mark && !isSelf(t) || (www || mail) && stuck(a)) return ""; // 当普通的字写
      out += plain(s.slice(at, i), last(), www ? "[" : t.charAt(0), br);
      at = to;
      if (www) t = t.replace(/&(?=[#\da-z]+(;|$))/gi, "&amp;");
      var y = s.slice(at).replace(/^[?!.,:;'"~&()=-]+/, "").charAt(0) || n; // 隔着标点的下一个字
      var glue = [last(), z, y].some(function (c) { return GLUE.test(c); }) || (z === "!" && at >= s.length);
      if (mark) out += "<" + t + ">";
      else if (mail && glue) out += "<" + t + ">";
      else if (www && (glue || /[[\]{}]|_$/.test(t))) out += "[" + t.replace(/[_*~`[\]]/g, "\\$&") + "](<http://" + t + ">)";
      else out += t;
      return "";
    });
    return out + plain(s.slice(at), last(), n, br);
  }

  // 这一段写出来的第一个字；lv 之前的几层记号已经写在外面了。
  var firstOf = function (x, lv) {
    if (!x) return "";
    var m = x.m;
    if (lv < 1 && m.p) return "|";
    if (lv < 2 && m.a || lv < 3 && (m.c || m.z || m.f || m.u)) return "[";
    if (lv < 4 && m.s) return "~";
    if (lv < 5 && m.b || lv < 6 && m.i) return "*";
    if (lv < 7 && m.k) return "`";
    return x.x !== undefined ? x.x.charAt(0) : x.e ? ":" : "!";
  };
  var urlMd = function (u) {
    u = u.replace(/[\s<>\\]/g, function (c) { return c === "\\" ? "%5C" : encodeURIComponent(c); });
    return /[()]/.test(u) ? "<" + u + ">" : u;
  };
  var titleMd = function (t) { return t ? ' "' + t.replace(/["\\]/g, "\\$&") + '"' : ""; };

  // 一层一层地套：剧透、链接、颜色大小、删除线、粗体、斜体、代码。每一层把格式一样的几段并在一起。
  var LEVELS = [
    function (m) { return m.p ? "p" : ""; },
    function (m) { return m.a ? m.a + "\n" + (m.at || "") : ""; },
    function (m) { return [m.c, m.z, m.f, m.u ? "u" : ""].filter(Boolean).join(" "); },
    function (m) { return m.s ? "s" : ""; }, function (m) { return m.b ? "b" : ""; }, function (m) { return m.i ? "i" : ""; },
    function (m) { return m.k ? "k" : ""; }
  ];

  function runsMd(r, lv, p, n, br, link) {
    if (lv === LEVELS.length) {
      return r.reduce(function (out, x, i) {
        var a = out ? out.charAt(out.length - 1) : p, z = r[i + 1] ? firstOf(r[i + 1], lv) : n;
        if (x.raw) return out + x.raw;
        if (x.e) return out + x.e;
        if (x.img !== undefined) return out + "![" + x.alt.replace(/[[\]\\]/g, "\\$&").replace(/\s+/g, " ") + "](" + urlMd(x.img) + titleMd(x.ti) + ")";
        return out + textMd(x.x, a, z, br, link);
      }, "");
    }
    var gs = [];
    r.forEach(function (x) {
      var v = LEVELS[lv](x.m), g = gs[gs.length - 1];
      if (g && g.v === v) g.r.push(x); else gs.push({ v: v, r: [x] });
    });
    return gs.reduce(function (out, g, i) {
      var a = out ? out.charAt(out.length - 1) : p, z = gs[i + 1] ? firstOf(gs[i + 1].r[0], lv) : n;
      return out + (g.v ? wrap(g, lv, a, z, br, link, gs[i + 1]) : runsMd(g.r, lv + 1, a, z, br, link));
    }, "");
  }

  function balanced(r) {
    var d = 0, ok = true;
    r.forEach(function (x) {
      if (x.x === undefined || x.m.k) return;
      x.x.replace(/[[\]]/g, function (c) { d += c === "[" ? 1 : -1; if (d < 0) ok = false; });
    });
    return ok && !d;
  }

  function wrap(g, lv, a, z, br, link, next) {
    var r = g.r, text = r.map(function (x) { return x.x !== undefined ? x.x : "x"; }).join("");
    if (!text.trim()) return runsMd(r, lv + 1, a, z, br, link); // 只有空格的不用套
    if (lv === 6) {
      var s = r.map(function (x) { return x.x !== undefined ? x.x : x.e || ""; }).join(""), t = times("`", most(s, /`+/g) + 1);
      var pad = /^`|`$|^ .* $/.test(s) ? " " : "";
      return s ? t + pad + s + pad + t : "";
    }
    if (lv === 1 && !r[0].m.at && /^[!-;=?-~]+$/.test(text) && (/^https?:/.test(text) ? text : /^[\w.+-]+@[\w.-]+$/.test(text) && "mailto:" + text) === r[0].m.a &&
      r.every(function (x) { return x.x !== undefined && LEVELS.slice(2).every(function (f) { return !f(x.m); }); })) return "<" + text + ">"; // 见 unlink
    if (lv === 1) return "[" + runsMd(r, lv + 1, "[", "]", br || !balanced(r), true) + "](" + urlMd(r[0].m.a) + titleMd(r[0].m.at) + ")";
    if (lv === 2) return "[" + runsMd(r, lv + 1, "[", "]", br || !balanced(r), link) + "]{" + g.v + "}";
    // 剩下的几种记号要紧挨着字：两头的空格挪到外面
    r = r.slice();
    var head = "", tail = "", sp;
    while (r[0].x !== undefined) { // 可能连着几段：加粗的空格后面又是加粗变红的空格
      head += sp = r[0].x.match(/^\s*/)[0];
      if (sp.length < r[0].x.length) { r[0] = { x: r[0].x.slice(sp.length), m: r[0].m }; break; }
      r.shift();
    }
    for (var l = r[r.length - 1]; l.x !== undefined; l = r[r.length - 1]) {
      sp = l.x.match(/\s*$/)[0];
      tail = sp + tail;
      if (sp.length < l.x.length) { r[r.length - 1] = { x: l.x.slice(0, l.x.length - sp.length), m: l.m }; break; }
      r.pop();
    }
    if (head) a = " ";
    if (tail) z = " ";
    var mk = ["||", "", "", "~~", "**", "*"][lv], inner;
    if (lv === 0) return head + mk + runsMd(r, lv + 1, "|", "|", br, link) + mk + tail;
    inner = runsMd(r, lv + 1, mk.charAt(0), mk.charAt(0), br, link);
    var cs = Array.from(inner), c = cs[0], d = cs[cs.length - 1]; // 表情这样的字占两个位置，不能用 charAt
    var ok = (!isMark(c) || isSpace(a) || CJK.test(a)) && (!isMark(d) || isSpace(z) || CJK.test(z)) &&
      [a, z, c, d].indexOf(mk.charAt(0)) < 0 && !(next && !tail && lv === 5 && next.r[0].m.b);
    if (ok) return head + mk + inner + mk + tail;
    return head + "[" + runsMd(r, lv + 1, "[", "]", br || !balanced(r), link) + "]{" + g.v + "}" + tail;
  }

  function lineMd(r) {
    var s = runsMd(r, 0, "", "", false, false);
    if (s.charAt(0) === "\\") return s;
    if (/^#{1,6}([ \t]|$)|^>|^[-+*]([ \t]|$)|^(=+|-+)[ \t]*$|^([-*_])([ \t]*\3){2,}[ \t]*$|^:{3,}|^~{3,}/.test(s) ||
      /^\|?[ \t]*:?-+:?[ \t]*(\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$/.test(s)) return "\\" + s;
    return s.replace(/^(\d{1,9})([.)])(?=[ \t]|$)/, "$1\\$2");
  }

  // 折叠块、居中的头尾要比里面的多一个冒号。
  function fenced(name, title, kids) {
    var body = write(kids), f = times(":", Math.max(3, most((body.match(/^[ >\-*+\d.)]*:{3,}/gm) || []).map(function (x) { return x.replace(/[^:]/g, ""); }).join("\n"), /:+/g) + 1));
    return f + name + (title ? " " + title : "") + "\n" + body + (body ? "\n" : "") + f;
  }

  function one(b, alt) {
    switch (b.t) {
      case "line": return lineMd(b.r);
      case "h": return times("#", b.n) + " " + runsMd(b.r, 0, " ", "", false, false).replace(/(^|\s)(#+)$/, "$1\\$2");
      case "quote": return write(b.kids).split("\n").map(function (l) { return l ? "> " + l : ">"; }).join("\n");
      case "list": return b.items.map(function (k, i) {
        var mk = b.ol ? (b.from + i) + (alt ? ") " : ". ") : alt ? "* " : "- ";
        return write(k, !b.loose).split("\n").map(function (l, j) { return j ? (l ? times(" ", mk.length) + l : "") : mk + l; }).join("\n");
      }).join(b.loose ? "\n\n" : "\n");
      case "pre": var f = times("`", Math.max(3, most(b.x, /^ *`{3,}/gm) + 1)); return f + b.lang + "\n" + b.x + "\n" + f;
      case "hr": return "***";
      case "box": return fenced(b.hide ? "hide" : "spoiler", b.title, b.kids);
      case "center": return fenced("center", "", b.kids);
      case "dice": return "/roll " + b.x;
    }
    return "";
  }

  // 列表的一项里，这几种块前后不空行也分得开；空了行，整个列表就变成一项一项空开的了。
  var OPENS = /^(pre|quote|h|hr|box|center)$/, ENDS = /^(pre|h|hr|box|center)$/;
  function write(bs, tight) {
    var out = "", prev = null, gap = false, alt = false;
    bs.forEach(function (b) {
      if (b.t === "gap") { gap = true; return; }
      alt = !!prev && b.t === "list" && prev.t === "list" && prev.ol === b.ol && !alt; // 挨着的两个列表换一种记号，不然会并成一个
      if (prev) {
        var close = !gap && prev.t === "line" && (b.t === "line" || tight && b.t === "list" && (!b.ol || b.from === 1)) ||
          tight && (ENDS.test(prev.t) || OPENS.test(b.t) && !(prev.t === "quote" && b.t === "quote"));
        out += close ? "\n" : "\n\n";
      }
      out += one(b, alt);
      prev = b;
      gap = false;
    });
    return out;
  }
  function toMd(bs) {
    if (bs.length && bs[0].t === "line") { // 正文最前面的空格服务器会去掉：先去掉，后面的 - > 才知道要转义
      var r = bs[0].r.slice(), t;
      while (r.length && r[0].x !== undefined && (t = r[0].x.replace(/^[^\S\u3000]+/, "")) !== r[0].x) {
        if (t) r[0] = { x: t, m: r[0].m }; else r.shift();
      }
      bs = (r.length ? [{ t: "line", r: r }] : []).concat(bs.slice(1));
    }
    flags(bs);
    return write(bs);
  }

  // ---- build：模型 → 编辑器里的样子 ----

  function el(tag, cls) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    return n;
  }
  function runDom(x) {
    if (x.raw) {
      var up = el("span", "ve-up");
      up.contentEditable = "false";
      up.setAttribute("data-md", x.raw);
      up.textContent = x.raw.replace(/^!\[|\]\(\)$/g, "").replace(/ #\d+$/, "") + "…";
      return up;
    }
    var n;
    if (x.e) {
      n = el("img", x.big ? "sticker" : "emoji");
      n.src = x.src;
      n.alt = x.e;
      return n;
    }
    if (x.img !== undefined) {
      n = el("img");
      n.src = x.img.charAt(0) === "/" ? app.site(x.img) : x.img;
      n.alt = x.alt;
      if (x.ti) n.title = x.ti;
      return n;
    }
    return document.createTextNode(x.x);
  }
  var SHELLS = [
    [function (m) { return m.a ? m.a + "\n" + (m.at || "") : ""; }, function (m) { var a = el("a"); a.setAttribute("href", m.a.charAt(0) === "/" ? app.site(m.a) : m.a); if (m.at) a.title = m.at; if (/^\/files\/[0-9a-z]{26}$/.test(m.a)) a.className = "file-link"; return a; }],
    [function (m) { return m.p || ""; }, function () { return el("span", "ve-sp"); }],
    [function (m) { return [m.c, m.z, m.f].join("|").replace(/^\|\|$/, ""); }, function (m) {
      var f = el("font");
      if (m.c) f.setAttribute("color", colorHex(m.c));
      if (m.z) f.setAttribute("size", SIZES[m.z]);
      if (m.f) f.setAttribute("face", "fx-" + m.f);
      return f;
    }],
    [function (m) { return m.u || ""; }, function () { return el("u"); }], [function (m) { return m.s || ""; }, function () { return el("strike"); }],
    [function (m) { return m.b || ""; }, function () { return el("b"); }], [function (m) { return m.i || ""; }, function () { return el("i"); }],
    [function (m) { return m.k || ""; }, function () { return el("code"); }]
  ];
  function inlineDom(r, into, lv) {
    if (lv === SHELLS.length) { r.forEach(function (x) { into.appendChild(runDom(x)); }); return into; }
    for (var i = 0; i < r.length;) {
      var v = SHELLS[lv][0](r[i].m), j = i + 1;
      while (j < r.length && SHELLS[lv][0](r[j].m) === v) j++;
      if (v) into.appendChild(inlineDom(r.slice(i, j), SHELLS[lv][1](r[i].m), lv + 1));
      else inlineDom(r.slice(i, j), into, lv + 1);
      i = j;
    }
    return into;
  }
  function line(r, tag) {
    var d = inlineDom(r || [], el(tag || "div"), 0);
    if (!d.firstChild) d.appendChild(el("br"));
    return d;
  }
  function boxDom(hide, title, labels) {
    var b = el("div", "ve-box"), t = el("div", "ve-bt");
    b.setAttribute("data-box", hide ? "hide" : "spoiler");
    t.setAttribute("data-ph", labels.title);
    t.setAttribute("data-tag", hide ? labels.hide : labels.spoiler);
    t.textContent = title || "";
    b.appendChild(t);
    b.appendChild(el("div", "ve-bb"));
    return b;
  }
  function build(bs, labels) {
    return bs.map(function (b) {
      var n, into = function (n, kids) {
        var k = build(kids, labels);
        k.forEach(function (x) { n.appendChild(x); });
        if (!k.length) n.appendChild(line());
        return n;
      };
      switch (b.t) {
        case "h": return line(b.r, "h" + b.n);
        case "quote": return into(el("blockquote"), b.kids);
        case "center": return into(el("div", "fx-center"), b.kids);
        case "box": n = boxDom(b.hide, b.title, labels); into(n.lastChild, b.kids); return n;
        case "list":
          n = el(b.ol ? "ol" : "ul");
          if (b.ol && b.from !== 1) n.setAttribute("start", b.from);
          b.items.forEach(function (k) {
            var li = el("li");
            if (k[0].t === "line") { inlineDom(k[0].r, li, 0); k = k.slice(1); }
            build(k, labels).forEach(function (x) { li.appendChild(x); });
            if (b.loose) { // 项目之间空开的列表：第一行也包一层，读回去才知道是空开的
              var first = el("p");
              while (li.firstChild && !isBlock(li.firstChild)) first.appendChild(li.firstChild);
              for (var j = 0; first.firstChild && j < k.length && k[j].t === "line"; j++) { // 接着的几行也在这一段里
                first.appendChild(el("br"));
                inlineDom(k[j].r, first, 0);
                li.firstChild.remove();
              }
              li.insertBefore(first, li.firstChild);
            }
            n.appendChild(li);
          });
          return n;
        case "pre":
          n = el("pre");
          if (b.lang) n.setAttribute("data-lang", b.lang);
          n.textContent = b.x;
          if (!b.x || /\n$/.test(b.x)) n.appendChild(el("br"));
          return n;
        case "hr": return el("hr");
        case "dice":
          n = el("div", "ve-dice");
          n.contentEditable = "false";
          n.setAttribute("data-dice", b.x);
          n.textContent = "🎲 " + b.x;
          return n;
      }
      return line(b.r); // line 和 gap
    });
  }

  // ---- 编辑器 ----

  function VE(ta, bar) {
    this.ta = ta;
    this.bar = bar;
    this.on = false;
    var d = bar.dataset, v = this, e = this.el = el("div", "ve post-body");
    this.labels = { title: d.boxTitle, spoiler: d.boxSpoiler, hide: d.boxHide };
    e.contentEditable = "true";
    e.hidden = true;
    e.id = ta.id + "-ve";
    e.setAttribute("role", "textbox");
    e.setAttribute("aria-multiline", "true");
    e.setAttribute("data-ph", ta.getAttribute("placeholder") || d.ph || "");
    e.spellcheck = false;
    var label = document.querySelector('label[for="' + ta.id + '"]');
    e.setAttribute("aria-label", ta.getAttribute("aria-label") || (label ? label.textContent.trim() : ""));
    if (label) label.addEventListener("click", function () { if (v.on) v.focus(); });
    ta.parentNode.insertBefore(e, ta.nextSibling);

    e.addEventListener("input", function (ev) {
      if (ev.isComposing) return;
      v.mend();
      v.changed(ev.inputType);
    });
    e.addEventListener("compositionend", function () { setTimeout(function () { v.mend(); v.changed("insertCompositionText"); }, 0); });
    e.addEventListener("beforeinput", function (ev) {
      if (ev.inputType === "historyUndo" || ev.inputType === "historyRedo") {
        ev.preventDefault();
        v.undo(ev.inputType === "historyRedo" ? 1 : -1);
      }
      if (/^delete/.test(ev.inputType) && e.querySelector("font")) v.was = v.inks();
    });
    e.addEventListener("keydown", function (ev) { v.key(ev); });
    e.addEventListener("paste", function (ev) { v.paste(ev); });
    e.addEventListener("click", function (ev) {
      if (ev.target.closest("a")) ev.preventDefault();
      // 点在图片、骰子上时，浏览器只给焦点、不挪光标：光标还在标题里的话，接着打的字就进了标题。
      var i = ev.target, r = i.getBoundingClientRect(), x = document.createRange();
      if (i.tagName === "IMG" && !ev.shiftKey) {
        if (ev.clientX < r.left + r.width / 2) x.setStartBefore(i); else x.setStartAfter(i);
        x.collapse(true);
        v.pick(x);
      } else if (!e.contains(getSelection().anchorNode)) v.focus();
    });
    e.addEventListener("focus", function () { v.touched = true; });
    e.addEventListener("dragover", function (ev) {
      if (!v.uploadBtn() || !hasFiles(ev)) return;
      ev.preventDefault();
      e.classList.add("drop-on");
    });
    e.addEventListener("dragleave", function () { e.classList.remove("drop-on"); });
    // 在编辑框里拖一段字换地方，浏览器自己会挪；从别处拖进来的和粘贴一样，只留认得的格式。
    e.addEventListener("dragstart", function () { v.own = true; });
    e.addEventListener("dragend", function () { v.own = false; });
    e.addEventListener("drop", function (ev) {
      e.classList.remove("drop-on");
      var own = v.own;
      v.own = false;
      if (own || !ev.dataTransfer) return;
      ev.preventDefault();
      if (hasFiles(ev) && v.uploadBtn()) { app.uploadFiles(ta, v.uploadBtn(), ev.dataTransfer.files); return; }
      var html = ev.dataTransfer.getData("text/html"), text = ev.dataTransfer.getData("text/plain");
      if (!html && !text) return;
      v.dropAt(ev.clientX, ev.clientY);
      v.insert(html, text);
    });
  }
  var hasFiles = function (e) { return !!e.dataTransfer && Array.prototype.indexOf.call(e.dataTransfer.types || [], "Files") >= 0; };
  var P = VE.prototype;

  P.uploadBtn = function () { return app.uploadButtonFor(this.ta); };

  // 装进一段 Markdown；ok(true) 表示能用普通模式改。空的不用问服务器。
  P.load = function (md, ok) {
    var v = this;
    if (!md.trim()) { v.fill([]); ok(true); return; }
    v.ask(md, function (a) {
      if (!a) { ok(false, "failed"); return; }
      var back = toMd(a);
      var same = function (b) { return !!b && strip(a) === strip(b); };
      // 放进编辑器再读出来也要一样（比如网址不合规矩的链接，放进去就没了）。
      var box = el("div");
      build(a, v.labels).forEach(function (n) { box.appendChild(n); });
      if (strip(read(box, { ed: true })) !== strip(a)) { ok(false, "unsupported"); return; }
      if (back === md.trim()) { v.fill(a); ok(true); return; }
      v.ask(back, function (b) {
        if (b && same(b)) v.fill(a);
        ok(same(b), b ? "unsupported" : "failed");
      });
    }, function () { ok(false, "unsupported"); });
  };
  // 比较的时候不看表情图片的地址、列表的松紧、格式一层层套的先后，也不看空格是不是粗体（写的时候会挪到记号外面）。
  function strip(bs) {
    return JSON.stringify(bs, function (k, x) {
      if (k === "src" || k === "loose" || k === "big") return undefined;
      if (k !== "r") return x;
      var out = [], add = function (t, m) {
        var last = out[out.length - 1];
        if (last && last[1] === m) last[0] += t; else out.push([t, m]);
      };
      x.forEach(function (q) {
        if (q.x === undefined) { out.push(q.raw || q.e ? [q.raw || q.e, "e" + key(q.m)] : [q.img, q.alt + "\n" + q.ti + key(q.m)]); return; }
        q.x.split(/(\s+)/).forEach(function (t) { if (t) add(t, /\S/.test(t) ? key(q.m) : ""); });
      });
      return out;
    });
  }

  // 请服务器把 Markdown 渲染成 HTML，读成模型。
  P.ask = function (md, done, bad) {
    var fd = new URLSearchParams();
    fd.append("edit", "1");
    fd.append("body", md);
    fetch(app.site("/preview"), { method: "POST", body: fd, credentials: "same-origin" }).then(function (r) {
      if (!r.ok || r.redirected) throw new Error("preview");
      return r.text();
    }).then(function (h) {
      var bs;
      try { bs = read(new DOMParser().parseFromString(h, "text/html").body, { strict: true }); } catch (e) {
        if (!(e instanceof Unsupported)) throw e;
        (bad || done)(null);
        return;
      }
      done(bs);
    }).catch(function () { done(null); });
  };

  P.fill = function (bs) {
    var e = this.el;
    e.textContent = "";
    build(bs, this.labels).forEach(function (n) { e.appendChild(n); });
    this.tail();
    this.range = null;
    this.touched = false;
    this.hist = [];
    this.at = -1;
    this.orig = this.last = this.ta.value;
    this.clean = toMd(this.model());
    this.empty();
    this.snap();
  };

  P.enter = function (done) {
    var v = this, ta = v.ta, was = ta.value;
    v.load(was, function (ok, why) {
      if (ok && ta.value !== was) ok = false, why = ""; // 等的时候又打了字：别盖掉
      if (ok) {
        var here = document.activeElement === ta; // 等的时候已经点进来了：换过来以后光标还在
        v.el.style.minHeight = Math.max(ta.offsetHeight, 120) + "px";
        ta.hidden = true;
        v.el.hidden = false;
        v.on = true;
        if (here) v.focus();
      }
      done(ok, why);
    });
  };
  P.leave = function () {
    this.sync();
    this.on = false;
    this.el.hidden = true;
    this.ta.hidden = false;
    this.bar.querySelectorAll("[data-ed], [data-ed-menu]").forEach(function (b) { b.classList.remove("on"); b.disabled = false; b.removeAttribute("aria-pressed"); });
    this.bar.querySelector("[data-ed-color]").className = "ed-ink";
  };
  // 输入框被别处改了（恢复草稿、丢弃草稿、发出去以后清空）：重新装。
  P.reload = function () {
    var v = this;
    if (!v.on || v.ta.value === v.last) return;
    v.load(v.ta.value, function (ok) { if (!ok) app.editorTab(v.bar, "write"); });
  };
  P.clear = function () { this.ta.value = ""; this.el.style.minHeight = ""; this.fill([]); };

  P.model = function () { return read(this.el, { ed: true }); };

  // 把现在的内容变成 Markdown 写回输入框。
  P.sync = function () {
    clearTimeout(this.timer);
    this.timer = 0;
    if (!this.on) return; // 没在用：里面的不是正文，写回去会盖掉
    var md = toMd(this.model());
    if (md === this.clean) md = this.orig; // 没改过，或者改了又撤销了：原来的写法一个字不动
    if (md === this.last) return;
    this.ta.value = this.last = md;
    app.draftSoon(this.ta.form);
  };

  P.changed = function (type) {
    var v = this;
    v.tidyRoot();
    v.empty();
    v.sel(); // 记下光标：刚打完字就去点标题，回来时还接在后面
    app.editorWhy(v.bar, "");
    var t = performance.now();
    if (v.slow) { clearTimeout(v.timer); v.timer = setTimeout(function () { v.sync(); }, 250); } else {
      v.sync();
      v.slow = performance.now() - t > 12; // 很长的帖子：停下来再转
    }
    if (type && !/^insert(Text|CompositionText)$|^deleteContent/.test(type)) { v.snap(); return; }
    clearTimeout(v.snapTimer);
    v.snapTimer = setTimeout(function () { v.snap(); }, 500);
  };

  P.empty = function () {
    var e = this.el;
    e.classList.toggle("ve-empty", e.childNodes.length <= 1 && !e.querySelector("img, hr, ul, ol, blockquote, pre, h1, h2, h3, h4, h5, h6, .ve-box, .ve-dice, .ve-up, .fx-center") && !e.textContent.replace(/\u200b/g, ""));
  };

  // 最外层只放整块的元素；最后总留一行空的，在引用、折叠块后面也点得到。
  P.tail = function () {
    var e = this.el, l = e.lastElementChild;
    if (!l || l.tagName !== "DIV" || l.className) e.appendChild(line());
  };
  // 浏览器自己改过以后收拾一下：
  // - 直接放在最外层的字包成一行；一行里面套着列表、另一行的，拆成并排的；
  // - 换行、退出列表时，浏览器会把算出来的颜色字号照抄过来（彩虹字算出来是透明的，抄过来就看不见了），
  //   不是我们那几个值的都去掉。
  P.tidyRoot = function () {
    var v = this, e = v.el;
    e.querySelectorAll("[style]").forEach(function (n) { n.removeAttribute("style"); });
    e.querySelectorAll("font").forEach(function (n) {
      if (n.hasAttribute("color") && !/^#0f000\d$/i.test(n.getAttribute("color"))) n.removeAttribute("color");
      if (n.hasAttribute("face") && !/^['"]?fx-/.test(n.getAttribute("face"))) n.removeAttribute("face");
    });
    // 从折叠块里面选到标题再删，浏览器会把标题或者正文整个删掉：补回来，不然再按回车就出错，发出去也不是折叠块了
    e.querySelectorAll(".ve-box").forEach(function (b) {
      var whole = boxDom(b.getAttribute("data-box") === "hide", "", v.labels), t = kidsOf(b).filter(function (n) { return has(n, "ve-bt"); })[0], k = kidsOf(b).filter(function (n) { return has(n, "ve-bb"); })[0];
      if (!t) b.insertBefore(whole.firstChild, b.firstChild);
      if (!k) b.appendChild(k = whole.lastChild);
      if (!k.firstChild) k.appendChild(line());
    });
    var nested = Array.prototype.filter.call(e.querySelectorAll("div:not([class]), p"), function (d) { return kidsOf(d).some(isBlock); });
    var bare = function (b) { return b === e && !b.firstChild || kidsOf(b).some(function (n) { return !isBlock(n); }); };
    // 引用、居中、折叠块里选中几个字再按回车，浏览器会把里面那层行拆掉，只剩字：也补回来
    var loose = [e].concat(Array.prototype.slice.call(e.querySelectorAll("blockquote, .fx-center, .ve-bb"))).filter(bare);
    if (nested.length || loose.length) {
      v.keep(function () {
        var lay = function (from, before) {
          var d = null;
          kidsOf(from).forEach(function (n) {
            if (isBlock(n)) { d = null; if (before) before.before(n); return; }
            if (n.nodeType === 3 && !d && !n.data.trim()) { n.remove(); return; }
            if (!d) { d = el("div"); (before || n).before(d); }
            d.appendChild(n);
          });
        };
        nested.forEach(function (d) { lay(d, d); d.remove(); });
        loose.forEach(function (b) { lay(b, null); });
      });
    }
    v.tail();
    var s = getSelection(), r = s.rangeCount && s.getRangeAt(0).cloneRange();
    if (!r) return;
    if (r.collapsed) {
      var at = r.startContainer, i = r.startOffset;
      if (at.nodeType === 1 && isBox(at) && at.firstChild && !has(at, "ve-box")) v.caret(at.childNodes[Math.min(i, at.childNodes.length - 1)], false);
      else if (/^[UO]L$/.test(at.tagName) && at.firstChild) v.caret(at.childNodes[Math.max(i - 1, 0)], i > 0); // 火狐退掉空的一项，光标留在列表上，接着打的字会掉到外面
      return;
    }
    // 火狐全选，选中的是最外层的第几块到第几块：挪到里面的字上，不然后面的都当成光标在最前面。最后空着的那行不算选中
    if (r.startContainer !== e && r.endContainer !== e) return;
    if (r.endContainer === e) {
      var z = e.childNodes[Math.max(r.endOffset - 1, 0)];
      r.setEnd(z, z.childNodes.length === 1 && z.firstChild.tagName === "BR" ? 0 : z.childNodes.length);
    }
    if (r.startContainer === e) r.setStart(e.childNodes[Math.min(r.startOffset, e.childNodes.length - 1)], 0);
    v.place(r);
  };

  // ---- 光标和选区 ----

  P.sel = function () {
    var s = getSelection();
    if (s.rangeCount && this.el.contains(s.anchorNode) && this.el.contains(s.focusNode)) this.range = s.getRangeAt(0).cloneRange();
    var r = this.range;
    if (!r || !this.el.contains(r.startContainer) || !this.el.contains(r.endContainer)) { // 还没点过：放在最后
      r = document.createRange();
      r.selectNodeContents(this.el.lastChild);
      r.collapse(true);
      if (this.el.lastChild.textContent) r.selectNodeContents(this.el.lastChild), r.collapse(false);
      this.range = r;
    }
    return r;
  };
  P.focus = function () {
    var r = this.sel(), s = getSelection();
    // 光标已经在里面就别再放一遍：刚点开、还没打字的粗体、颜色只记在光标上，一放就没了
    if (document.activeElement === this.el && s.rangeCount && this.el.contains(s.anchorNode) && this.el.contains(s.focusNode)) return;
    this.el.focus({ preventScroll: true });
    this.pick(r);
  };
  P.pick = function (r) {
    var s = getSelection();
    this.range = r.cloneRange();
    s.removeAllRanges();
    s.addRange(r);
  };
  // 光标挪到 r。没在写的时候（刚点了"图片""表情"）只记下来，不抢焦点；页面上还留着的旧选区要去掉，
  // 不然下一次 sel() 又把它当成现在的位置，接着放的东西就跑到前面去了。
  P.place = function (r) {
    if (document.activeElement === this.el) { this.pick(r); return; }
    var s = getSelection();
    if (s.rangeCount && this.el.contains(s.anchorNode)) s.removeAllRanges();
    this.range = r;
  };
  P.caret = function (n, end) {
    var r = document.createRange();
    r.selectNodeContents(n);
    r.collapse(!end);
    this.place(r);
  };
  // 光标放到屏幕上的这一点：拖东西进来，松手的地方。不在编辑框里的不动。
  P.dropAt = function (x, y) {
    var r = null, d = document;
    if (d.caretPositionFromPoint) {
      var at = d.caretPositionFromPoint(x, y);
      if (at && at.offsetNode) { r = d.createRange(); r.setStart(at.offsetNode, at.offset); r.collapse(true); }
    } else if (d.caretRangeFromPoint) r = d.caretRangeFromPoint(x, y);
    if (r && this.el.contains(r.startContainer) && r.startContainer !== this.el) { this.el.focus({ preventScroll: true }); this.pick(r); }
    else this.focus();
  };
  // 挪动元素以后选区还在原来的字上。
  P.keep = function (fn) {
    var r = this.sel(), a = r.startContainer, i = r.startOffset, b = r.endContainer, j = r.endOffset;
    var out = fn();
    a = a._to || a; // 选区挂在整行上，这一行换成了标题
    b = b._to || b;
    try {
      var n = document.createRange();
      n.setStart(a, Math.min(i, a.nodeType === 3 ? a.length : a.childNodes.length));
      n.setEnd(b, Math.min(j, b.nodeType === 3 ? b.length : b.childNodes.length));
      if (this.el.contains(a) && this.el.contains(b)) this.place(n);
    } catch (e) { /* 那段已经没有了 */ }
    return out;
  };

  var isBox = function (n) { return n.nodeType === 1 && (has(n, "ve") || has(n, "ve-bb") || has(n, "fx-center") || n.tagName === "BLOCKQUOTE"); };
  // 往上找到最近的容器（编辑器、引用、居中、折叠块）里的那一块。
  P.lineOf = function (n) {
    if (n === this.el) return this.el.lastChild;
    while (n.parentNode && !isBox(n.parentNode)) n = n.parentNode;
    return n;
  };
  P.inside = function (sel) {
    var n = this.sel().startContainer, e = n.nodeType === 1 ? n : n.parentNode, hit = e.closest(sel);
    return hit && this.el.contains(hit) && hit !== this.el ? hit : null;
  };
  // 选中的是哪几块：同一个容器里挨着的兄弟。
  P.blocksOf = function () {
    var r = this.sel(), box = r.commonAncestorContainer, a = r.startContainer, b = r.endContainer;
    while (!isBox(box)) box = box.parentNode;
    if (a === box) a = box.childNodes[Math.min(r.startOffset, box.childNodes.length - 1)];
    if (b === box) b = box.childNodes[Math.max(Math.min(r.endOffset, box.childNodes.length) - 1, 0)];
    while (a.parentNode !== box) a = a.parentNode;
    while (b.parentNode !== box) b = b.parentNode;
    var out = [];
    for (var n = a; n; n = n.nextSibling) { out.push(n); if (n === b) break; }
    return out;
  };
  // 选区里的每一行（最里面的块），一行一个范围。
  P.lineRanges = function () {
    var r = this.sel(), out = [];
    Array.prototype.forEach.call(this.el.querySelectorAll("div, p, li, h1, h2, h3, h4, h5, h6"), function (n) {
      if (!r.intersectsNode(n) || n.isContentEditable === false || has(n, "ve-bt")) return;
      var first = kidsOf(n).filter(isBlock)[0];
      if (first === n.firstChild && first) return;
      var x = document.createRange();
      x.selectNodeContents(n);
      if (first) x.setEndBefore(first);
      if (r.compareBoundaryPoints(Range.START_TO_START, x) > 0) x.setStart(r.startContainer, r.startOffset);
      if (r.compareBoundaryPoints(Range.END_TO_END, x) < 0) x.setEnd(r.endContainer, r.endOffset);
      if (!x.collapsed && (x.toString().trim() || x.cloneContents().querySelector("img"))) out.push(x);
    });
    return out;
  };

  // ---- 撤销 ----

  var pathOf = function (root, n, i) {
    var p = [i];
    for (; n !== root; n = n.parentNode) p.unshift(Array.prototype.indexOf.call(n.parentNode.childNodes, n));
    return p;
  };
  P.snap = function () {
    clearTimeout(this.snapTimer);
    var h = this.el.innerHTML, r = this.sel(), top = this.hist[this.at];
    var s = [pathOf(this.el, r.startContainer, r.startOffset), pathOf(this.el, r.endContainer, r.endOffset)];
    if (top && top.h === h) { top.s = s; return; }
    this.hist = this.hist.slice(Math.max(0, this.at - 98), this.at + 1);
    this.hist.push({ h: h, s: s });
    this.at = this.hist.length - 1;
    this.state();
  };
  P.undo = function (d) {
    this.snap();
    var to = this.hist[this.at + d], e = this.el;
    if (!to) return;
    this.at += d;
    e.innerHTML = to.h;
    // 撤销回去的占位，图片可能已经传完了
    var up = this.uploads || {};
    e.querySelectorAll(".ve-up").forEach(function (n) {
      var md = up[n.getAttribute("data-md")];
      if (md !== undefined) { if (md) n.replaceWith(imageOf(md)); else n.remove(); }
    });
    var r = document.createRange(), set = function (p, at) {
      var n = e;
      for (var i = 0; i < p.length - 1 && n.childNodes[p[i]]; i++) n = n.childNodes[p[i]];
      r[at](n, Math.min(p[p.length - 1], n.nodeType === 3 ? n.length : n.childNodes.length));
    };
    set(to.s[0], "setStart");
    set(to.s[1], "setEnd");
    e.focus({ preventScroll: true });
    this.pick(r);
    this.empty();
    this.sync();
    this.state();
  };

  // ---- 按钮 ----

  P.run = function (fn) {
    this.focus();
    this.tidyRoot();
    this.snap();
    var out = fn.call(this);
    this.tidyRoot();
    this.empty();
    this.sync();
    this.snap();
    this.state();
    return out;
  };
  var exec = function (cmd, arg) {
    try { document.execCommand("styleWithCSS", false, false); } catch (e) { /* 有的浏览器没有 */ }
    try { document.execCommand("defaultParagraphSeparator", false, "div"); } catch (e) { /* 同上 */ }
    document.execCommand(cmd, false, arg);
  };
  var rename = function (n, tag) {
    var x = el(tag);
    while (n.firstChild) x.appendChild(n.firstChild);
    n.replaceWith(x);
    n._to = x; // 给 keep 用
    return x;
  };

  // 选中的字是不是每一个都已经是这个颜色（大小、特效）。
  P.fontIs = function (k, val) {
    var attr = { color: "color", size: "size", fx: "face" }[k], r = this.sel(), any = false;
    if (!attr || r.collapsed) return false;
    var want = k === "color" ? colorHex(val) : k === "size" ? SIZES[val] : "fx-" + val;
    var w = document.createTreeWalker(this.el, NodeFilter.SHOW_TEXT), n;
    while ((n = w.nextNode())) {
      if (!r.intersectsNode(n)) continue;
      var from = n === r.startContainer ? r.startOffset : 0, to = n === r.endContainer ? r.endOffset : n.length;
      if (!n.data.slice(from, to).replace(/[\u200b\s]/g, "")) continue;
      for (var f = n.parentNode; f !== this.el && !(f.tagName === "FONT" && f.hasAttribute(attr)); f = f.parentNode);
      if (f === this.el || f.getAttribute(attr).replace(/['"]/g, "").toLowerCase() !== want.toLowerCase()) return false;
      any = true;
    }
    return any;
  };

  P.cmd = function (k, val, ph) {
    var v = this;
    if (k === "undo" || k === "redo") { v.focus(); v.undo(k === "undo" ? -1 : 1); return; }
    if (k === "link") { v.linkForm(); return; }
    v.run(function () {
      if (val && v.fontIs(k, val)) val = ""; // 选中的字全都已经是这样了：去掉
      switch (k) {
        case "bold": case "italic": exec(k); break;
        case "underline": v.flip("underline", "u, ins"); break;
        case "strike": v.flip("strikeThrough", "s, strike, del"); break;
        case "color": exec("foreColor", val ? colorHex(val) : "#0f0000"); break;
        case "size": exec("fontSize", SIZES[val] || "3"); break;
        case "fx": exec("fontName", val ? "fx-" + val : "fx-none"); break;
        case "list": v.hold(function () { v.list("insertUnorderedList"); }); break;
        case "olist": v.hold(function () { v.list("insertOrderedList"); }); break;
        case "head": v.hold(function () { v.head(+val); }); break;
        case "quote": v.hold(function () { v.shell("blockquote", function () { return el("blockquote"); }); }); break;
        case "center": v.hold(function () { v.shell(".fx-center", function () { return el("div", "fx-center"); }); }); break;
        case "code": v.code(ph); break;
        case "clear": v.plain(); break;
      }
    });
    v.was = v.sel().collapsed && v.el.querySelector("font") ? v.inks() : null;
  };

  // 光标外面那层 <font> 写的颜色（color）、大小（size）、特效（face），没有是空的。
  P.font = function (attr) {
    var n = this.sel().startContainer;
    for (n = n.nodeType === 1 ? n : n.parentNode; n !== this.el; n = n.parentNode) if (n.tagName === "FONT" && n.getAttribute(attr)) return n.getAttribute(attr).toLowerCase().replace(/['"]/g, "");
    return "";
  };
  // 接着打的字会是什么样。刚点开、刚关掉还没打字的，问浏览器得到的是我们自己的那几个值；
  // 光标就在有颜色的字里时，得到的是样式表换过的真颜色，要看外面那层写的什么。
  P.pen = function () {
    var v = this, on = function (c) { try { return document.queryCommandState(c); } catch (e) { return false; } };
    var val = function (c) { try { return String(document.queryCommandValue(c)).replace(/['"\s]/g, "").toLowerCase(); } catch (e) { return ""; } };
    var c = val("foreColor").match(/^(?:rgb\(15,0,|#0f000)(\d)\)?$/), z = val("fontSize"), f = val("fontName");
    return {
      bold: on("bold") && (v.font("face") !== "fx-glow" || !!v.inside("b, strong")), // 发光的字本来就粗，不算点开的
      italic: on("italic"), underline: on("underline"), strikeThrough: on("strikeThrough"),
      foreColor: c ? "#0f000" + c[1] : v.font("color") || "#0f0000",
      fontSize: z === "3" ? z : v.font("size") || (/^[256]$/.test(z) && !v.inside(HEAD) ? z : "3"),
      fontName: /^fx-/.test(f) ? f : v.font("face") || "fx-none"
    };
  };
  // 刚点开、刚关掉还没打字的粗体、颜色这些，浏览器只记在光标上，把这一行换成列表、引用就忘了：先记下来，换完了再点回去。
  P.hold = function (fn) {
    var v = this;
    if (!v.sel().collapsed || v.inside("pre")) { fn(); return; }
    var was = v.pen(), head = v.inside(HEAD);
    fn();
    if (head || v.inside(HEAD)) delete was.bold; // 标题自己就是粗的，分不清是不是点开的：粗体不管
    v.dip(was);
  };
  // 接着打的字要是 want 这样，不一样的点一下。
  P.dip = function (want) {
    var now = this.pen();
    Object.keys(want).forEach(function (k) { if (want[k] !== now[k]) exec(k, want[k]); });
  };

  // 下划线、删除线。Safari 里光标在这种字里时关不掉：问它一直说开着，换行、变列表以后又回来，再点也开不了。
  // 关了以后还说开着的，就把光标挪到这一层外面，别的样式照旧。
  P.flip = function (c, tags) {
    var v = this, on = function () { try { return document.queryCommandState(c); } catch (e) { return false; } };
    var was = v.sel().collapsed && on(), n;
    exec(c);
    if (!was || !on() || !v.inside(tags)) return;
    var pen = v.pen(), z = document.createTextNode(ZW), x = document.createRange(), r = v.sel();
    while ((n = v.inside(tags))) {
      x.setStart(r.startContainer, r.startOffset);
      x.setEndAfter(n);
      var rest = x.extractContents();
      n.after(z);
      if (rest.textContent.replace(/\u200b/g, "") || rest.querySelector("img")) z.after(rest);
      r = document.createRange();
      r.setStart(z, 1);
      v.place(r);
    }
    pen[c] = false;
    v.dip(pen);
  };

  // 浏览器会弄丢字的颜色、大小、特效：Safari 在挪整行的字时（变列表、退格把两行并到一起），
  // Chrome、Safari 在又粗又红的字后面关掉红色接着打时，丢的是前面打好的字。动之前记下每个字的，动完缺的补回去。
  var INK = { color: "#0f0000", size: "3", face: "fx-none" }; // 后面是"没有"
  P.inks = function () {
    var w = document.createTreeWalker(this.el, NodeFilter.SHOW_TEXT), out = [], n;
    out.text = "";
    while ((n = w.nextNode())) {
      var a = { n: n, len: n.length };
      for (var p = n.parentNode; p !== this.el; p = p.parentNode) {
        if (p.tagName === "B" || p.tagName === "STRONG") a.b = a.b || p;
        if (p.tagName === "FONT") Object.keys(INK).forEach(function (k) { a[k] = a[k] || p.getAttribute(k) || ""; });
      }
      out.push(a);
      out.text += n.data;
    }
    return out;
  };
  P.mend = function () {
    var was = this.was;
    this.was = null;
    if (was) this.reink(was);
  };
  P.reink = function (was) {
    var v = this, now = v.inks(), more = now.text.length - was.text.length, r = v.sel(), x = document.createRange(), put = [], at = 0;
    var count = function (n, i) { x.selectNodeContents(v.el); x.setEnd(n, i); return x.toString().length; };
    var from = count(r.startContainer, r.startOffset), to = count(r.endContainer, r.endOffset);
    // 光标前面多了（刚打的）或者后面少了（刚删的）几个字，别的都没动；不是这样就不管
    var head = from - Math.max(more, 0);
    if (head < 0 || now.text.slice(0, head) !== was.text.slice(0, head) || now.text.slice(from) !== was.text.slice(from - more)) return;
    now.forEach(function (a) {
      for (var i = 0, len; i < a.len; i += len) {
        var p = at + i, q = p < head ? p : p - more, j = 0;
        len = a.len - i;
        if (p < head) len = Math.min(len, head - p);
        else if (p < from) { len = Math.min(len, from - p); continue; }
        while (q >= was[j].len) q -= was[j++].len;
        len = Math.min(len, was[j].len - q);
        var miss = Object.keys(INK).filter(function (k) { return was[j][k] && was[j][k] !== INK[k] && !a[k]; });
        if (miss.length) put.push({ a: a, i: i, len: len, miss: miss, was: was[j] });
      }
      at += a.len;
    });
    if (!put.length) return;
    put.reverse().forEach(function (o) { // 从后往前切，前面的位置不变
      var n = o.a.n, f = el("font"), b = o.a.b;
      if (o.i + o.len < n.length) n.splitText(o.i + o.len);
      if (o.i) n = n.splitText(o.i);
      o.miss.forEach(function (k) { f.setAttribute(k, o.was[k]); });
      n.replaceWith(f);
      f.appendChild(n);
      if (b && !o.was.b && b.textContent === n.data) { while (b.firstChild) b.parentNode.insertBefore(b.firstChild, b); b.remove(); } // 发光的字本来就粗，它当成了加粗
    });
    var w = document.createTreeWalker(v.el, NodeFilter.SHOW_TEXT), t, y = document.createRange(), a0 = 0, set = false;
    while ((t = w.nextNode())) {
      if (!set && (from === to ? from <= a0 + t.length : from < a0 + t.length)) { y.setStart(t, from - a0); set = true; }
      if (set && to <= a0 + t.length) { y.setEnd(t, to - a0); break; }
      a0 += t.length;
    }
    if (set) v.place(y);
  };

  // 列表：浏览器会换掉文字节点，把光标挪到这一行最前面。按光标前面有几个字放回去。
  P.list = function (cmd) {
    var r = this.sel(), x = document.createRange(), was = this.inks(), w, n;
    if (!r.collapsed || r.startContainer.nodeType !== 3) { exec(cmd); this.reink(was); return; }
    x.selectNodeContents(this.el);
    x.setEnd(r.startContainer, r.startOffset);
    var left = x.toString().length;
    exec(cmd);
    this.reink(was);
    w = document.createTreeWalker(this.el, NodeFilter.SHOW_TEXT);
    while ((n = w.nextNode())) {
      if (left <= n.length) { x.setStart(n, left); x.collapse(true); this.place(x); return; }
      left -= n.length;
    }
  };

  // 标题：选中的每一行换成大标题、小标题，已经是了就换回来。0 是正文。
  P.head = function (n) {
    var v = this, ls = [];
    v.blocksOf().forEach(function (b) { if (b.nodeType === 1 && (/^H\d$/.test(b.tagName) || b.tagName === "DIV" && !b.className)) ls.push(b); });
    var off = !n || ls.every(function (b) { return b.tagName === "H" + n; });
    v.keep(function () { ls.forEach(function (b) { rename(b, off ? "div" : "h" + n); }); });
  };

  // 引用、居中：把选中的几块包起来；已经在里面了就拆掉。
  P.shell = function (sel, make) {
    var v = this, had = v.inside(sel);
    v.keep(function () {
      if (had) { v.unwrap(had); return; }
      var bs = v.blocksOf(), w = make(), into = w.lastChild && has(w.lastChild, "ve-bb") ? w.lastChild : w;
      bs[0].parentNode.insertBefore(w, bs[0]);
      bs.forEach(function (b) { into.appendChild(b); });
      return w;
    });
    return had ? null : v.inside(sel);
  };
  P.unwrap = function (n) {
    var from = has(n, "ve-box") ? n.lastChild : n;
    while (from.firstChild) n.parentNode.insertBefore(from.firstChild, n);
    n.remove();
  };

  // 给选中的字套一个元素（代码、剧透）；没选中字时放一个样子，选中着，直接打字就换掉。
  P.span = function (make, ph) {
    var v = this, rs = v.lineRanges(), last;
    if (!rs.length) {
      var r = v.sel();
      last = make();
      last.textContent = ph || "";
      r.insertNode(last);
    } else {
      rs.forEach(function (x) {
        var w = make();
        w.appendChild(x.extractContents());
        w.querySelectorAll(w.className ? "." + w.className : w.tagName).forEach(function (n) { while (n.firstChild) n.parentNode.insertBefore(n.firstChild, n); n.remove(); });
        x.insertNode(w);
        last = w;
      });
    }
    while (last.nextSibling && last.nextSibling.nodeType === 3 && !last.nextSibling.data) last.nextSibling.remove(); // 拆开文字时剩下的空节点
    if (!last.nextSibling || last.nextSibling.tagName === "BR") last.after(ZW); // 不然光标出不来，接着打的字都在里面
    var s = document.createRange();
    s.selectNodeContents(last);
    v.pick(s);
    return last;
  };
  P.loosen = function (n) {
    this.keep(function () { while (n.firstChild) n.parentNode.insertBefore(n.firstChild, n); n.remove(); });
  };

  P.code = function (ph) {
    var v = this, n = v.inside("pre");
    if (n) { // 代码块换回一行一行的字
      var ls = preText(n).replace(/\n$/, "").split("\n").map(function (x) { return line(x ? [{ x: x, m: {} }] : []); });
      ls.forEach(function (x) { n.parentNode.insertBefore(x, n); });
      n.remove();
      v.caret(ls[ls.length - 1], true);
      return;
    }
    if ((n = v.inside("code"))) { v.loosen(n); return; }
    var bs = v.blocksOf(), r = v.sel();
    if (bs.length > 1 || r.collapsed && !bs[0].textContent.replace(/\u200b/g, "") && !bs[0].querySelector("img")) {
      var pre = el("pre");
      pre.textContent = bs.map(function (b) { return b.nodeType === 1 && /^[UO]L$/.test(b.tagName) ? Array.prototype.map.call(b.querySelectorAll("li"), function (l) { return l.textContent; }).join("\n") : preText(b).replace(/\n$/, ""); }).join("\n").replace(/\u200b/g, "");
      if (!pre.textContent) pre.appendChild(el("br"));
      bs[0].parentNode.insertBefore(pre, bs[0]);
      bs.forEach(function (b) { b.remove(); });
      v.caret(pre, true);
      return;
    }
    v.span(function () { return el("code"); }, ph);
  };

  // 清除格式：字的格式全去掉，标题换回正文。没选中时是光标所在的这一行。
  P.plain = function () {
    var v = this, r = v.sel(), one = r.collapsed;
    if (one) { var x = document.createRange(); x.selectNodeContents(v.lineOf(r.startContainer)); v.pick(x); }
    v.head(0);
    exec("removeFormat");
    exec("unlink");
    var q = v.sel();
    v.keep(function () {
      v.el.querySelectorAll("code, .ve-sp, font, b, i, u, strike, s, a").forEach(function (n) {
        if (!q.intersectsNode(n) || n.closest("pre")) return;
        while (n.firstChild) n.parentNode.insertBefore(n.firstChild, n);
        n.remove();
      });
    });
    if (one) { var c = v.sel().cloneRange(); c.collapse(false); v.pick(c); }
  };

  P.spoiler = function (isBlock, ph, word) {
    var v = this;
    v.run(function () {
      if (!isBlock) {
        var s = v.inside(".ve-sp");
        if (s) v.loosen(s); else v.span(function () { return el("span", "ve-sp"); }, ph);
        return;
      }
      var had = v.inside(".ve-box");
      if (had && (had.getAttribute("data-box") === "hide") === (word === "hide")) { v.keep(function () { v.unwrap(had); }); return; }
      v.shell(".ve-none", function () { return boxDom(word === "hide", "", v.labels); });
    });
  };

  // ---- 放东西进来 ----

  // 在光标处放几块。own 为真时单独占一行（图片、骰子、引用），光标落到下一行；不然接在光标所在的字中间（粘贴）。
  P.put = function (bs, own) {
    var v = this, r = v.sel();
    if (!r.collapsed && document.activeElement === v.el) { exec("delete"); v.tidyRoot(); r = v.sel(); }
    r.collapse(false);
    if (!bs.length) return;
    var pre = v.inside("pre"), li = v.inside("li"), title = v.inside(".ve-bt"), n, last;
    var plainOnly = function () { return bs.map(function (b) { return b.r ? b.r.map(function (x) { return x.x || x.e || ""; }).join("") : b.x || ""; }).join(pre ? "\n" : " "); };
    if (pre && !own || title) {
      n = document.createTextNode(plainOnly());
      if (pre && !pre.textContent) { pre.textContent = ""; r.selectNodeContents(pre); } // 空代码块里占位的换行
      r.insertNode(n);
      v.after(n);
      return;
    }
    if (!pre && (bs.length === 1 && bs[0].t === "line" && (!own || li))) { // 一行字：直接接在里面
      var f = document.createDocumentFragment();
      inlineDom(bs[0].r, f, 0);
      last = f.lastChild;
      r.insertNode(f);
      v.after(last);
      return;
    }
    var cur = v.lineOf(r.startContainer), nodes = build(bs, v.labels), rest = null, out = false;
    // 引用、居中、折叠块里的骰子不会掷，只是一行字：放到它们后面。
    if (bs[0].t === "dice") while (cur.parentNode !== v.el) { cur = cur.parentNode; out = true; }
    if (!out && !li && !pre && cur.nodeType === 1 && /^(DIV|H\d|P)$/.test(cur.tagName) && !has(cur, "ve-dice") && !has(cur, "ve-box")) {
      var x = document.createRange();
      x.selectNodeContents(cur);
      x.setStart(r.startContainer, r.startOffset);
      rest = x.extractContents();
      if (!rest.textContent.replace(/\u200b/g, "") && !rest.querySelector("img, .ve-up")) rest = null;
    }
    nodes.forEach(function (x) { cur.parentNode.insertBefore(x, null); });
    var at = cur.nextSibling === nodes[0] ? null : cur.nextSibling;
    nodes.forEach(function (x) { cur.parentNode.insertBefore(x, at); });
    // 粘贴：第一行接在光标前面的字后面
    if (!own && bs[0].t === "line" && !li && !pre) {
      while (nodes[0].firstChild) cur.appendChild(nodes[0].firstChild);
      cur.querySelectorAll(":scope > br").forEach(function (b) { b.remove(); });
      nodes[0].remove();
      nodes[0] = cur;
    } else if (!li && !pre && !cur.textContent.replace(/\u200b/g, "") && !cur.querySelector("img, .ve-up") && cur.tagName === "DIV" && !cur.className) cur.remove();
    last = nodes[nodes.length - 1];
    if (!own && bs[bs.length - 1].t === "line") {
      v.caret(last, true);
      if (rest) { var c = last.lastChild; last.appendChild(rest); v.after(c); }
      return;
    }
    var next = el("div");
    if (rest) next.appendChild(rest);
    else if (last.nextSibling && last.nextSibling.tagName === "DIV" && !last.nextSibling.className && !last.nextSibling.textContent) { v.caret(last.nextSibling, false); return; }
    else next.appendChild(el("br"));
    last.after(next);
    v.caret(next, false);
  };
  // 光标放在 n 后面。
  P.after = function (n) {
    var r = document.createRange();
    if (n.nodeType === 3) r.setStart(n, n.length); else r.setStartAfter(n);
    r.collapse(true);
    this.place(r);
  };
  // 不抢焦点地放东西：手机上一聚焦就弹出键盘，把表情面板挤走了。
  P.drop = function (bs, own, focus) {
    var v = this;
    if (focus || document.activeElement === v.el) { v.run(function () { v.put(bs, own); }); return; }
    v.snap();
    v.put(bs, own);
    v.tail();
    v.empty();
    v.sync();
    v.snap();
  };

  // 传好的东西放进来的样子：图片，或者一个附件的链接。
  function imageOf(md) {
    var f = md.match(/^\[(.*)\]\((\/files\/[0-9a-z]+)\)$/);
    if (f) return inlineDom([{ x: f[1].replace(/\\([!-\/:-@[-`{-~])/g, "$1"), m: { a: f[2] } }], document.createDocumentFragment(), 0);
    var m = md.match(/^!\[([^\]]*)\]\((.*)\)$/);
    return runDom(m ? { img: m[2].replace(/^<|>$/g, ""), alt: m[1], m: {} } : { x: md, m: {} });
  }
  P.emoji = function (btn, focus) {
    var img = btn.querySelector("img"), big = btn.hasAttribute("data-sticker");
    this.drop([{ t: "line", r: [{ e: btn.getAttribute("data-emoji"), src: img.getAttribute("src"), big: big, m: {} }] }], big, focus);
  };
  // 光标前面的字对得上 re（最后一截是打到一半的 @名字）时，说打了什么、@ 是这一行的第几个字、在屏幕上哪里。
  // 代码、折叠块的标题里不算。app.js 的"写 @ 时提示名字"用。
  P.typing = function (re) {
    var s = getSelection();
    if (!s.rangeCount || !s.isCollapsed || !this.el.contains(s.anchorNode) || s.anchorNode.nodeType !== 3 || this.inside("pre, code, .ve-bt")) return null;
    var n = s.anchorNode, i = s.anchorOffset, r = document.createRange();
    r.setStart(this.lineOf(n), 0);
    r.setEnd(n, i);
    var before = r.toString(), m = re.exec(before.slice(-40));
    if (!m || i <= m[1].length) return null;
    r.setStart(n, i - m[1].length - 1);
    r.setEnd(n, i - m[1].length);
    return { q: m[1], from: before.length - m[1].length - 1, rect: r.getBoundingClientRect() };
  };
  // 光标前面的 n 个字换成 text，后面空一格；本来就空着的不再多空。
  P.complete = function (n, text) {
    this.run(function () {
      var r = this.sel(), t = r.startContainer, i = r.startOffset;
      if (t.nodeType !== 3 || i < n) return;
      var gap = /^[ \u00a0]/.test(t.data.slice(i));
      r = document.createRange();
      r.setStart(t, i - n);
      r.setEnd(t, i + (gap ? 1 : 0));
      this.pick(r);
      exec("insertText", text + " ");
    });
  };
  P.dice = function (md) { this.drop([{ t: "dice", x: md.replace(/^\/roll\s*/, "") || "1d100" }], true, true); };
  P.upload = function (tag) { this.drop([{ t: "line", r: [{ raw: tag, m: {} }] }], true); };
  P.uploaded = function (tag, md) {
    var v = this;
    (v.uploads = v.uploads || {})[tag] = md;
    if (!v.on) return; // 现在用的是 Markdown，输入框里的由 app.js 换
    v.el.querySelectorAll(".ve-up").forEach(function (n) {
      if (n.getAttribute("data-md") !== tag) return;
      if (md) n.replaceWith(imageOf(md));
      else { var l = v.lineOf(n); n.remove(); if (!l.firstChild) l.appendChild(el("br")); }
    });
    v.empty();
    v.sync();
    v.snap();
  };
  // 引用某一楼：同一段引用不重复放。
  P.quote = function (md) {
    var v = this, fresh = !v.touched;
    v.ask(md, function (bs) {
      if (!v.on) return;
      if (!bs) { app.editorTab(v.bar, "write"); app.insertQuote(v.ta, md); return; } // 没连上：换到输入框里放
      var id = strip(bs);
      if (v.model().some(function (b) { return b.t === "quote" && strip([b]) === id; })) return;
      if (fresh) v.caret(v.el.lastChild, true);
      v.drop(bs, true, true);
    });
  };

  P.paste = function (e) {
    var cd = e.clipboardData, v = this;
    if (!cd) return;
    e.preventDefault();
    var html = cd.getData("text/html"), text = cd.getData("text/plain"), btn = v.uploadBtn();
    if (cd.files && cd.files.length && !text && btn) { app.uploadFiles(v.ta, btn, cd.files); return; }
    v.insert(html, text);
  };

  // 把别处来的一段放到光标那里：有格式的只留认得的，没有的一行一行放。
  P.insert = function (html, text) {
    var v = this, bs = [];
    text = text.replace(/\r\n?/g, "\n");
    if (v.inside("pre")) { // 代码块里原样放：空格、制表符一个都不能动
      if (text) v.run(function () { v.put([{ t: "pre", x: text.replace(/\n+$/, "") }], false); });
      return;
    }
    if (html) {
      var body = new DOMParser().parseFromString(html, "text/html").body, box = body.children.length === 1 && body.firstElementChild;
      var css = box && box.getAttribute("style") || "";
      // 从代码编辑器里复制的几行：外面一层等宽、保留空白的 div。当成代码块，不然缩进全没了。
      if (/white-space:\s*pre/i.test(css) && /font-family:[^;]*(mono|consol|menlo|courier)/i.test(css) && /\n/.test(text.trim())) bs = [{ t: "pre", x: text.replace(/\s+$/, "") }];
      else bs = read(body, { paste: true });
    }
    if (!bs.length) {
      var ls = [];
      lines([].concat.apply([], text.replace(/\n+$/, "").split("\n").map(function (l, i) { return (i ? [{ nl: 1 }] : []).concat(l ? [{ x: l, m: {} }] : []); })).concat([{ nl: 1 }]), ls, { ed: true });
      bs = norm(ls);
    }
    if (bs.length) v.run(function () { v.put(bs, false); });
  };

  // ---- 键盘 ----

  P.key = function (e) {
    var v = this, k = (e.key || "").toLowerCase();
    if (e.isComposing) return;
    if ((e.ctrlKey || e.metaKey) && !e.altKey) {
      if (k === "enter") {
        e.preventDefault();
        v.sync();
        var f = v.ta.form;
        if (f) { if (f.requestSubmit) f.requestSubmit(); else f.submit(); }
        return;
      }
      var c = { b: "bold", i: "italic", u: "underline", k: "link", z: e.shiftKey ? "redo" : "undo", y: "redo" }[k];
      if (!c || e.shiftKey && k !== "z") return;
      e.preventDefault();
      v.cmd(c);
      return;
    }
    var r = v.sel();
    // 刚盖住的字还选中着，按一下右键就到外面：不然接着打的字也盖在里面。
    if (k === "arrowright" && !e.shiftKey && !e.altKey && !r.collapsed) {
      var sp = v.inside(".ve-sp, code"), nx = sp && !v.inside("pre") && sp.nextSibling;
      if (nx && nx.nodeType === 3 && nx.data.charAt(0) === ZW && r.toString() === sp.textContent) {
        e.preventDefault();
        r = document.createRange();
        r.setStart(nx, 1);
        v.pick(r);
        return;
      }
    }
    if (k !== "enter" && k !== "backspace") return;
    if (!r.collapsed) return;
    var pre = v.inside("pre"), title = v.inside(".ve-bt"), cur = v.lineOf(r.startContainer), box = cur.parentNode;
    if (k === "enter") {
      if (title) { e.preventDefault(); v.caret(title.nextSibling.firstChild, false); return; }
      if (pre) { // 代码里换行；最后空了一行再按就出来
        e.preventDefault();
        v.run(function () {
          // 光标前面、后面的字要在放换行之前取：范围是活的，放进去以后新的换行也算在后面里了。
          var all = preText(pre), q = v.sel(), x = document.createRange();
          x.selectNodeContents(pre);
          x.setEnd(q.startContainer, q.startOffset);
          var before = x.toString();
          x.selectNodeContents(pre);
          x.setStart(q.startContainer, q.startOffset);
          var after = x.toString();
          if (!e.shiftKey && !after.trim() && /\n$/.test(before) && before.trim()) {
            pre.textContent = all.replace(/\n+$/, "");
            var out = pre.nextSibling && pre.nextSibling.tagName === "DIV" && !pre.nextSibling.className ? pre.nextSibling : line();
            if (!out.parentNode) pre.after(out);
            v.caret(out, false);
            return;
          }
          var nl = document.createTextNode("\n");
          q.insertNode(nl);
          if (!after && (!pre.lastChild || pre.lastChild.tagName !== "BR")) pre.appendChild(el("br")); // 最后的空行要有它才看得见
          v.after(nl);
        });
        return;
      }
      // 引用、居中、折叠块里空着一行再按回车：出来
      if (!e.shiftKey && box !== v.el && isBox(box) && cur.tagName === "DIV" && !cur.className && !cur.textContent.replace(/\u200b/g, "") && !cur.querySelector("img") && box.childNodes.length > 1 && cur === box.lastChild) {
        e.preventDefault();
        v.run(function () {
          var w = has(box, "ve-bb") ? box.parentNode : box;
          w.after(cur);
          v.caret(cur, false);
        });
        return;
      }
      exec("defaultParagraphSeparator", "div");
      return;
    }
    // 退格：在引用、居中、折叠块、标题、代码块的最前面，拆掉它
    var at = document.createRange();
    at.selectNodeContents(title || pre || cur);
    at.setEnd(r.startContainer, r.startOffset);
    if (at.toString().replace(/\u200b/g, "") || at.cloneContents().querySelector("img, .ve-up")) return;
    var w = title ? title.parentNode : null;
    if (!w && !pre && box !== v.el && isBox(box) && cur === box.firstChild && !v.inside("li")) w = has(box, "ve-bb") ? box.parentNode : box;
    if (w) { e.preventDefault(); v.run(function () { var first = has(w, "ve-box") ? w.lastChild.firstChild : null; v.keep(function () { v.unwrap(w); }); if (title && first) v.caret(first, false); }); }
    else if (pre) { e.preventDefault(); v.run(function () { v.code(); }); }
    else if (/^H\d$/.test(cur.tagName)) { e.preventDefault(); v.run(function () { v.head(0); }); }
  };

  // ---- 链接 ----
  // 按钮下面弹出来两个框：显示的字、网址。选中了字就先填上；光标在链接里就改那个链接。

  P.linkForm = function () {
    var v = this, f = v.bar.querySelector("[data-ed-link]");
    if (!f) return;
    var a = v.inside("a"), r = v.sel(), text = f.querySelector("[data-link-text]"), url = f.querySelector("[data-link-url]");
    v.linkAt = { a: a, r: r.cloneRange() };
    text.value = a ? a.textContent : r.toString().replace(/\u200b/g, "").replace(/\s+/g, " ").trim();
    url.value = a ? a.getAttribute("href") : "";
    if (!a && /^https?:\/\/\S+$/i.test(text.value)) { url.value = text.value; text.value = ""; }
    f.querySelector('[data-link="off"]').hidden = !a;
    f.hidden = false;
    url.classList.remove("bad");
    (url.value ? text : url).focus();
  };
  P.linkDone = function (how) {
    var v = this, f = v.bar.querySelector("[data-ed-link]"), at = v.linkAt;
    if (!f || f.hidden || !at) return;
    var text = f.querySelector("[data-link-text]").value.trim(), box = f.querySelector("[data-link-url]"), url = box.value.trim();
    if (how === "ok") {
      if (/^\/\//.test(url)) url = "https:" + url; // //example.com 是别的网站，不是站内的地址
      if (url && !/^(https?:\/\/|mailto:|\/|#)/i.test(url)) url = /^[^\s@/]+@[^\s@/]+$/.test(url) ? "mailto:" + url : "https://" + url;
      if (!/^(https?:\/\/[^\s/]+|mailto:\S|\/|#)/i.test(url)) { box.classList.add("bad"); box.focus(); return; }
    }
    f.hidden = true;
    v.range = at.r;
    v.focus();
    if (how === "cancel") return;
    v.run(function () {
      if (how === "off") { if (at.a) v.loosen(at.a); return; }
      if (at.a) {
        at.a.setAttribute("href", url);
        if (text && text !== at.a.textContent) at.a.textContent = text;
        v.after(at.a);
        return;
      }
      if (!at.r.collapsed && text === at.r.toString().replace(/\u200b/g, "").replace(/\s+/g, " ").trim()) {
        exec("createLink", url);
        var made = v.inside("a");
        if (made) v.after(made);
        return;
      }
      v.put([{ t: "line", r: [{ x: text || url, m: text && text !== url ? { a: url } : {} }] }], false);
    });
  };

  // ---- 按钮的样子跟着光标变 ----

  P.state = function () {
    var v = this;
    if (!v.on) return;
    var q = function (c) { try { return document.queryCommandState(c); } catch (e) { return false; } }, live = document.activeElement === v.el;
    var on = {
      bold: live && q("bold") && !v.inside(HEAD), italic: live && q("italic"), underline: live && q("underline"), strike: live && q("strikeThrough"),
      quote: !!v.inside("blockquote"), center: !!v.inside(".fx-center"), list: !!v.inside("ul"), olist: !!v.inside("ol"),
      link: !!v.inside("a"), code: !!v.inside("code, pre")
    };
    var c = v.font("color"), z = v.font("size"), f = v.font("face"), h = v.inside(HEAD);
    var now = {
      color: /^#0f000[1-9]$/.test(c) ? COLORS[+c.charAt(6) - 1] : "", size: Object.keys(SIZES).filter(function (k) { return SIZES[k] === z; })[0] || "",
      fx: f && f !== "fx-none" ? f.slice(3) : "", head: h ? h.tagName.charAt(1) : ""
    };
    v.bar.querySelectorAll("[data-ed]").forEach(function (b) {
      var k = b.getAttribute("data-ed"), val = b.getAttribute("data-v");
      if (k === "undo" || k === "redo") { b.disabled = !v.hist[v.at + (k === "undo" ? -1 : 1)]; return; }
      if (k === "clear") return;
      var x = val === null ? !!on[k] : k === "head" && val === "0" ? !now.head : now[k] === val;
      b.classList.toggle("on", x);
      b.setAttribute("aria-pressed", x ? "true" : "false");
    });
    v.bar.querySelectorAll("[data-ed-menu]").forEach(function (m) { m.classList.toggle("on", !!now[m.getAttribute("data-ed-menu")]); });
    var bar = v.bar.querySelector("[data-ed-color]");
    if (bar) bar.className = "ed-ink" + (now.color ? " fx-" + now.color : "");
  };

  var active = function () {
    var out = null;
    document.querySelectorAll("[data-editor]").forEach(function (b) { var ta = $(b.getAttribute("data-editor")); if (ta && ta._ve && ta._ve.on) out = out || ta._ve; });
    return out;
  };
  var $ = function (s) { return document.querySelector(s); };
  var tick = false;
  document.addEventListener("selectionchange", function () {
    if (tick) return;
    tick = true;
    requestAnimationFrame(function () {
      tick = false;
      var v = active(), s = getSelection();
      if (!v || !s.rangeCount || !v.el.contains(s.anchorNode)) return;
      v.sel();
      v.state();
    });
  });

  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("[data-link]"), v = b && active();
    if (v) v.linkDone(b.getAttribute("data-link"));
  });
  document.addEventListener("keydown", function (e) {
    var f = e.target.closest && e.target.closest("[data-ed-link]"), v = f && active();
    if (!v || e.isComposing) return;
    if (e.key === "Enter" && e.target.tagName === "INPUT") { e.preventDefault(); v.linkDone("ok"); }
    if (e.key === "Escape") { e.preventDefault(); v.linkDone("cancel"); }
  });

  // 发表、离开页面之前把还没转的转完。要比 app.js 存草稿、HTMX 收表单早。
  var flush = function () { var v = active(); if (v && v.timer) v.sync(); };
  document.addEventListener("submit", flush, true);
  window.addEventListener("pagehide", flush, true);
  document.addEventListener("visibilitychange", flush, true);
  window.addEventListener("pageshow", function () { setTimeout(function () { var v = active(); if (v) v.reload(); }, 0); }); // 浏览器后退时把输入框填回去了

  // ---- 开始 ----

  function start(root) {
    (root || document).querySelectorAll("[data-editor]").forEach(function (bar) {
      var ta = $(bar.getAttribute("data-editor"));
      if (!ta || ta._ve) return;
      ta._ve = new VE(ta, bar);
      bar.querySelector('[data-ed-tab="visual"]').hidden = false;
      if (app.editorPref() !== "write") app.editorTab(bar, "visual");
    });
  }
  start();
  document.addEventListener("htmx:load", function (e) { start(e.detail.elt); });
  window.ssEditorTest = { read: read, toMd: toMd, build: build, strip: strip }; // 给测试脚本用
})();
