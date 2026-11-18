package web

import (
	"errors"
	"net/http"
	"unicode/utf8"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// maxWordsFormBytes 是敏感词表单最多多大：三张表各 5000 个词、每个 40 个字，
// 按表单编码（一个汉字 9 个字节）最坏的情况算，再加上"试一试"的文字。
const maxWordsFormBytes = 8 << 20

// wordsAdmin 是后台的"敏感词"页。
func (s *Server) wordsAdmin(w http.ResponseWriter, r *http.Request) {
	rules, err := s.svc.WordRules(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.WordsData{
		Block:   forum.WordText(rules.Block),
		Flag:    forum.WordText(rules.Flag),
		Replace: forum.WordSubText(rules.Replace),
		Saved:   r.URL.Query().Get("saved") == "1",
	}
	s.renderWords(w, r, http.StatusOK, d)
}

// wordsForm 读表单里的三张词表：d 里是原样（出错时填回输入框），rules 是拆好的。
func wordsForm(r *http.Request) (views.WordsData, forum.WordRules) {
	d := views.WordsData{
		Block:   r.PostFormValue("block"),
		Flag:    r.PostFormValue("flag"),
		Replace: r.PostFormValue("replace"),
	}
	return d, forum.WordRules{
		Block:   forum.WordLines(d.Block),
		Flag:    forum.WordLines(d.Flag),
		Replace: forum.WordSubLines(d.Replace),
	}
}

// wordsSave 保存三张词表。出错时 422，填的内容原样留着。
func (s *Server) wordsSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseFormLimit(w, r, maxWordsFormBytes) {
		return
	}
	ctx := r.Context()
	d, rules := wordsForm(r)
	_, err := s.svc.SetWordRules(ctx, currentUser(ctx), rules)
	var fe forum.FormError
	if errors.As(err, &fe) {
		d.Errors = fe
		d.Sample = r.PostFormValue("sample")
		s.renderWords(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("改了敏感词表", "user", currentUser(ctx).ID, "block", len(rules.Block), "flag", len(rules.Flag), "replace", len(rules.Replace))
	redirect(w, r, "/admin/words?saved=1")
}

// wordsTest 是"试一试"：拿表单里的词表（不用先保存）过一遍一段文字。
// HTMX 请求只回结果那一块；没有脚本时整页刷新，填的内容都留着。
func (s *Server) wordsTest(w http.ResponseWriter, r *http.Request) {
	if !s.parseFormLimit(w, r, maxWordsFormBytes) {
		return
	}
	d, rules := wordsForm(r)
	d.Sample = r.PostFormValue("sample")
	if utf8.RuneCountInString(d.Sample) > views.WordSampleMax {
		d.Sample = string([]rune(d.Sample)[:views.WordSampleMax])
	}
	res := s.svc.TestWords(rules, d.Sample)
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, views.WordsResult(res))
		return
	}
	d.Result = &res
	s.renderWords(w, r, http.StatusOK, d)
}

func (s *Server) renderWords(w http.ResponseWriter, r *http.Request, status int, d views.WordsData) {
	p := s.page(r, i18n.T(r.Context(), "words.heading"))
	p.NoIndex = true
	s.render(w, r, status, views.WordsAdminPage(p, d))
}
