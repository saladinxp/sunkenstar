package web

import "net/http"

// draftDone 在发帖、回帖、编辑、发私信成功时调用：告诉页面脚本这份草稿已经发出去了，可以从这台设备上删掉。
// 草稿只存在浏览器里（localStorage），服务器不存；这个 Cookie 的值是草稿的名字（见 views.DraftNew 那几个），
// 不是内容，一分钟就过期，脚本读到以后马上删掉它。出错重新显示表单时不调用，草稿留着。
func draftDone(w http.ResponseWriter, r *http.Request, key string) {
	http.SetCookie(w, &http.Cookie{
		Name: "draft_done", Value: key, Path: "/", MaxAge: 60,
		Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
}
