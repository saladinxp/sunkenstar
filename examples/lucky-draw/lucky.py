#!/usr/bin/env python3
"""幸运转盘：一个外接应用的例子。会员花 5 星砂转一次，中了得星砂。在论坛首页的卡片上点一下就转，也能用论坛账号登录到这里来转。

只用 Python 标准库（3.9 以上），一个文件。怎么跑看同一个目录的 README.md。
这是给人看懂怎么接的，不是给人直接拿去开张的：登录着的人记在内存里，重启就要重新登录；
中了多少记在 SQLite 里，断在半路的那一把下次接着发，不会多扣也不会多发。

A lucky wheel: a sample connected app. Members spend 5 stardust per spin, from a card on the forum's front
page or by signing in here with their forum account. Standard library only. See README.md next to this file.
"""
import base64
import hashlib
import hmac
import html
import json
import os
import random
import secrets
import sqlite3
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from http.cookies import SimpleCookie
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

FORUM = os.environ.get("FORUM_URL", "").rstrip("/")  # 论坛的网址
CLIENT_ID = os.environ.get("CLIENT_ID", "")  # 后台“外接应用”里写着
SECRET = os.environ.get("CLIENT_SECRET", "")  # ssapp_ 开头的那一串，只给你看一次。只放在服务器上
SELF = os.environ.get("SELF_URL", "http://127.0.0.1:9100").rstrip("/")  # 这个程序自己的网址
PORT = int(os.environ.get("PORT", "9100"))
DB = os.environ.get("DB", "lucky.db")
AGENT = "lucky-draw/1.0"  # 报上自己的名字，换成你的。不写就是 Python-urllib，Cloudflare 默认会把它拦在论坛外面

COST = 5  # 转一次多少
PRIZES = [(55, 0), (30, 5), (12, 10), (3, 50)]  # (多大机会, 中多少星砂)。平均每次发出去 4.2，比收的少，星砂不会越来越多
CALLBACK = SELF + "/back"  # 要和后台登记的“登录后跳回的地址”一模一样

waiting = {}  # state -> 浏览器里的那个随机数：跳去登录、还没回来的
people = {}  # 登录着的：cookie -> {"id", "name", "form"}
lock = threading.Lock()  # 一次转一个，省得同一个人连点两下
face = {"places": [], "image": ""}  # 站长让在哪几个地方放卡片；转盘图传到论坛以后的地址
fresh = threading.Event()  # 有人转过了，首页那张该换了


# ---- 和论坛说话 ----


class Refused(Exception):
    """论坛没答应。code 见接口说明，比如 not_enough（星砂不够）、not_allowed（没同意过）。"""

    def __init__(self, code, text):
        super().__init__(text)
        self.code = code


def call(method, path, body=None, token=SECRET, form=False):
    """调论坛的接口。密钥当令牌一样放在请求头里。body 是 bytes 时原样发，传图用。"""
    req = urllib.request.Request(FORUM + path, method=method, headers={"Accept": "application/json", "User-Agent": AGENT})
    if form:  # 只有换令牌那一步是表单，用 client_id 和密钥做 Basic 认证
        basic = base64.b64encode(f"{CLIENT_ID}:{SECRET}".encode()).decode()
        req.add_header("Authorization", "Basic " + basic)
        req.data = urllib.parse.urlencode(body).encode()
    else:
        req.add_header("Authorization", "Bearer " + token)
        if isinstance(body, bytes):
            req.add_header("Content-Type", "image/png")
            req.data = body
        elif body is not None:
            req.add_header("Content-Type", "application/json")
            req.data = json.dumps(body).encode()
    try:
        with urllib.request.urlopen(req, timeout=10) as res:
            return json.load(res)
    except urllib.error.HTTPError as e:
        try:
            err = json.load(e)["error"]
            code, text = (err["code"], err["message"]) if isinstance(err, dict) else (err, err)
        except (ValueError, KeyError):
            code, text = "http", f"HTTP {e.code}，回话的可能不是论坛，是它前面的 Cloudflare 或者别的防火墙"
        if e.code >= 500 or e.code == 429:
            raise OSError(text) from e  # 论坛出了错或者说太快了，跟没连上一样：以前那一笔做没做过不知道，留着原样再发
        raise Refused(code, text) from e


def coins(who, amount, key, reason):
    """加（正数）减（负数）星砂。同一个 key 只算一次，所以没收到回应就放心原样再发。"""
    return call("POST", f"/api/v1/members/{who}/coins", {"amount": amount, "key": key, "reason": reason})


# ---- 转盘 ----


def db():
    d = sqlite3.connect(DB, timeout=10)
    d.execute("create table if not exists spins (key text primary key, who int, won int, step text)")
    for more in ("name text default ''", "at int default 0"):  # 以前的版本没有这两样，补上
        try:
            d.execute("alter table spins add column " + more)
        except sqlite3.OperationalError:
            pass
    return d


def spin(who, name, key=""):
    """转一次，返回中了多少。先把这一把记下来再扣钱，断在哪一步都接得上。

    key 是论坛给这次点击的编号：他没等到结果又点了“再试一次”，来的还是同一个，就还他上次那一把的结果。"""
    with lock:
        with db() as d:
            row = d.execute("select key, won, step from spins where key=?", (key,)).fetchone()
            if row and row[2] == "done":
                return row[1]
            row = row or d.execute("select key, won, step from spins where who=? and step!='done'", (who,)).fetchone()
            if row:  # 上一把没弄完：可能扣了没发。同一个 key 接着做
                key, won = row[0], row[1]
            else:
                key, won = key or "spin-" + secrets.token_hex(8), random.choices([p[1] for p in PRIZES], [p[0] for p in PRIZES])[0]
                d.execute("insert into spins values (?,?,?,'new',?,?)", (key, who, won, name, int(time.time())))
        try:
            coins(who, -COST, key, "转盘")
        except Refused:  # 星砂不够、取消了同意：一点没扣，这一把不算
            with db() as d:
                d.execute("delete from spins where key=?", (key,))
            raise
        if won:
            try:
                coins(who, won, key + "-won", "转盘中奖")
            except Refused:  # 比如到了后台设的每天上限：把刚扣的退回去
                call("POST", f"/api/v1/members/{who}/refund", {"key": key, "reason": "奖发完了，退回"})
                with db() as d:
                    d.execute("update spins set won=0, step='done' where key=?", (key,))
                raise
        with db() as d:
            d.execute("update spins set step='done' where key=?", (key,))
    if won >= 50:  # 大奖在论坛里也说一声。说不成不要紧
        try:
            call("POST", f"/api/v1/members/{who}/notifications", {"text": f"转盘中了 {won} 星砂！", "link": SELF + "/", "key": key})
        except (Refused, OSError):
            pass
    fresh.set()  # 卡片上的“谁刚转中了”跟着换，不让他等
    threading.Thread(target=show_member, args=(who,), daemon=True).start()
    return won


# ---- 在论坛里露面 ----
# 卡片长什么样由论坛画，这里只给字、数和图。站长在后台打开了哪几个地方，就能放在哪几个地方。


def card():
    """大家看到的那张。"""
    with db() as d:
        day = int(time.time()) - 86400
        many = d.execute("select count(distinct who) from spins where step='done' and at>?", (day,)).fetchone()[0]
        last = d.execute("select who, max(at) from spins where step='done' and at>? group by who order by 2 desc limit 3", (day,)).fetchall()
        best = d.execute("select name, won from spins where step='done' and won>0 and at>? order by won desc, at desc limit 1", (day,)).fetchone()
    c = {"title": "幸运转盘", "icon": "wheel", "color": "gold", "text": "最多能中 ==50 星砂==",
         "buttons": [{"id": "spin", "text": "转一次", "note": f"{COST} 星砂", "busy": "转着呢"}]}
    if face["image"]:
        c["image"] = face["image"]
    if best:
        c["text"] = f"**{best[0]}** 今天转中了 =={best[1]} 星砂=="
        c["people"], c["people_text"] = [w for w, _ in last], f"今天 {many} 人转过"
    return c


def show(place, c, **more):
    """把一张卡片发上去，站长没打开这个地方就不发。发不成不要紧，下次再发。"""
    try:
        if place in face["places"]:
            call("POST", "/api/v1/cards", {"place": place, "card": c, **more})
    except (Refused, OSError) as e:
        print("卡片没发上去：", e, flush=True)


def show_member(who):
    """在他的主页上写一行。他不想露出来的话，在论坛的设置里能收掉。"""
    with db() as d:
        n, top = d.execute("select count(*), max(won) from spins where who=? and step='done'", (who,)).fetchone()
    line = {"title": "幸运转盘", "icon": "wheel", "color": "gold", "text": f"转过 {n} 次，还没中过"}
    if top:
        line["text"], line["number"] = f"转过 {n} 次，最多一次转中", {"value": str(top), "after": "星砂"}
    show("user", line, member_id=who)


def keep_showing():
    """首页那张：有人转过就换，最多三秒一次（论坛的接口有次数限制，留给扣星砂用）。一小时看一次站长开了哪几个地方。"""
    look = 0
    while True:
        if time.time() >= look:
            look = time.time() + 3600
            try:
                face["places"] = call("GET", "/api/v1/me")["app"]["card_places"]
                if face["places"] and not face["image"]:
                    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "wheel.png"), "rb") as f:
                        face["image"] = call("POST", "/api/v1/images", f.read())["url"]
            except (Refused, OSError) as e:
                print("问不到论坛：", e, flush=True)
        show("home", card(), minutes=180)  # 三小时没有新的，论坛就画成灰的
        time.sleep(3)
        fresh.wait(max(1, look - time.time()))
        fresh.clear()


def pressed(e):
    """有人在卡片上点了按钮。回一张卡片，只给他看；要换大家看的，另外去发（show）。"""
    who, c = e["data"]["member"], card()
    try:
        won = spin(who["id"], who["name"], e["id"])
    except Refused as x:
        if x.code == "not_enough":
            return {"need": COST}  # 星砂不够，怎么说由论坛写好
        c["text"] = str(x)
        return {"card": c}
    del c["text"]
    c.pop("people", None), c.pop("people_text", None)
    if won:
        c["number"] = {"before": "中了", "value": str(won), "after": "星砂", "win": True}
    else:
        c["text"] = "**没中**，再来一次？"
    c["buttons"][0]["text"] = "再转一次"
    return {"card": c}


# ---- 网页 ----

PAGE = """<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>幸运转盘</title><style>body{font:16px/1.7 system-ui;max-width:26em;margin:12vh auto;padding:0 20px;text-align:center}
button,.b{font:inherit;padding:.5em 1.4em;border:0;border-radius:8px;background:#2f6f9f;color:#fff;text-decoration:none;cursor:pointer}
.b2{background:none;color:#567;padding:.3em}</style><h1>幸运转盘</h1>%s</html>"""


class Web(BaseHTTPRequestHandler):
    def me(self):
        c = SimpleCookie(self.headers.get("Cookie", "")).get("lucky")
        return (c.value, people.get(c.value)) if c else ("", None)

    def send(self, body, status=200):
        self.send_response(status)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write((PAGE % body).encode())

    def go(self, to, cookie=""):
        self.send_response(303)
        self.send_header("Location", to)
        if cookie:
            secure = "; Secure" if SELF.startswith("https:") else ""
            self.send_header("Set-Cookie", f"{cookie}; Path=/; HttpOnly; SameSite=Lax{secure}")
        self.end_headers()

    def home(self, say="", status=200):
        _, me = self.me()
        if not me:
            return self.send(f'<p>{html.escape(say)}</p><p><a class="b" href="/login">用论坛账号登录</a></p>', status)
        left = call("GET", f"/api/v1/members/{me['id']}").get("coins")  # 他取消了同意就没有这一项
        act = '<p><a class="b" href="/login">重新登录一下</a></p>' if left is None else (
            f'<form method="post" action="/spin"><input type="hidden" name="form" value="{me["form"]}">'
            f"<button>花 {COST} 星砂转一次</button></form>")
        self.send(f"<p>{html.escape(me['name'])}，你有 {left if left is not None else '？'} 星砂</p><p><b>{html.escape(say)}</b></p>{act}"
                  f'<form method="post" action="/bye"><input type="hidden" name="form" value="{me["form"]}"><button class="b2">退出</button></form>', status)

    def do_GET(self):
        self.guard(self.get)

    def do_POST(self):
        self.guard(self.forum if self.path == "/forum" else self.post)

    def guard(self, fn):
        try:
            fn()
        except Refused as e:
            self.send(f'<p>{html.escape(str(e))}</p><p><a class="b" href="/">回去</a></p>', 409)
        except OSError:
            self.send('<p>论坛现在忙不过来，过一会儿再试。扣了没发的，下次转会接着发。</p><p><a class="b" href="/">回去</a></p>', 502)

    def forum(self):
        """论坛来问的，都到这个地址。先验签：密钥的 SHA-256 当密钥，对整个正文算一遍，对不上的不是论坛。"""
        raw = self.rfile.read(min(int(self.headers.get("Content-Length") or 0), 1 << 16))
        sign = hmac.new(hashlib.sha256(SECRET.encode()).hexdigest().encode(), raw, "sha256").hexdigest()
        if not hmac.compare_digest("sha256=" + sign, self.headers.get("X-SunkenStar-Signature", "")):
            return self.answer({}, 401)
        e = json.loads(raw)
        if e["event"] == "card.pressed":
            return self.answer(pressed(e))
        if e["event"] == "card.placed":  # 楼主把它放进了自己的帖子
            return self.answer({"card": card()})
        self.answer({})  # ping 是看看还在不在，别的用不着，回个 200 就行

    def answer(self, data, status=200):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(data).encode())

    def get(self):
        path, _, query = self.path.partition("?")
        q = dict(urllib.parse.parse_qsl(query))
        if path == "/":
            return self.home()
        if path == "/login":  # 第一步：带着一个随机数跳到论坛，让他点同意
            state, mine = secrets.token_urlsafe(16), secrets.token_urlsafe(16)
            if len(waiting) > 1000:
                waiting.clear()
            waiting[state] = mine
            ask = {"response_type": "code", "client_id": CLIENT_ID, "redirect_uri": CALLBACK, "state": state}
            return self.go(f"{FORUM}/oauth/authorize?{urllib.parse.urlencode(ask)}", "lucky_ask=" + mine)
        if path == "/back":  # 第二步：他点完跳回来了。先核对是不是同一个浏览器出去的
            c = SimpleCookie(self.headers.get("Cookie", "")).get("lucky_ask")
            mine = waiting.pop(q.get("state", ""), None)
            if not mine or not c or not secrets.compare_digest(mine, c.value):
                return self.home("登录过期了，再来一次", 400)
            if "code" not in q:
                return self.home("你没有同意登录")
            # 第三步：拿 code 换访问令牌，再问来的是谁。认人用 sub（会员编号），名字会改
            token = call("POST", "/oauth/token", {"grant_type": "authorization_code", "code": q["code"], "redirect_uri": CALLBACK}, form=True)
            who = call("GET", "/oauth/userinfo", token=token["access_token"])
            sid = secrets.token_urlsafe(24)
            people[sid] = {"id": int(who["sub"]), "name": who["name"], "form": secrets.token_urlsafe(16)}
            return self.go("/", "lucky=" + sid)
        self.send("<p>没有这一页</p>", 404)

    def post(self):
        sid, me = self.me()
        size = min(int(self.headers.get("Content-Length") or 0), 4096)
        form = dict(urllib.parse.parse_qsl(self.rfile.read(size).decode("utf-8", "replace")))
        if not me or not secrets.compare_digest(form.get("form", "").encode(), me["form"].encode()):
            return self.home("先登录", 403)
        if self.path == "/spin":
            won = spin(me["id"], me["name"])
            return self.home(f"中了 {won} 星砂！" if won else "没中，再来")
        if self.path == "/bye":
            people.pop(sid, None)
            return self.go("/")
        self.send("<p>没有这一页</p>", 404)


if __name__ == "__main__":
    if not (FORUM and CLIENT_ID and SECRET):
        raise SystemExit("要先设好 FORUM_URL、CLIENT_ID、CLIENT_SECRET，见 README.md")
    server = ThreadingHTTPServer(("127.0.0.1", PORT), Web)
    threading.Thread(target=keep_showing, daemon=True).start()
    print("开好了：", SELF, flush=True)
    server.serve_forever()
