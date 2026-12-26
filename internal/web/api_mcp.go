package web

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/version"
)

// MCP（Model Context Protocol）端点 POST /api/mcp：Claude Code、Cursor 这些 AI 工具照这个协议接上来，
// 就能直接用 apiOps 里的每一件事，不用先读说明书。只有"工具"这一种能力，一问一答，不留会话，不推送。
//
// 两代协议都认：
//   - 2026-07-28 起没有握手，每个请求在 _meta 里带着版本，请求头里也写一份，两边要对得上；先用 server/discover 问支持什么。
//   - 更早的先 initialize 握手，之后的请求头里带着谈好的版本。
//
// 认人和 REST 接口一样，用请求头里的令牌。

const mcpModern = "2026-07-28"

// mcpLegacy 是要握手的那几版，新的在前。
var mcpLegacy = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

const (
	rpcParse       = -32700
	rpcInvalid     = -32600
	rpcNoMethod    = -32601
	rpcParams      = -32602
	rpcHeader      = -32020 // 请求头和请求里写的对不上
	rpcBadVersion  = -32022
	mcpMetaVersion = "io.modelcontextprotocol/protocolVersion"
	mcpMetaCaps    = "io.modelcontextprotocol/clientCapabilities"
	mcpMetaServer  = "io.modelcontextprotocol/serverInfo"
)

type rpcRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func rpcFail(w http.ResponseWriter, status int, id json.RawMessage, e rpcError) {
	if id == nil {
		id = json.RawMessage("null")
	}
	apiJSON(w, status, rpcResponse{Version: "2.0", ID: id, Error: &e})
}

func (s *Server) apiMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost) // 不推送消息，也没有会话可以结束
		s.apiFail(w, r, &apiError{status: http.StatusMethodNotAllowed, code: "method", key: "api.err.mcp_post"})
		return
	}
	key := bearer(r)
	r, tok, e := s.apiAuth(r, key)
	if e != nil {
		s.apiFail(w, r, e)
		return
	}
	var body json.RawMessage
	if e := apiRead(w, r, &body); e != nil {
		rpcFail(w, e.status, nil, rpcError{Code: rpcParse, Message: "invalid JSON"})
		return
	}
	var q rpcRequest
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) || json.Unmarshal(body, &q) != nil || q.Version != "2.0" {
		rpcFail(w, http.StatusBadRequest, nil, rpcError{Code: rpcInvalid, Message: "expected a single JSON-RPC 2.0 request"})
		return
	}
	if q.Method == "" || q.ID == nil || string(q.ID) == "null" {
		w.WriteHeader(http.StatusAccepted) // 通知（比如 notifications/initialized），没什么要做的
		return
	}
	var p struct {
		Meta      map[string]json.RawMessage `json:"_meta"`
		Version   string                     `json:"protocolVersion"`
		Name      string                     `json:"name"`
		Arguments json.RawMessage            `json:"arguments"`
	}
	if len(q.Params) > 0 {
		if err := json.Unmarshal(q.Params, &p); err != nil {
			rpcFail(w, http.StatusBadRequest, q.ID, rpcError{Code: rpcParams, Message: "invalid params"})
			return
		}
	}
	modern, status, bad := mcpVersion(r.Header, q.Method, p.Name, p.Meta)
	if bad != nil {
		rpcFail(w, status, q.ID, *bad)
		return
	}
	var res map[string]any
	switch {
	case modern && q.Method == "server/discover":
		res = map[string]any{
			"supportedVersions": append([]string{mcpModern}, mcpLegacy...), "capabilities": mcpCapabilities(),
			"instructions": s.mcpInstructions(r), "ttlMs": 60000, "cacheScope": "private",
		}
	case !modern && q.Method == "initialize":
		v := p.Version
		if !slices.Contains(mcpLegacy, v) {
			v = mcpLegacy[0]
		}
		res = map[string]any{
			"protocolVersion": v, "capabilities": mcpCapabilities(), "serverInfo": s.mcpServer(r), "instructions": s.mcpInstructions(r),
		}
	case !modern && q.Method == "ping":
		res = map[string]any{}
	case q.Method == "tools/list":
		res = map[string]any{"tools": mcpTools(r, tok)}
		if modern {
			res["ttlMs"], res["cacheScope"] = 60000, "private" // 每个令牌能用的不一样，不能给别人看
		}
	case q.Method == "tools/call":
		i := slices.IndexFunc(apiOps, func(op apiOp) bool { return op.name == p.Name })
		if i < 0 {
			rpcFail(w, mcpStatus(modern, http.StatusBadRequest), q.ID, rpcError{Code: rpcParams, Message: "unknown tool: " + p.Name})
			return
		}
		raw := map[string]any{}
		if len(p.Arguments) > 0 {
			dec := json.NewDecoder(bytes.NewReader(p.Arguments))
			dec.UseNumber()
			if err := dec.Decode(&raw); err != nil {
				rpcFail(w, mcpStatus(modern, http.StatusBadRequest), q.ID, rpcError{Code: rpcParams, Message: "arguments must be an object"})
				return
			}
		}
		res = s.mcpCall(r, key, tok, &apiOps[i], raw)
	default:
		rpcFail(w, mcpStatus(modern, http.StatusNotFound), q.ID, rpcError{Code: rpcNoMethod, Message: "method not found: " + q.Method})
		return
	}
	if modern {
		res["resultType"] = "complete"
		res["_meta"] = map[string]any{mcpMetaServer: s.mcpServer(r)}
	}
	apiJSON(w, http.StatusOK, rpcResponse{Version: "2.0", ID: q.ID, Result: res})
}

// mcpStatus：新协议的错误要用对应的 HTTP 状态码，老协议都是 200，错误只写在 JSON 里。
func mcpStatus(modern bool, status int) int {
	if modern {
		return status
	}
	return http.StatusOK
}

// mcpVersion 看这个请求用的是哪一代协议，新协议的顺便核对请求头。不对时返回状态码和错误。
func mcpVersion(h http.Header, method, name string, meta map[string]json.RawMessage) (modern bool, status int, bad *rpcError) {
	head := h.Get("MCP-Protocol-Version")
	var in string
	if raw := meta[mcpMetaVersion]; raw != nil {
		_ = json.Unmarshal(raw, &in)
	}
	fail := func(code int, msg string, data any) (bool, int, *rpcError) {
		return true, http.StatusBadRequest, &rpcError{Code: code, Message: msg, Data: data}
	}
	unsupported := func(v string) (bool, int, *rpcError) {
		return fail(rpcBadVersion, "unsupported protocol version: "+v, map[string]any{"supported": append([]string{mcpModern}, mcpLegacy...), "requested": v})
	}
	if in == "" || slices.Contains(mcpLegacy, in) {
		switch {
		case head == "" || slices.Contains(mcpLegacy, head):
			return false, 0, nil
		case head == mcpModern:
			return fail(rpcParams, "missing _meta field "+mcpMetaVersion, nil)
		}
		return unsupported(head)
	}
	switch {
	case head == "":
		return fail(rpcHeader, "missing MCP-Protocol-Version header", nil)
	case head != in:
		return fail(rpcHeader, "MCP-Protocol-Version header does not match _meta", nil)
	case in != mcpModern:
		return unsupported(in)
	case h.Get("Mcp-Method") != method:
		return fail(rpcHeader, "Mcp-Method header does not match the request", nil)
	case method == "tools/call" && mcpHeader(h.Get("Mcp-Name")) != name:
		return fail(rpcHeader, "Mcp-Name header does not match the request", nil)
	case meta[mcpMetaCaps] == nil:
		return fail(rpcParams, "missing _meta field "+mcpMetaCaps, nil)
	}
	return true, 0, nil
}

// mcpHeader 解开请求头里不能直接写的名字：=?base64?…?=。
func mcpHeader(v string) string {
	if in, ok := strings.CutPrefix(v, "=?base64?"); ok {
		if in, ok = strings.CutSuffix(in, "?="); ok {
			if b, err := base64.StdEncoding.DecodeString(in); err == nil {
				return string(b)
			}
		}
	}
	return v
}

func mcpCapabilities() map[string]any { return map[string]any{"tools": map[string]any{}} }

func (s *Server) mcpServer(r *http.Request) map[string]any {
	return map[string]any{"name": "sunkenstar", "title": s.siteName(r), "version": version.Version}
}

func (s *Server) mcpInstructions(r *http.Request) string {
	return i18n.T(r.Context(), "api.mcp_intro", s.siteName(r), s.absURL(r, "/"))
}

// mcpTools 是这个令牌能用的工具：没有权限的不列出来。
func mcpTools(r *http.Request, tok *ent.APIToken) []map[string]any {
	ctx := r.Context()
	have := forum.TokenScopes(tok)
	out := []map[string]any{}
	for i := range apiOps {
		op := &apiOps[i]
		if len(op.scopes) > 0 && !slices.ContainsFunc(op.scopes, func(x string) bool { return slices.Contains(have, x) }) {
			continue
		}
		props, required := map[string]any{}, []string{}
		for _, p := range op.params {
			x := map[string]any{"type": string(p.kind), "description": p.doc.in(ctx)}
			if p.kind == kindStrings {
				x["items"] = map[string]any{"type": "string"}
			}
			if len(p.enum) > 0 {
				x["enum"] = p.enum
			}
			props[p.name] = x
			if p.required {
				required = append(required, p.name)
			}
		}
		schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		doc := op.doc
		if op.tool != (bi{}) {
			doc = op.tool
		}
		out = append(out, map[string]any{
			"name": op.name, "description": doc.in(ctx), "inputSchema": schema,
			"annotations": map[string]any{"readOnlyHint": op.reads(), "destructiveHint": op.destroys, "openWorldHint": false},
		})
	}
	return out
}

// mcpCall 用一个工具。办不成也是正常的回答（isError），原因写在里面，AI 看了能改了再来。
func (s *Server) mcpCall(r *http.Request, key string, tok *ent.APIToken, op *apiOp, raw map[string]any) map[string]any {
	out, _, e := s.apiDo(nil, r, key, tok, op, raw)
	var v any = out
	if e != nil {
		v = e.body(r.Context())
		if e.retry > 0 {
			v = map[string]any{"error": e.body(r.Context())["error"], "retry_after_seconds": strconv.Itoa(e.retry)}
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	res := map[string]any{"content": []map[string]any{{"type": "text", "text": strings.TrimSpace(buf.String())}}}
	if e != nil {
		res["isError"] = true
	}
	return res
}
