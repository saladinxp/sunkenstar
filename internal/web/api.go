package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 开放接口：管理员在后台生成一个令牌，交给 AI 助手或者自己写的脚本，它带着令牌（Authorization: Bearer …）
// 就能建分区、建版块、发帖、处理帖子。能做的事都在 apiOps 那张表里（api_ops.go），一行一件，三个地方都从它来：
//
//   - REST 接口 /api/v1/…（这个文件）
//   - 给 AI 和人看的说明书 GET /api/v1（api_doc.go）
//   - MCP 端点 POST /api/mcp，Claude Code、Cursor 这些能直接接上（api_mcp.go）
//
// 只认令牌，不认登录的 Cookie：别的网站没法借着管理员的浏览器调用它，所以这里不用防跨站请求。
// 令牌代表生成它的管理员，操作记在他名下，版务日志照常写。

const (
	apiPrefix  = "/api/"
	apiBase    = "/api/v1"
	apiMCP     = "/api/mcp"
	apiMaxBody = 1 << 20 // 请求里的 JSON 最多多大
)

func isAPI(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, apiPrefix) }

// apiRoutes 登记所有接口。
func (s *Server) apiRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+apiBase, s.apiDoc)
	mux.HandleFunc("GET "+apiBase+"/{$}", s.apiDoc)
	for i := range apiOps {
		op := &apiOps[i]
		mux.HandleFunc(op.method+" "+apiBase+op.path, s.apiREST(op))
	}
	mux.HandleFunc(apiMCP, s.apiMCP)
	mux.HandleFunc(apiPrefix, func(w http.ResponseWriter, r *http.Request) {
		s.apiFail(w, r, &apiError{status: http.StatusNotFound, code: "not_found", key: "api.err.route"})
	})
}

// ---- 出错 ----

// apiError 是接口返回的错误。message 是翻译好的，没有时用 key 去查。
type apiError struct {
	status  int
	code    string
	key     string
	message string
	fields  map[string]string // 参数名 → 哪里不对（翻译好的）
	retry   int               // 过多少秒再试，0 是不说
}

func (e *apiError) Error() string { return "api: " + e.code }

func (e *apiError) text(ctx context.Context) string {
	if e.message != "" {
		return e.message
	}
	return i18n.T(ctx, e.key)
}

type apiErrorBody struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

func (e *apiError) body(ctx context.Context) map[string]apiErrorBody {
	return map[string]apiErrorBody{"error": {Code: e.code, Message: e.text(ctx), Fields: e.fields}}
}

func (s *Server) apiFail(w http.ResponseWriter, r *http.Request, e *apiError) {
	if e.status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sunkenstar"`)
	}
	if e.retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.retry))
	}
	apiJSON(w, e.status, e.body(r.Context()))
}

func apiJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // 不是网页，正文里的 < > & 照原样
	if err := enc.Encode(v); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// apiErrOf 把业务错误换成接口的错误。认不出来的返回 nil，当作服务器出错。
func apiErrOf(ctx context.Context, err error) *apiError {
	var e *apiError
	var fe forum.FormError
	var denied *forum.BoardDenied
	no := func(status int, code, key string) *apiError { return &apiError{status: status, code: code, key: key} }
	switch {
	case errors.As(err, &e):
		return e
	case errors.As(err, &fe):
		out := &apiError{status: http.StatusUnprocessableEntity, code: "invalid", key: "api.err.invalid", fields: map[string]string{}}
		for k, v := range fe {
			if n := apiFieldNames[k]; n != "" {
				k = n
			}
			out.fields[k] = i18n.T(ctx, v)
		}
		return out
	case errors.As(err, &denied):
		return &apiError{status: http.StatusForbidden, code: "forbidden", message: views.DeniedText(ctx, denied)}
	case errors.Is(err, forum.ErrNotFound), errors.Is(err, forum.ErrLogin), ent.IsNotFound(err):
		return no(http.StatusNotFound, "not_found", "api.err.missing")
	case errors.Is(err, forum.ErrForbidden):
		return no(http.StatusForbidden, "forbidden", "api.err.forbidden")
	case errors.Is(err, forum.ErrMuted):
		return no(http.StatusForbidden, "forbidden", "err.muted")
	case errors.Is(err, forum.ErrUnverified):
		return no(http.StatusForbidden, "forbidden", "err.unverified")
	case errors.Is(err, forum.ErrLocked):
		return no(http.StatusForbidden, "forbidden", "err.locked")
	case errors.Is(err, db.ErrFrozen):
		return no(http.StatusServiceUnavailable, "moving", "move.frozen_body")
	}
	return apiAppErr(err)
}

// apiFieldNames 是业务层表单字段和接口参数名字不一样的那几个。
var apiFieldNames = map[string]string{"section": "section_id", "poll_max": "poll_max_choices"}

// ---- 参数 ----

type apiKind string

const (
	kindString  apiKind = "string"
	kindInt     apiKind = "integer"
	kindBool    apiKind = "boolean"
	kindStrings apiKind = "array"  // 一组字符串
	kindObject  apiKind = "object" // 一个 JSON 对象，原样交给 run 自己读
)

// bi 是一句说明的中文和英文。繁体照中文生成（tools/zhtw），所以要写成写死的文字。
type bi [2]string

func (b bi) in(ctx context.Context) string {
	if i18n.Lang(ctx) == i18n.EN {
		return b[1]
	}
	return i18n.Text(ctx, b[0])
}

// apiParam 是一个参数。地址里写着 {名字} 的从地址里取，别的：GET 从问号后面取，其余从请求的 JSON 里取。
type apiParam struct {
	name     string
	kind     apiKind
	required bool
	enum     []string
	doc      bi
}

// apiOp 是一件能做的事。
type apiOp struct {
	name         string // MCP 里的工具名
	method, path string
	scopes       []string // 令牌勾了其中一样就能做，空的是有令牌就行
	post         bool     // 会发出新帖子，另外限流
	destroys     bool     // 删东西，MCP 客户端可以据此多问一句
	shared       bool     // 改了公共的榜单、统计也要重算的东西
	quiet        bool     // 会一直做、不要紧的（更新卡片）：不扔掉给游客存着的页面，日志里也不一次一行
	file         bool     // 收的是一个文件，不是 JSON。MCP 里传不了文件，apiCall.w 是空的，要另想办法
	tool         bi       // MCP 里的说明，空着就和 doc 一样
	doc          bi
	params       []apiParam
	run          func(s *Server, c *apiCall) (any, error)
}

func (op *apiOp) reads() bool { return op.method == http.MethodGet }

func (op *apiOp) inPath(name string) bool { return strings.Contains(op.path, "{"+name+"}") }

// apiCall 是一次调用：谁的令牌、整理好的参数。
type apiCall struct {
	w    http.ResponseWriter // 收文件的才用得上，从 MCP 来的是空的
	key  string              // 请求里带的那个令牌（没有加密的）
	ctx  context.Context
	r    *http.Request
	me   *ent.User // 令牌的主人，权限看他的
	as   *ent.User // 用谁的名字发帖，见 forum.TokenPoster
	tok  *ent.APIToken
	app  *ent.App       // 来的是外接应用时才有，这时 tok 是照着它在内存里造的（见 forum.AppToken）
	args map[string]any // 只有给了的参数，值是 string、int、bool、[]string、json.RawMessage 里的一种
}

func (c *apiCall) has(name string) bool { _, ok := c.args[name]; return ok }

func (c *apiCall) str(name string) string { v, _ := c.args[name].(string); return v }

func (c *apiCall) num(name string, def int) int {
	if v, ok := c.args[name].(int); ok {
		return v
	}
	return def
}

func (c *apiCall) on(name string, def bool) bool {
	if v, ok := c.args[name].(bool); ok {
		return v
	}
	return def
}

func (c *apiCall) list(name string) []string { v, _ := c.args[name].([]string); return v }

func (c *apiCall) object(name string) json.RawMessage {
	v, _ := c.args[name].(json.RawMessage)
	return v
}

// may 说明令牌有没有勾 scope。
func (c *apiCall) may(scope string) bool { return slices.Contains(forum.TokenScopes(c.tok), scope) }

// guest 表示来的是外接应用，又没勾"处理别人的帖子"：它是别人写的程序，看得到的不能和站长一样多。
// API 令牌是站长给自己用的，看得到的和站长一样（README 里写着）。
func (c *apiCall) guest() bool { return c.app != nil && !c.may(forum.ScopeModerate) }

// viewer 是看帖子、看版块时按谁来算，nil 是没登录的人。外接应用勾了发帖的按它自己的机器人账号算（普通成员），没勾的按没登录算。
// 要改、要回的帖子也先按它找：看不到的和没有一样说，不然能挨个编号试出别的版块里有什么。
func (c *apiCall) viewer() *ent.User {
	switch {
	case !c.guest():
		return c.me
	case c.may(forum.ScopePost):
		return c.app.Edges.Poster
	}
	return nil
}

// viewerID 和 viewer 一样，没登录的是 0。
func (c *apiCall) viewerID() int {
	if u := c.viewer(); u != nil {
		return u.ID
	}
	return 0
}

// need 要求令牌勾了 scope。
func (c *apiCall) need(scope string) error {
	if c.may(scope) {
		return nil
	}
	return scopeError(c.ctx, []string{scope})
}

func scopeError(ctx context.Context, scopes []string) *apiError {
	var names []string
	for _, x := range scopes {
		if !slices.Contains(forum.APIScopes, x) && appOfCtx(ctx) == nil {
			return &apiError{status: http.StatusForbidden, code: "scope", key: "api.err.app_only"}
		}
		names = append(names, i18n.T(ctx, views.ScopeKey(x)))
	}
	return &apiError{status: http.StatusForbidden, code: "scope", message: i18n.T(ctx, "api.err.scope", strings.Join(names, i18n.T(ctx, "api.or")))}
}

// checkArgs 按 op 的参数表检查 raw，换成要的类型。写错名字的、类型不对的、少了的都说清楚，AI 看了就知道怎么改。
func checkArgs(ctx context.Context, op *apiOp, raw map[string]any) (map[string]any, *apiError) {
	args, bad := map[string]any{}, map[string]string{}
	for i := range op.params {
		p := &op.params[i]
		v, given := raw[p.name]
		if !given || v == nil {
			if p.required {
				bad[p.name] = i18n.T(ctx, "api.err.required")
			}
			continue
		}
		x, ok := p.convert(v)
		switch {
		case !ok:
			bad[p.name] = i18n.T(ctx, "api.err.type."+string(p.kind))
		case len(p.enum) > 0 && !slices.Contains(p.enum, x.(string)):
			bad[p.name] = i18n.T(ctx, "api.err.enum", strings.Join(p.enum, ", "))
		default:
			args[p.name] = x
		}
	}
	for k := range raw {
		if !slices.ContainsFunc(op.params, func(p apiParam) bool { return p.name == k }) {
			bad[k] = i18n.T(ctx, "api.err.unknown")
		}
	}
	if len(bad) > 0 {
		return nil, &apiError{status: http.StatusUnprocessableEntity, code: "invalid", key: "api.err.invalid", fields: bad}
	}
	return args, nil
}

// convert 把 JSON 或者地址里的值换成参数的类型。写成 "3"、"true" 的数字和是否也认：地址里只能这样写，AI 也常这样写。
func (p *apiParam) convert(v any) (any, bool) {
	switch p.kind {
	case kindString:
		switch v := v.(type) {
		case string:
			return v, true
		case json.Number:
			return v.String(), true
		}
	case kindInt:
		var t string
		switch v := v.(type) {
		case string:
			t = strings.TrimSpace(v)
		case json.Number:
			t = strings.TrimSuffix(v.String(), ".0")
		default:
			return nil, false
		}
		n, err := strconv.ParseInt(t, 10, 32)
		return int(n), err == nil
	case kindBool:
		switch v {
		case true, "true", "1":
			return true, true
		case false, "false", "0":
			return false, true
		}
	case kindStrings:
		l, ok := v.([]any)
		if !ok {
			return nil, false
		}
		out := make([]string, 0, len(l))
		for _, x := range l {
			t, ok := x.(string)
			if !ok {
				return nil, false
			}
			out = append(out, t)
		}
		return out, true
	case kindObject:
		if t, ok := v.(string); ok && json.Valid([]byte(t)) { // AI 有时把对象又写成一段字符串
			return json.RawMessage(t), strings.HasPrefix(strings.TrimSpace(t), "{")
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		b, err := json.Marshal(m)
		return json.RawMessage(b), err == nil
	}
	return nil, false
}

// apiRead 读请求里的 JSON。数字留着原样，不变成浮点数。
func apiRead(w http.ResponseWriter, r *http.Request, v any) *apiError {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, apiMaxBody))
	if err != nil {
		return &apiError{status: http.StatusRequestEntityTooLarge, code: "too_large", key: "api.err.large"}
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return &apiError{status: http.StatusBadRequest, code: "bad_json", key: "api.err.json"}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return &apiError{status: http.StatusBadRequest, code: "bad_json", key: "api.err.json"}
	}
	return nil
}

// ---- 认人、执行 ----

// apiAuth 认出令牌 tok，返回带着它的主人的请求。不对的时候返回错误。登录的 Cookie 不管用（见 withUser）。
func (s *Server) apiAuth(r *http.Request, tok string) (*http.Request, *ent.APIToken, *apiError) {
	ctx := r.Context()
	if tok == "" {
		return r, nil, &apiError{status: http.StatusUnauthorized, code: "unauthorized", key: "api.err.no_token"}
	}
	var a *ent.App
	x, err := s.svc.APITokenOf(ctx, tok)
	if err == nil && x == nil {
		if a, err = s.svc.AppOfKey(ctx, tok); a != nil {
			x = forum.AppToken(a)
		}
	}
	if err != nil {
		s.log.Error("查 API 令牌失败", "err", err)
		return r, nil, &apiError{status: http.StatusInternalServerError, code: "server", key: "error.500.body"}
	}
	if x == nil {
		if !s.allow(s.apiLimit, r) {
			return r, nil, rateError()
		}
		return r, nil, &apiError{status: http.StatusUnauthorized, code: "unauthorized", key: "api.err.bad_token"}
	}
	l := s.apiLimit
	if a != nil {
		l = s.appLimit
	}
	if !l.allow("t" + strconv.Itoa(x.ID)) {
		return r, nil, rateError()
	}
	if a != nil {
		err = s.svc.TouchApp(ctx, a, client(ctx).ip)
		ctx = context.WithValue(ctx, keyApp, a)
	} else {
		err = s.svc.TouchAPIToken(ctx, x, client(ctx).ip)
	}
	if err != nil && ctx.Err() == nil {
		s.log.Warn("记录 API 令牌的上次使用失败", "err", err) // 不影响这次调用
	}
	return r.WithContext(context.WithValue(ctx, keyUser, x.Edges.User)), x, nil
}

// appOfCtx 是这次请求来自哪个外接应用，API 令牌来的是 nil。
func appOfCtx(ctx context.Context) *ent.App {
	a, _ := ctx.Value(keyApp).(*ent.App)
	return a
}

func rateError() *apiError {
	return &apiError{status: http.StatusTooManyRequests, code: "rate_limited", key: "api.err.rate", retry: 5}
}

// apiDo 执行一件事：看令牌够不够格、检查参数、限流、做完清掉旧的页面缓存、记日志。
// 返回要给对方的东西和状态码。w 只有收文件的才用得上（见 apiOp.file），从 MCP 来的是空的。
func (s *Server) apiDo(w http.ResponseWriter, r *http.Request, key string, tok *ent.APIToken, op *apiOp, raw map[string]any) (any, int, *apiError) {
	ctx := r.Context()
	c := &apiCall{w: w, key: key, ctx: ctx, r: r, me: tok.Edges.User, as: forum.TokenPoster(tok), tok: tok, app: appOfCtx(ctx)}
	if len(op.scopes) > 0 && !slices.ContainsFunc(op.scopes, c.may) {
		return nil, 0, scopeError(ctx, op.scopes)
	}
	var e *apiError
	if c.args, e = checkArgs(ctx, op, raw); e != nil {
		return nil, 0, e
	}
	if op.post && !s.apiPostLimit.allow("t"+strconv.Itoa(tok.ID)) {
		return nil, 0, rateError()
	}
	out, err := op.run(s, c)
	if !op.reads() {
		// 就算中途出了错，前面的几步也可能已经改了。
		switch {
		case op.shared:
			s.forgetShared()
		case !op.quiet:
			s.forgetGuest()
		}
	}
	if err != nil {
		if e := apiErrOf(ctx, err); e != nil {
			return nil, 0, e
		}
		if errors.Is(err, context.Canceled) {
			return nil, 0, &apiError{status: http.StatusServiceUnavailable, code: "canceled", key: "error.500.body"}
		}
		s.log.Error("接口出错", "op", op.name, "err", err)
		return nil, 0, &apiError{status: http.StatusInternalServerError, code: "server", key: "error.500.body"}
	}
	if !op.reads() && !op.quiet {
		s.log.Info("用接口改了东西", "op", op.name, "token", tok.Name, "user", c.me.Username, "ip", client(ctx).ip)
	}
	switch x := out.(type) {
	case created:
		return x.v, http.StatusCreated, nil
	case heldJSON:
		return x, http.StatusAccepted, nil
	}
	return out, http.StatusOK, nil
}

// apiREST 是一件事的 REST 接口。
func (s *Server) apiREST(op *apiOp) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := bearer(r)
		if op.file {
			key = s.tickets.swap(key, s.svc.Now())
		}
		r, tok, e := s.apiAuth(r, key)
		if e != nil {
			s.apiFail(w, r, e)
			return
		}
		raw := map[string]any{}
		if op.reads() || op.method == http.MethodDelete {
			for k, v := range r.URL.Query() {
				raw[k] = v[0]
			}
		}
		if !op.reads() && !op.file {
			if e := apiRead(w, r, &raw); e != nil {
				s.apiFail(w, r, e)
				return
			}
			if raw == nil {
				raw = map[string]any{} // 请求里写的是 null
			}
		}
		for i := range op.params {
			if n := op.params[i].name; op.inPath(n) {
				raw[n] = r.PathValue(n)
			}
		}
		out, status, e := s.apiDo(w, r, key, tok, op, raw)
		if e != nil {
			s.apiFail(w, r, e)
			return
		}
		apiJSON(w, status, out)
	}
}
