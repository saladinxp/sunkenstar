package web

import (
	"context"
	"errors"
	"html"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/config"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/theme"
	"sunkenstar/internal/update"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web/views"
)

const maxFormBytes = 256 << 10 // 正文最多 2 万字，按 UTF-8 最坏 4 字节算也够

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", s.assets.handler())
	mux.HandleFunc("GET /favicon.ico", s.favicon)
	mux.HandleFunc("GET /site/color.css", s.siteColor)
	mux.HandleFunc("GET /site/style.css", s.siteStyle)
	mux.HandleFunc("GET /site/icon.svg", s.iconSVGFile)
	mux.HandleFunc("GET /site/{file}", s.appIconFile)
	mux.HandleFunc("GET /manifest.webmanifest", s.manifest)
	mux.HandleFunc("GET /sw.js", s.swFile)
	mux.HandleFunc("POST /push/{do}", s.pushDo)
	mux.HandleFunc("GET /site/pack/{file}", s.packCSS)
	mux.HandleFunc("POST /notice/close", s.noticeClose)
	mux.HandleFunc("GET /robots.txt", s.robots)
	mux.HandleFunc("GET /sitemap.xml", s.sitemap)
	mux.HandleFunc("GET /feed.xml", s.siteFeed)
	mux.HandleFunc("GET /healthz", s.healthz)

	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /b/{slug}", s.board)
	mux.HandleFunc("GET /b/{slug}/feed.xml", s.boardFeed)
	mux.HandleFunc("GET /t/{id}", s.thread)
	mux.HandleFunc("GET /t/{id}/feed.xml", s.threadFeed)
	mux.HandleFunc("POST /t/{id}/reply", s.requireUser(s.reply))
	mux.HandleFunc("GET /t/{id}/new", s.newPosts)
	mux.HandleFunc("POST /t/{id}/read", s.readTo)
	mux.HandleFunc("GET /t/{id}/read.gif", s.readPixel)
	mux.HandleFunc("GET /drafts/{key}", s.getDraft)
	mux.HandleFunc("POST /drafts/{key}", s.putDraft)
	mux.HandleFunc("POST /drafts/{key}/drop", s.requireUser(s.dropDraft))
	mux.HandleFunc("GET /t/{id}/poll", s.pollCard)
	mux.HandleFunc("POST /t/{id}/props", s.requireUser(s.useProp))
	mux.HandleFunc("POST /t/{id}/poll", s.requireUser(s.vote))
	mux.HandleFunc("POST /t/{id}/poll/close", s.requireUser(s.closePoll))
	mux.HandleFunc("POST /t/{id}/wager", s.requireUser(s.bet))
	mux.HandleFunc("POST /t/{id}/wager/close", s.requireUser(s.closeWager))
	mux.HandleFunc("POST /t/{id}/wager/settle", s.requireUser(s.settleWager))
	mux.HandleFunc("POST /t/{id}/wager/void", s.requireUser(s.voidWager))
	mux.HandleFunc("POST /t/{id}/help", s.requireUser(s.threadHelp))
	mux.HandleFunc("POST /p/{id}/accept", s.requireUser(s.acceptAnswer))
	mux.HandleFunc("GET /t/{id}/draw", s.requireUser(s.drawPage))
	mux.HandleFunc("POST /t/{id}/draw", s.requireUser(s.draw))
	mux.HandleFunc("GET /t/{id}/card", s.requireUser(s.cardPlacePage))
	mux.HandleFunc("POST /t/{id}/card", s.requireUser(s.cardPlace))
	mux.HandleFunc("GET /apps/{id}", s.appAbout)
	mux.HandleFunc("POST /apps/{id}/hide", s.requireUser(s.appHide))
	mux.HandleFunc("GET /apps/cards/{id}", s.cardShow)
	mux.HandleFunc("POST /apps/cards/{id}/press", s.requireUser(s.cardPress))
	mux.HandleFunc("POST /apps/cards/{id}/remove", s.requireUser(s.cardTake))
	mux.HandleFunc("GET /live", s.liveStream)
	mux.HandleFunc("POST /p/{id}/react", s.requireUser(s.react))
	mux.HandleFunc("POST /t/{id}/bookmark", s.requireUser(s.bookmark))
	mux.HandleFunc("POST /t/{id}/remind", s.requireUser(s.remind))
	mux.HandleFunc("POST /t/{id}/watch", s.requireUser(s.watch))
	mux.HandleFunc("POST /p/{id}/tip", s.requireUser(s.tip))
	mux.HandleFunc("GET /wallet", s.requireUser(s.wallet))
	mux.HandleFunc("POST /wallet/frame", s.requireUser(s.walletFrame))
	mux.HandleFunc("POST /wallet/topup", s.requireUser(s.walletTopup))
	mux.HandleFunc("GET /shop", s.shop)
	mux.HandleFunc("GET /shop/orders", s.requireUser(s.shopOrders))
	mux.HandleFunc("GET /vip", s.vipPage)
	mux.HandleFunc("GET /p/{id}/img/{token}", s.postPic)
	mux.HandleFunc("GET /t/{id}/img/{token}", s.threadPic)
	mux.HandleFunc("POST /shop/{id}", s.requireUser(s.shopBuy))
	mux.HandleFunc("GET /p/{id}", s.postLink)
	mux.HandleFunc("GET /p/{id}/body", s.postBody)
	mux.HandleFunc("GET /t/{id}/move", s.requireAnyMod(s.movePage))
	mux.HandleFunc("POST /t/{id}/move", s.requireAnyMod(s.movePosts))
	mux.HandleFunc("GET /t/{id}/slow", s.requireAnyMod(s.slowPage))
	mux.HandleFunc("POST /t/{id}/slow", s.requireAnyMod(s.slowSave))
	mux.HandleFunc("GET /p/{id}/edit", s.requireUser(s.editForm))
	mux.HandleFunc("POST /p/{id}/edit", s.requireUser(s.editPost))
	mux.HandleFunc("GET /p/{id}/history", s.requireUser(s.postHistory))
	mux.HandleFunc("POST /p/{id}/history/{rev}/restore", s.requireUser(s.restoreRevision))
	mux.HandleFunc("POST /p/{id}/delete", s.requireUser(s.deletePost))
	mux.HandleFunc("POST /p/{id}/restore", s.requireAnyMod(s.restorePost))
	mux.HandleFunc("POST /p/{id}/report", s.requireUser(s.reportPost))
	mux.HandleFunc("GET /p/{id}/comments", s.comments)
	mux.HandleFunc("POST /p/{id}/comments", s.requireUser(s.addComment))
	mux.HandleFunc("POST /c/{id}/delete", s.requireUser(s.deleteComment))
	mux.HandleFunc("POST /t/{id}/mod", s.requireAnyMod(s.moderateThread))
	mux.HandleFunc("GET /new", s.requireUser(s.newThreadForm))
	mux.HandleFunc("POST /new", s.requireUser(s.createThread))
	mux.HandleFunc("POST /preview", s.requireUser(s.preview))
	mux.HandleFunc("GET /mentions", s.mentionPicks)
	mux.HandleFunc("GET /similar", s.similar)
	mux.HandleFunc("GET /search", s.search)
	mux.HandleFunc("GET /top", s.top)
	mux.HandleFunc("GET /random", s.random)
	mux.HandleFunc("GET /pics", s.picsPage)
	mux.HandleFunc("GET /p/{id}/pics", s.picSide)
	mux.HandleFunc("POST /p/{id}/pics", s.requireUser(s.picsOff))
	mux.HandleFunc("GET /u/{name}", s.userPage)
	mux.HandleFunc("POST /u/{name}/role", s.requireAdmin(s.confirm("confirm.role", s.setRole)))
	mux.HandleFunc("POST /u/{name}/title", s.requireUser(s.setTitle))
	mux.HandleFunc("GET /u/{name}/avatar", s.requireUser(s.avatarPage))
	mux.HandleFunc("POST /u/{name}/avatar", s.requireUser(s.avatarSave))
	mux.HandleFunc("POST /u/{name}/avatar/remove", s.requireUser(s.avatarRemove))
	mux.HandleFunc("POST /u/{name}/avatar/review", s.requireMod(s.judgeAvatar))
	mux.HandleFunc("POST /u/{name}/follow", s.requireUser(s.follow))
	mux.HandleFunc("POST /u/{name}/block", s.requireUser(s.block))
	mux.HandleFunc("POST /u/{name}/coins", s.requireAdmin(s.adjustCoins))
	mux.HandleFunc("POST /checkin", s.requireUser(s.checkin))
	mux.HandleFunc("POST /u/{name}/restrict", s.requireMod(s.restrictUser))
	mux.HandleFunc("POST /u/{name}/unrestrict", s.requireMod(s.liftUser))
	mux.HandleFunc("POST /u/{name}/note", s.requireMod(s.addModNote))
	mux.HandleFunc("POST /admin/notes/{id}/delete", s.requireMod(s.dropModNote))
	mux.HandleFunc("POST /u/{name}/reset-link", s.requireAdmin(s.confirm("confirm.reset_link", s.resetLink)))
	mux.HandleFunc("POST /u/{name}/2fa-off", s.requireAdmin(s.confirm("confirm.2fa_off", s.adminTwoFactorOff)))
	mux.HandleFunc("POST /u/{name}/verify", s.requireAdmin(s.adminVerify))
	mux.HandleFunc("POST /u/{name}/rename", s.requireAdmin(s.adminRename))
	mux.HandleFunc("POST /u/{name}/email", s.requireAdmin(s.confirm("confirm.email", s.adminEmail)))
	mux.HandleFunc("GET /notifications", s.requireUser(s.notifications))
	mux.HandleFunc("GET /pending", s.requireUser(s.pending))
	mux.HandleFunc("POST /pending/{id}/withdraw", s.requireUser(s.withdrawHeld))
	mux.HandleFunc("POST /notifications/read-all", s.requireUser(s.readAllNotifications))
	mux.HandleFunc("GET /notifications/bell", s.bell)
	mux.HandleFunc("GET /notifications/dm", s.dmBadge)
	mux.HandleFunc("GET /messages", s.requireUser(s.inbox))
	mux.HandleFunc("GET /messages/{name}", s.requireUser(s.dmPage))
	mux.HandleFunc("POST /messages/{name}", s.requireUser(s.dmSend))
	mux.HandleFunc("GET /messages/{name}/new", s.requireUser(s.dmNew))
	mux.HandleFunc("GET /messages/{name}/older", s.requireUser(s.dmOlder))
	mux.HandleFunc("POST /messages/{name}/clear", s.requireUser(s.dmClear))
	mux.HandleFunc("POST /upload", s.uploadImage)
	mux.HandleFunc("GET /emoji/picker", s.emojiPicker)
	mux.HandleFunc("GET /uploads/{key...}", s.uploadFile)
	mux.HandleFunc("POST /files", s.uploadAttachment)
	mux.HandleFunc("GET /files/{code}", s.downloadFile)
	mux.HandleFunc("GET /captcha/{token}", s.captchaImage)
	mux.HandleFunc("POST /captcha/check", s.captchaCheck)

	mux.HandleFunc("GET /login", s.loginForm)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("GET /login/email", s.loginLinkForm)
	mux.HandleFunc("POST /login/email", s.loginLinkRequest)
	mux.HandleFunc("GET /login/email/{token}", s.loginLinkConfirm)
	mux.HandleFunc("POST /login/email/{token}", s.loginLinkUse)
	mux.HandleFunc("GET /login/phone", s.phoneForm(false))
	mux.HandleFunc("POST /login/phone", s.phoneSend(false))
	mux.HandleFunc("GET /login/phone/code", s.phoneCodeForm(false))
	mux.HandleFunc("POST /login/phone/code", s.phoneCode(false))
	mux.HandleFunc("POST /login/phone/again", s.phoneAgain(false))
	mux.HandleFunc("GET /login/2fa", s.twoFactorForm)
	mux.HandleFunc("POST /login/2fa", s.twoFactorLogin)
	mux.HandleFunc("GET /register", s.registerForm)
	mux.HandleFunc("POST /register", s.register)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("POST /login/passkey/options", s.loginPasskeyOptions)
	mux.HandleFunc("POST /login/passkey", s.loginPasskey)
	mux.HandleFunc("GET /settings", s.requireUser(s.settingsPage))
	for _, t := range views.SettingsTabs {
		mux.HandleFunc("GET /settings/"+string(t), s.requireUser(s.settingsPage))
	}
	mux.HandleFunc("GET /settings/username", s.requireUser(s.renamePage))
	mux.HandleFunc("GET /settings/username/check", s.requireUser(s.renameCheck))
	mux.HandleFunc("POST /settings/username", s.requireUser(s.renameSelf))
	mux.HandleFunc("POST /settings/passkeys/options", s.requireUser(s.confirmNoPassword("confirm.passkey", s.passkeyOptions)))
	mux.HandleFunc("POST /settings/passkeys", s.requireUser(s.passkeyAdd))
	mux.HandleFunc("POST /settings/passkeys/{id}/delete", s.requireUser(s.passkeyDelete))
	mux.HandleFunc("POST /settings/password", s.requireUser(s.confirmNoPassword("confirm.password", s.setPassword)))
	mux.HandleFunc("POST /settings/2fa/setup", s.requireUser(s.confirmNoPassword("confirm.2fa_on", s.twoFactorSetup)))
	mux.HandleFunc("POST /settings/2fa/enable", s.requireUser(s.twoFactorEnable))
	mux.HandleFunc("POST /settings/2fa/recovery", s.requireUser(s.twoFactorCodes))
	mux.HandleFunc("POST /settings/2fa/off", s.requireUser(s.twoFactorOff))
	mux.HandleFunc("POST /settings/devices/{id}/delete", s.requireUser(s.deviceDelete))
	mux.HandleFunc("POST /settings/apps/{id}/delete", s.requireUser(s.grantDrop))
	mux.HandleFunc("POST /settings/apps/{id}/card", s.requireUser(s.grantShow))
	mux.HandleFunc("POST /settings/devices/others", s.requireUser(s.devicesOthers))
	mux.HandleFunc("POST /settings/dm", s.requireUser(s.setDMOpen))
	mux.HandleFunc("POST /settings/pics", s.requireUser(s.setPicsHidden))
	mux.HandleFunc("POST /settings/notice", s.requireUser(s.setNoticeMail))
	mux.HandleFunc("GET /mail/off/{token}", s.unsubPage)
	mux.HandleFunc("POST /mail/off/{token}", s.unsubDo)
	mux.HandleFunc("POST /settings/export", s.requireUser(s.exportData))
	mux.HandleFunc("POST /settings/delete", s.requireUser(s.deleteAccount))
	mux.HandleFunc("GET /goodbye", s.goodbye)
	mux.HandleFunc("GET /privacy", s.policyPage(forum.PolicyPrivacy))
	mux.HandleFunc("GET /terms", s.policyPage(forum.PolicyTerms))
	mux.HandleFunc("POST /settings/oauth/{provider}/unlink", s.requireUser(s.oauthUnlink))
	mux.HandleFunc("GET /settings/phone", s.requireUser(s.confirm("confirm.phone", s.phoneForm(true))))
	mux.HandleFunc("POST /settings/phone", s.requireUser(s.confirm("confirm.phone", s.phoneSend(true))))
	mux.HandleFunc("GET /settings/phone/code", s.requireUser(s.phoneCodeForm(true)))
	mux.HandleFunc("POST /settings/phone/code", s.requireUser(s.phoneCode(true)))
	mux.HandleFunc("POST /settings/phone/again", s.requireUser(s.phoneAgain(true)))
	mux.HandleFunc("GET /oauth/signup", s.oauthSignupForm)
	mux.HandleFunc("POST /oauth/signup", s.oauthSignup)
	mux.HandleFunc("GET /oauth/authorize", s.requireUser(s.connect))
	mux.HandleFunc("POST /oauth/authorize", s.requireUser(s.connectDo))
	mux.HandleFunc("POST /oauth/token", s.connectToken)
	mux.HandleFunc("GET /oauth/userinfo", s.connectUser)
	mux.HandleFunc("GET /oauth/{provider}", s.confirm("confirm.oauth", s.oauthStart))
	mux.HandleFunc("POST /oauth/{provider}", s.requireAdmin(s.confirm("confirm.oauth", s.oauthReady)))
	mux.HandleFunc("GET /oauth/{provider}/callback", s.oauthCallback)
	mux.HandleFunc("GET /forgot", s.forgotForm)
	mux.HandleFunc("POST /forgot", s.forgot)
	mux.HandleFunc("GET /reset/done", s.resetDone)
	mux.HandleFunc("GET /reset/{token}", s.resetForm)
	mux.HandleFunc("POST /reset/{token}", s.reset)
	mux.HandleFunc("GET /verify", s.requireUser(s.verifyPage))
	mux.HandleFunc("POST /verify/resend", s.requireUser(s.verifyResend))
	mux.HandleFunc("POST /verify/email", s.requireUser(s.verifyChangeEmail))
	mux.HandleFunc("GET /verify/done", s.verifyDone)
	mux.HandleFunc("GET /verify/{token}", s.verifyForm)
	mux.HandleFunc("POST /verify/{token}", s.verifyConfirm)
	mux.HandleFunc("GET /lang/{code}", s.setLang)
	// 安装向导的地址：装好以后还有人打开（浏览器历史、日志里的链接），回首页。
	mux.HandleFunc("GET /setup", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/", http.StatusSeeOther) })
	// 安装向导从旧站搬数据时，页面每秒取一次进度；论坛起来了说明已经搬好，让页面跳到登录页。
	mux.HandleFunc("GET /setup/progress", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		hxRedirect(w, r, "/login?moved=1")
	})
	mux.HandleFunc("GET /skin/{name}", s.setSkin)
	mux.HandleFunc("GET /theme/{name}", s.setTheme)
	mux.HandleFunc("GET /mode/{mode}", s.setMode)
	mux.HandleFunc("GET /density/{density}", s.setDensity)

	mux.HandleFunc("GET /admin/find", s.requireAdmin(s.adminFind))
	mux.HandleFunc("GET /admin/stats", s.requireAdmin(s.statsPage))
	mux.HandleFunc("GET /admin", s.requireAdmin(s.admin))
	mux.HandleFunc("GET /admin/boards", s.requireAdmin(s.boardsAdmin))
	mux.HandleFunc("GET /admin/boards/new", s.requireAdmin(s.boardNew))
	mux.HandleFunc("GET /admin/front", s.requireAdmin(s.frontAdmin))
	mux.HandleFunc("GET /admin/signin", s.requireAdmin(s.signinAdmin))
	mux.HandleFunc("POST /admin/sections", s.requireAdmin(s.createSection))
	mux.HandleFunc("POST /admin/sections/{id}", s.requireAdmin(s.updateSection))
	mux.HandleFunc("POST /admin/sections/{id}/delete", s.requireAdmin(s.deleteSection))
	mux.HandleFunc("POST /admin/boards", s.requireAdmin(s.createBoard))
	mux.HandleFunc("GET /admin/boards/{id}", s.requireAdmin(s.boardEdit))
	mux.HandleFunc("POST /admin/boards/{id}", s.requireAdmin(s.boardUpdate))
	mux.HandleFunc("GET /admin/boards/{id}/delete", s.requireAdmin(s.boardDelete))
	mux.HandleFunc("POST /admin/boards/{id}/delete", s.requireAdmin(s.confirm("confirm.board_delete", s.boardDeletePost)))
	mux.HandleFunc("POST /admin/boards/{id}/mods", s.requireAdmin(s.boardMods))
	mux.HandleFunc("POST /admin/boards/{id}/guests", s.requireAdmin(s.boardGuests))
	mux.HandleFunc("POST /admin/boards/{id}/guests/{user}/delete", s.requireAdmin(s.boardGuestDrop))
	mux.HandleFunc("POST /admin/boards/{id}/tags", s.requireAdmin(s.boardTags))
	mux.HandleFunc("POST /admin/signin/oauth/{provider}", s.requireAdmin(s.confirm("confirm.conf", s.oauthSave)))
	mux.HandleFunc("POST /admin/signin/oauth/oidc", s.requireAdmin(s.confirm("confirm.conf", s.oidcSave)))
	mux.HandleFunc("POST /admin/signin/oauth/{provider}/off", s.requireAdmin(s.confirm("confirm.conf", s.oauthOff)))
	mux.HandleFunc("POST /admin/signin/sms", s.requireAdmin(s.confirm("confirm.conf", s.smsSave)))
	mux.HandleFunc("POST /admin/signin/sms/off", s.requireAdmin(s.confirm("confirm.conf", s.smsOff)))
	mux.HandleFunc("GET /admin/storage", s.requireAdmin(s.storageAdmin))
	mux.HandleFunc("POST /admin/storage", s.requireAdmin(s.confirm("confirm.conf", s.storageSave)))
	mux.HandleFunc("POST /admin/storage/cards", s.requireAdmin(s.cardsAdmin))
	mux.HandleFunc("POST /admin/storage/pics", s.requireAdmin(s.picsSave))
	mux.HandleFunc("POST /admin/storage/clean", s.requireAdmin(s.confirm("confirm.conf", s.picCleanSave)))
	mux.HandleFunc("GET /admin/site", s.requireAdmin(s.siteAdmin))
	mux.HandleFunc("POST /admin/site", s.requireAdmin(s.siteSave))
	mux.HandleFunc("POST /admin/site/url", s.requireAdmin(s.confirm("confirm.base", s.baseSave)))
	mux.HandleFunc("POST /admin/site/locale", s.requireAdmin(s.localeSave))
	mux.HandleFunc("POST /admin/site/logo", s.requireAdmin(s.lookLogo))
	mux.HandleFunc("POST /admin/site/css", s.requireAdmin(s.confirmBig("confirm.conf", cssFormBytes, s.lookCSS)))
	mux.HandleFunc("GET /admin/site/packs", s.requireAdmin(s.packsAdmin))
	mux.HandleFunc("POST /admin/site/packs", s.requireAdmin(s.confirmBig("confirm.pack", theme.MaxPackCSS+64<<10, s.packInstall)))
	mux.HandleFunc("GET /admin/site/packs/sample.css", s.requireAdmin(s.packSample))
	mux.HandleFunc("POST /admin/site/packs/{id}/delete", s.requireAdmin(s.packDelete))
	mux.HandleFunc("GET /admin/links", s.requireAdmin(s.linksAdmin))
	mux.HandleFunc("POST /admin/links", s.requireAdmin(s.linksSave))
	mux.HandleFunc("GET /admin/notice", s.requireAdmin(s.noticeAdmin))
	mux.HandleFunc("POST /admin/notice", s.requireAdmin(s.noticeSave))
	mux.HandleFunc("POST /admin/closed", s.requireAdmin(s.closedSave))
	mux.HandleFunc("GET /admin/mail", s.requireAdmin(s.mailAdmin))
	mux.HandleFunc("POST /admin/mail", s.requireAdmin(s.confirm("confirm.mail", s.mailSave)))
	mux.HandleFunc("POST /admin/mail/test", s.requireAdmin(s.mailTest))
	mux.HandleFunc("POST /admin/mail/notes", s.requireAdmin(s.mailNotes))
	mux.HandleFunc("POST /admin/mail/push", s.requireAdmin(s.pushAdmin))
	mux.HandleFunc("POST /admin/mail/off", s.requireAdmin(s.confirm("confirm.mail", s.mailOff)))
	mux.HandleFunc("GET /admin/ai", s.requireAdmin(s.aiAdmin))
	mux.HandleFunc("POST /admin/ai", s.requireAdmin(s.confirm("confirm.ai", s.aiSave)))
	mux.HandleFunc("POST /admin/ai/rules", s.requireAdmin(s.aiRulesSave))
	mux.HandleFunc("POST /admin/ai/test", s.requireAdmin(s.aiTest))
	mux.HandleFunc("POST /admin/ai/off", s.requireAdmin(s.confirm("confirm.ai", s.aiOff)))
	mux.HandleFunc("GET /admin/picreview", s.requireAdmin(s.picReviewAdmin))
	mux.HandleFunc("POST /admin/picreview", s.requireAdmin(s.confirm("confirm.picreview", s.picReviewSave)))
	mux.HandleFunc("POST /admin/picreview/rules", s.requireAdmin(s.picReviewRules))
	mux.HandleFunc("POST /admin/picreview/off", s.requireAdmin(s.confirm("confirm.picreview", s.picReviewOff)))
	mux.HandleFunc("POST /admin/sms", s.requireAdmin(s.smsLimitSave))
	mux.HandleFunc("POST /admin/sms/test", s.requireAdmin(s.smsTest))
	mux.HandleFunc("POST /admin/hero", s.requireAdmin(s.heroSave))
	mux.HandleFunc("POST /admin/hero/remove", s.requireAdmin(s.heroRemove))
	mux.HandleFunc("POST /admin/topics", s.requireAdmin(s.topicsSave))
	mux.HandleFunc("GET /admin/badges", s.requireAdmin(s.siteBadgesAdmin))
	mux.HandleFunc("POST /admin/badges", s.requireAdmin(s.siteBadgeSave))
	mux.HandleFunc("POST /admin/badges/{id}", s.requireAdmin(s.siteBadgeSave))
	mux.HandleFunc("POST /admin/badges/{id}/give", s.requireAdmin(s.siteBadgeGive))
	mux.HandleFunc("POST /admin/badges/{id}/take", s.requireAdmin(s.siteBadgeTake))
	mux.HandleFunc("POST /admin/badges/{id}/delete", s.requireAdmin(s.siteBadgeDelete))
	mux.HandleFunc("GET /admin/emoji", s.requireAdmin(s.emojiAdmin))
	mux.HandleFunc("POST /admin/emoji/packs", s.requireAdmin(s.emojiPackCreate))
	mux.HandleFunc("POST /admin/emoji/packs/{id}", s.requireAdmin(s.emojiPackUpdate))
	mux.HandleFunc("POST /admin/emoji/packs/{id}/toggle", s.requireAdmin(s.emojiPackToggle))
	mux.HandleFunc("POST /admin/emoji/packs/{id}/delete", s.requireAdmin(s.emojiPackDelete))
	mux.HandleFunc("POST /admin/emoji/packs/{id}/upload", s.requireAdmin(s.emojiUpload))
	mux.HandleFunc("POST /admin/emoji/items/{id}/rename", s.requireAdmin(s.emojiRename))
	mux.HandleFunc("POST /admin/emoji/items/{id}/delete", s.requireAdmin(s.emojiDelete))
	mux.HandleFunc("GET /admin/api", s.requireAdmin(s.apiAdmin))
	mux.HandleFunc("POST /admin/api", s.requireAdmin(s.confirm("confirm.api", s.apiCreate)))
	mux.HandleFunc("POST /admin/api/{id}/delete", s.requireAdmin(s.apiDelete))
	mux.HandleFunc("GET /admin/plugins", s.requireAdmin(s.pluginsAdmin))
	mux.HandleFunc("POST /admin/plugins/{key}/toggle", s.requireAdmin(s.pluginToggle))
	mux.HandleFunc("GET /admin/plugins/topup", s.requireAdmin(s.topupAdmin))
	mux.HandleFunc("POST /admin/plugins/topup/batches", s.requireAdmin(s.topupNew))
	mux.HandleFunc("POST /admin/plugins/topup/shop", s.requireAdmin(s.topupShopSave))
	mux.HandleFunc("POST /admin/plugins/topup/find", s.requireAdmin(s.topupFind))
	mux.HandleFunc("GET /admin/plugins/topup/{id}", s.requireAdmin(s.topupBatch))
	mux.HandleFunc("GET /admin/plugins/topup/{id}/open", s.requireAdmin(s.topupOpened))
	mux.HandleFunc("GET /admin/plugins/topup/{id}/codes.txt", s.requireAdmin(s.topupCodes))
	mux.HandleFunc("POST /admin/plugins/topup/{id}/{do}", s.requireAdmin(s.topupDo))
	mux.HandleFunc("GET /admin/plugins/vip", s.requireAdmin(s.vipAdmin))
	mux.HandleFunc("POST /admin/plugins/vip", s.requireAdmin(s.vipSet))
	mux.HandleFunc("POST /admin/plugins/vip/give", s.requireAdmin(s.vipGive))
	mux.HandleFunc("POST /admin/plugins/vip/take", s.requireAdmin(s.vipTake))
	mux.HandleFunc("GET /admin/plugins/shop", s.requireAdmin(s.shopAdmin))
	mux.HandleFunc("POST /admin/plugins/shop/items", s.requireAdmin(s.shopSave))
	mux.HandleFunc("POST /admin/plugins/shop/items/{id}", s.requireAdmin(s.shopSave))
	mux.HandleFunc("POST /admin/plugins/shop/items/{id}/{do}", s.requireAdmin(s.shopItemDo))
	mux.HandleFunc("GET /admin/plugins/shop/orders", s.requireAdmin(s.shopOrdersAdmin))
	mux.HandleFunc("POST /admin/plugins/shop/orders/{id}", s.requireAdmin(s.shopOrderDo))
	mux.HandleFunc("GET /admin/apps", s.requireAdmin(s.appsAdmin))
	mux.HandleFunc("POST /admin/apps", s.requireAdmin(s.confirm("confirm.app", s.appSave)))
	mux.HandleFunc("POST /admin/apps/{id}", s.requireAdmin(s.confirm("confirm.app", s.appSave)))
	mux.HandleFunc("POST /admin/apps/{id}/key", s.requireAdmin(s.confirm("confirm.app", s.appDo(s.appKey))))
	mux.HandleFunc("POST /admin/apps/{id}/face", s.requireAdmin(s.confirm("confirm.app", s.appDo(s.appFace))))
	mux.HandleFunc("POST /admin/apps/{id}/toggle", s.requireAdmin(s.appDo(s.appToggle)))
	mux.HandleFunc("POST /admin/apps/{id}/delete", s.requireAdmin(s.confirm("confirm.app", s.appDo(s.appDelete))))
	mux.HandleFunc("GET /admin/webhooks", s.requireAdmin(s.hooksAdmin))
	mux.HandleFunc("POST /admin/webhooks", s.requireAdmin(s.confirm("confirm.hook", s.hookSave)))
	mux.HandleFunc("POST /admin/webhooks/{id}", s.requireAdmin(s.confirm("confirm.hook", s.hookSave)))
	mux.HandleFunc("POST /admin/webhooks/{id}/toggle", s.requireAdmin(s.hookToggle))
	mux.HandleFunc("POST /admin/webhooks/{id}/test", s.requireAdmin(s.hookTest))
	mux.HandleFunc("POST /admin/webhooks/{id}/delete", s.requireAdmin(s.hookDelete))
	s.apiRoutes(mux)
	mux.HandleFunc("GET /admin/register", s.requireAdmin(s.registerAdmin))
	mux.HandleFunc("POST /admin/register", s.requireAdmin(s.registerRulesSave))
	mux.HandleFunc("GET /admin/pace", s.requireAdmin(s.paceAdmin))
	mux.HandleFunc("POST /admin/pace", s.requireAdmin(s.paceSave))
	mux.HandleFunc("GET /admin/points", s.requireAdmin(s.pointsAdmin))
	mux.HandleFunc("POST /admin/points", s.requireAdmin(s.pointsSave))
	mux.HandleFunc("GET /admin/ip", s.requireAdmin(s.ipAdmin))
	mux.HandleFunc("POST /admin/ip", s.requireAdmin(s.ipBan))
	mux.HandleFunc("POST /admin/ip/remove", s.requireAdmin(s.ipUnban))
	mux.HandleFunc("GET /admin/invites", s.requireAdmin(s.invitesAdmin))
	mux.HandleFunc("POST /admin/invites", s.requireAdmin(s.inviteCreate))
	mux.HandleFunc("POST /admin/invites/mode", s.requireAdmin(s.inviteModeSave))
	mux.HandleFunc("POST /admin/invites/{id}/revoke", s.requireAdmin(s.inviteRevoke))
	mux.HandleFunc("GET /admin/policies", s.requireAdmin(s.policiesAdmin))
	mux.HandleFunc("POST /admin/policies/{name}", s.requireAdmin(s.policySave))
	mux.HandleFunc("GET /admin/words", s.requireAdmin(s.wordsAdmin))
	mux.HandleFunc("POST /admin/words", s.requireAdmin(s.wordsSave))
	mux.HandleFunc("POST /admin/words/test", s.requireAdmin(s.wordsTest))
	mux.HandleFunc("GET /admin/review", s.requireAnyMod(s.reviewQueue))
	mux.HandleFunc("POST /admin/review/{id}/approve", s.requireAnyMod(s.reviewApprove))
	mux.HandleFunc("POST /admin/review/{id}/reject", s.requireAnyMod(s.reviewReject))
	mux.HandleFunc("GET /admin/review/settings", s.requireAdmin(s.reviewSettings))
	mux.HandleFunc("POST /admin/review/settings", s.requireAdmin(s.reviewSettingsSave))
	mux.HandleFunc("GET /admin/captcha", s.requireAdmin(s.captchaAdmin))
	mux.HandleFunc("POST /admin/captcha", s.requireAdmin(s.captchaSave))
	mux.HandleFunc("POST /admin/captcha/turnstile", s.requireAdmin(s.confirm("confirm.conf", s.turnstileSave)))
	mux.HandleFunc("POST /admin/captcha/turnstile/off", s.requireAdmin(s.confirm("confirm.conf", s.turnstileOff)))
	mux.HandleFunc("GET /same", s.requireUser(s.same))
	mux.HandleFunc("GET /admin/same", s.requireMod(s.sameAdmin))
	mux.HandleFunc("POST /admin/same", s.requireMod(s.sameDecide))
	mux.HandleFunc("POST /admin/same/settings", s.requireAdmin(s.sameSave))
	mux.HandleFunc("GET /admin/report-hide", s.requireAdmin(s.reportHideAdmin))
	mux.HandleFunc("POST /admin/report-hide", s.requireAdmin(s.reportHideSave))
	mux.HandleFunc("GET /admin/hours", s.requireAdmin(s.hoursAdmin))
	mux.HandleFunc("POST /admin/hours", s.requireAdmin(s.hoursSave))
	mux.HandleFunc("GET /admin/reports", s.requireAnyMod(s.reports))
	mux.HandleFunc("POST /admin/reports/{id}/dismiss", s.requireAnyMod(s.dismissReports))
	mux.HandleFunc("POST /p/{id}/images", s.requireAnyMod(s.judgePics))
	mux.HandleFunc("GET /admin/users", s.requireAdmin(s.usersAdmin))
	mux.HandleFunc("POST /admin/users", s.requireAdmin(s.usersManage))
	mux.HandleFunc("POST /admin/users/add", s.requireAdmin(s.userAdd))
	mux.HandleFunc("POST /admin/users/delete", s.requireAdmin(s.confirm("confirm.remove_user", s.usersRemove)))
	mux.HandleFunc("GET /admin/posts", s.requireMod(s.postsAdmin))
	mux.HandleFunc("POST /admin/posts", s.requireMod(s.postsManage))
	mux.HandleFunc("GET /admin/posts/purge", s.requireAdmin(s.purgeAsk))
	mux.HandleFunc("POST /admin/posts/purge", s.requireAdmin(s.confirm("confirm.purge", s.purgePosts)))
	mux.HandleFunc("GET /admin/welcome", s.requireAdmin(s.welcomePage))
	mux.HandleFunc("POST /admin/welcome", s.requireAdmin(s.welcomeSave))
	mux.HandleFunc("POST /admin/welcome/preview", s.requireAdmin(s.welcomePreview))
	mux.HandleFunc("GET /admin/notify", s.requireAdmin(s.notifyPage))
	mux.HandleFunc("GET /admin/notify/count", s.requireAdmin(s.notifyCount))
	mux.HandleFunc("POST /admin/notify", s.requireAdmin(s.confirm("confirm.notify", s.notifySend)))
	mux.HandleFunc("POST /admin/notify/{id}/recall", s.requireAdmin(s.notifyRecall))
	mux.HandleFunc("GET /admin/bans", s.requireMod(s.bans))
	mux.HandleFunc("GET /admin/log", s.requireMod(s.modLog))
	mux.HandleFunc("GET /admin/database", s.requireAdmin(s.databasePage))
	mux.HandleFunc("POST /admin/database/move", s.requireAdmin(s.confirm("confirm.dbmove", s.dbMoveStart)))
	mux.HandleFunc("POST /admin/database/move/stop", s.requireAdmin(s.dbMoveStop))
	mux.HandleFunc("POST /admin/database/move/switch", s.requireAdmin(s.confirm("confirm.dbmove", s.dbMoveSwitch)))
	mux.HandleFunc("POST /admin/database/move/back", s.requireAdmin(s.dbMoveBack))
	mux.HandleFunc("POST /admin/database/move/done", s.requireAdmin(s.dbMoveDone))
	mux.HandleFunc("GET /admin/update", s.requireAdmin(s.updatePanel))
	mux.HandleFunc("POST /admin/update/check", s.requireAdmin(s.updateCheck))
	mux.HandleFunc("POST /admin/update/apply", s.requireAdmin(s.updateApply))
	mux.HandleFunc("POST /admin/update/mode", s.requireAdmin(s.confirm("confirm.conf", s.updateMode)))
	mux.HandleFunc("POST /admin/backup/settings", s.requireAdmin(s.confirm("confirm.conf", s.backupSettings)))
	mux.HandleFunc("GET /admin/backup", s.requireAdmin(s.backupPanel))
	mux.HandleFunc("POST /admin/backup", s.requireAdmin(s.backupRun))
	mux.HandleFunc("POST /admin/backup/sync", s.requireAdmin(s.backupSync))
	mux.HandleFunc("POST /admin/backup/token", s.requireAdmin(s.confirm("confirm.token", s.backupToken)))
	mux.HandleFunc("POST /admin/backup/token/cancel", s.requireAdmin(s.backupTokenCancel))
	mux.HandleFunc("GET /admin/backups/{name}", s.requireAdmin(s.confirm("confirm.download", s.backupDownload)))
	mux.HandleFunc("POST /admin/backups/{name}", s.requireAdmin(s.confirm("confirm.download", s.backupReady)))
	mux.HandleFunc("POST /admin/backups/{name}/delete", s.requireAdmin(s.confirm("confirm.bak_delete", s.backupDelete)))
	mux.HandleFunc("POST /admin/backup/move/stop", s.requireAdmin(s.backupMoveStop))
	// 换服务器：新服务器用旧站后台生成的迁移令牌来拉数据，不走登录。
	mux.HandleFunc("GET /migrate/export", s.migrateExport)
	// 同步转移（不停机换服务器）：begin 用迁移令牌换同步密钥，其余的都要同步密钥。
	mux.HandleFunc("POST /migrate/sync/begin", s.syncBegin)
	mux.HandleFunc("POST /migrate/sync/changes", s.syncAuth(s.syncChanges))
	mux.HandleFunc("POST /migrate/sync/sums", s.syncAuth(s.syncSums))
	mux.HandleFunc("POST /migrate/sync/rows", s.syncAuth(s.syncRows))
	mux.HandleFunc("GET /migrate/sync/uploads", s.syncAuth(s.syncUploads))
	mux.HandleFunc("GET /migrate/sync/upload", s.syncAuth(s.syncUpload))
	mux.HandleFunc("POST /migrate/sync/freeze", s.syncAuth(s.syncFreeze))
	mux.HandleFunc("POST /migrate/sync/thaw", s.syncAuth(s.syncThaw))
	mux.HandleFunc("POST /migrate/sync/finish", s.syncAuth(s.syncFinish))

	mux.HandleFunc("/", s.notFound)
	return mux
}

func (s *Server) parseForm(w http.ResponseWriter, r *http.Request) bool {
	return s.parseFormLimit(w, r, maxFormBytes)
}

// parseFormLimit 是 parseForm，但表单可以比平常大（后台的敏感词表）。
func (s *Server) parseFormLimit(w http.ResponseWriter, r *http.Request, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.svc.Ping(ctx); err != nil {
		s.log.Error("健康检查失败", "err", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("database unavailable\n"))
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

// ---- 列表 ----

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	s.guestCached(w, r, func(w http.ResponseWriter, r *http.Request) { s.list(w, r, nil, false) })
}

func (s *Server) board(w http.ResponseWriter, r *http.Request) { s.guestCached(w, r, s.boardPage) }

func (s *Server) boardPage(w http.ResponseWriter, r *http.Request) {
	b, err := s.svc.BoardFor(r.Context(), r.PathValue("slug"), currentUser(r.Context()))
	var gate *forum.VIPError
	locked := errors.As(err, &gate)
	if locked {
		b = gate.Board // 不是会员：标题看得到，点进去才拦
	} else if errors.Is(err, forum.ErrNotFound) && s.goneBoard(w, r, "") {
		return
	} else if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.list(w, r, b, locked)
}

// list 是首页和版块页（b 不为空）。locked 是会员版块给不是会员的人看：只列标题。
func (s *Server) list(w http.ResponseWriter, r *http.Request, b *ent.Board, locked bool) {
	ctx := r.Context()
	q := r.URL.Query()
	d := views.ListData{Board: b, Locked: locked, Sort: forum.ParseSort(q.Get("sort")), Page: min(max(atoi(q.Get("page"), 1), 1), 1000)}
	me := currentUser(ctx)
	if d.Sort == forum.SortFollow && me == nil {
		redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()))
		return
	}
	opts := forum.ListOptions{Sort: d.Sort, Page: d.Page, Locked: locked}
	title := ""
	var err error
	if b != nil {
		opts.BoardID = b.ID
		title = b.Name
		d.Tags = forum.TagsOf(b)
		if v := q.Get("tag"); v != "" {
			// 标签删掉了、编号是乱写的：跳到不带标签的那一页。跳转不进游客缓存，随便写编号占不了地方。
			tag, ok := d.Tags.Find(atoi(v, 0))
			if !ok || v != strconv.Itoa(tag.ID) {
				redirect(w, r, views.ListURL(b, tag.ID, d.Sort, d.Page))
				return
			}
			d.Tag, opts.Tag = tag.ID, tag.ID
			title = tag.Name + " · " + b.Name
		}
		site, err := s.svc.HoursSettings(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Denied = s.svc.ThreadDenied(me, b, site)
		if d.Mods, err = s.svc.BoardMods(ctx, b.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if me != nil {
		d.LoggedIn, opts.Viewer = true, me.ID
		// 屏蔽的人发的主题不列出来（匿名主题照常列，见 forum.ListOptions.Hide）。
		if opts.Hide, err = s.svc.BlockedIDs(ctx, me.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if d.Threads, d.HasMore, err = s.svc.ListThreads(ctx, opts); err != nil {
		s.serverError(w, r, err)
		return
	}
	if locked {
		lockedList(d.Threads)
	}
	if d.HelpTab, err = s.helpTab(ctx, b, d.Sort, opts.Viewer); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Boards, err = s.svc.BoardsFor(ctx, me); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Sections, err = s.svc.SectionsOf(ctx, d.Boards); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Stats, err = s.cachedStats(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if s.skinOf(r) == "tide" {
		// 侧栏的本周热议读不出来时照常显示列表，只是少一张卡。
		if d.Hot, err = s.cachedHot(ctx); err != nil {
			s.log.Warn("读本周热议失败", "err", err)
		}
		d.Checkin = s.svc.CheckinStateOf(currentUser(ctx))
	}
	d.Hero = b == nil && d.Page == 1
	if d.Hero {
		// 插画设置读不出来时首页照常显示，只是没有插画。
		if d.Art, err = s.svc.HeroArt(ctx); err != nil {
			s.log.Error("读首屏插画设置失败", "err", err)
		}
		d.Apps = s.homeCards(ctx)
	}
	// "今日看点"也一样，读不出来就不显示。版块页也要：窗口够宽时排成三栏，右边放的就是它。
	if d.Today, err = s.cachedToday(ctx); err != nil {
		s.log.Warn("读今日看点失败", "err", err)
	}
	p := s.page(r, title)
	p.Canonical = pagedURL("/", d.Page)
	if b != nil {
		p.Canonical = views.ListURL(b, d.Tag, forum.SortHot, d.Page) // 只看一个标签的单算一份，排序不算
		p.Desc = b.Description
		if forum.BoardPublic(b) {
			p.Feeds = append([]views.FeedLink{views.BoardFeed(ctx, p.SiteName, b)}, p.Feeds...)
		} else {
			p.NoIndex = true
		}
	}
	if d.Hero && d.Art.On() {
		p.Share.Image = d.Art.Image
	}
	mine := slices.Concat(d.Threads, d.Hot)
	if locked {
		mine = d.Hot // 打不开的帖子不标有没有新回复
	}
	s.render(w, s.withReads(r, mine...), http.StatusOK, views.ListPage(p, d))
}

// pagedURL 是列表的规范地址：第一页不带页码。排序、密度这些参数不算，搜索引擎只收一份。
func pagedURL(path string, page int) string {
	if page > 1 {
		return path + "?page=" + strconv.Itoa(page)
	}
	return path
}

// ---- 帖子 ----

func (s *Server) thread(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	t, err := s.svc.ThreadFor(r.Context(), id, currentUser(r.Context()))
	if err != nil {
		if !errors.Is(err, forum.ErrNotFound) || !s.mergedAway(w, r, id) {
			s.handleErr(w, r, err)
		}
		return
	}
	q := r.URL.Query()
	page := atoi(q.Get("page"), 1)
	var o threadOpts
	if f := atoi(q.Get("quote"), 0); f > 0 {
		o.to, o.quote = f, true
	} else {
		o.to = atoi(q.Get("reply"), 0)
	}
	o.open, o.cpage = atoi(q.Get("open"), 0), atoi(q.Get("cpage"), 1)
	o.cmForm, o.cmReplyTo = atoi(q.Get("sub"), 0), atoi(q.Get("rc"), 0)
	o.by, o.used = atoi(q.Get("by"), 0), q.Get("used")
	o.shills = q.Get("shill") == "1"
	// ?c= 是通知里的评论链接：翻到那一楼所在的页，把楼中楼展开到那条评论所在的页。
	if cid := atoi(q.Get("c"), 0); cid > 0 {
		if c, err := s.svc.Comment(r.Context(), cid); err == nil && c.Edges.Post.ThreadID == t.ID {
			cp, err := s.svc.CommentPage(r.Context(), c)
			if err != nil {
				s.serverError(w, r, err)
				return
			}
			page, o.open, o.cpage, o.by = forum.PageOfFloor(c.Edges.Post.Floor), c.PostID, cp, 0
		}
	}
	s.see(r, t)
	s.renderThread(w, r, t, page, o, http.StatusOK)
}

// threadOpts 是帖子页上预先打开、填好的东西。
type threadOpts struct {
	body, err string
	solve     bool // "同时标为已解决"是勾着的
	noPics    bool // "不放进星图"是勾着的
	to        int  // 回复框回复哪一楼，0 表示不回复某一楼
	quote     bool // 回复框里放进那一楼的引用（没开 JS 时点"引用"）

	open, cpage   int    // 展开哪一层楼（楼层 ID）的楼中楼、第几页
	cmForm        int    // 哪一层楼（楼层 ID）的评论框直接显示
	cmBody, cmErr string // 评论框里的内容和错误
	cmReplyTo     int    // 评论框回复哪条评论

	by int // 只看写这一层楼的人（1 是楼主），0 表示看全部

	shills bool // 查有没有托

	used                string // 刚用好的道具
	prop, propErr, tint string // 没用成的道具、为什么、选的颜色
}

// onlyView 是"只看某人"：by 是地址里的楼层号。没有这一层、看不了时返回 nil，照常显示全部。
func (s *Server) onlyView(ctx context.Context, t *ent.Thread, by int) (*views.OnlyView, error) {
	if by < 1 {
		return nil, nil
	}
	u, err := s.svc.FloorAuthor(ctx, t, by)
	if errors.Is(err, forum.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if u.ID == t.AuthorID {
		by = 1 // 楼主写的别的楼层，和只看楼主是一回事
	}
	return &views.OnlyView{By: by, User: u, Deleted: forum.CanModerateThread(currentUser(ctx), t)}, nil
}

func (s *Server) renderThread(w http.ResponseWriter, r *http.Request, t *ent.Thread, page int, draft threadOpts, status int) {
	ctx := r.Context()
	only, err := s.onlyView(ctx, t, draft.by)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	pages := forum.Pages(t)
	if only != nil {
		if only.Total, err = s.svc.CountPostsBy(ctx, t, only.User.ID, only.Deleted); err != nil {
			s.serverError(w, r, err)
			return
		}
		pages = max(forum.PageOfFloor(only.Total), 1)
	}
	page = min(max(page, 1), pages)
	var posts []*ent.Post
	if only != nil {
		posts, err = s.svc.PostsBy(ctx, t, only.User.ID, page, only.Deleted)
	} else {
		posts, err = s.svc.Posts(ctx, t, page)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	hasOP := len(posts) > 0 && posts[0].Floor == 1 // 1 楼在这一页：投票、竞猜、抽楼结果跟着它
	ids := make([]int, len(posts))
	for i, p := range posts {
		ids[i] = p.ID
	}
	viewer := 0
	if u := currentUser(ctx); u != nil {
		viewer = u.ID
	}
	rx, err := s.svc.ReactionSummary(ctx, ids, viewer)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v, err := s.viewerFor(r, t, posts)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v.Page = page
	shills, shillErr, err := s.askShills(ctx, t, &v, draft.shills && only == nil)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if v.Trade, err = s.svc.TradeWatch(ctx, t, v.User); err != nil {
		s.serverError(w, r, err)
		return
	}
	if only != nil {
		v.By, v.Page = only.By, 1 // 没开 JS 时点收藏、关注，回到 1 楼那一页
	}
	if v.Mark, err = s.markOf(ctx, viewer, t.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if v.Watching, err = s.svc.Watching(ctx, viewer, t.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	// 被抽中过的楼层标上"抽中"；抽过楼的话第一页 1 楼下面放抽楼结果。
	if v.Drawn, err = s.svc.DrawnPosts(ctx, t.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	var draws []*ent.Draw
	if hasOP && len(v.Drawn) > 0 {
		if draws, err = s.svc.Draws(ctx, t.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	d := views.ThreadData{
		Thread: t, Posts: posts, Reactions: rx,
		Page: page, Pages: pages,
		ReplyBody: draft.body, ReplyError: draft.err, ReplySolve: draft.solve, ReplyNoPics: draft.noPics,
		Viewer: v, Draws: draws, Only: only,
		CanShill: s.svc.CanAskShills(ctx, v.User, t), Shills: shills, ShillErr: shillErr,
	}
	if draft.to > 0 && v.User != nil && !v.Muted {
		// 楼层不存在或者已经删除时当作没有回复对象。
		if d.ReplyTo, err = s.svc.PostAt(ctx, t.ID, draft.to); err != nil && !errors.Is(err, forum.ErrNotFound) {
			s.serverError(w, r, err)
			return
		}
		if d.ReplyTo != nil && draft.quote && d.ReplyBody == "" {
			d.ReplyBody = views.Quote(ctx, t, d.ReplyTo)
		}
	}
	// 自己还在等审核（或者被驳回了）的，只给自己看：回帖放在最后一页的楼层后面，楼中楼放在它那层楼下面。
	var held map[int][]views.HeldView
	if d.Held, held, err = s.heldIn(ctx, t.ID, page == pages && only == nil); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Comments, err = s.commentBlocks(ctx, posts, draft, held); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Props, err = s.propsFor(ctx, t, draft); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.People, err = s.threadPeople(ctx, t); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.SunkDay, err = s.svc.ThreadSalvage(ctx, t.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if hasOP && t.IsPoll {
		if d.Poll, err = s.svc.Poll(ctx, t, v.User); err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Revote = r.URL.Query().Get("revote") == "1"
	}
	if hasOP && t.IsWager {
		if d.Wager, err = s.svc.Wager(ctx, t, v.User); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if hasOP && t.DeletedAt == nil {
		d.App, d.Viewer.CanCard = s.threadCard(ctx, t, v.User)
		d.Viewer.CanCard = d.Viewer.CanCard && !v.Muted
	}
	if s.skinOf(r) == "tide" && t.ReplyCount > 0 {
		// 潮汐风格侧栏的楼层深度尺要标出楼主说话的楼层，别的风格用不上，不查。
		if d.OPFloors, err = s.svc.OPFloors(ctx, t, views.RulerMarks); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if forum.CanModerateThread(v.User, t) {
		// 能移过去的版块：自己看得到、也能发主题的（见 forum.MoveThread），加上现在这个。
		if d.Boards, err = s.svc.ViewableBoards(ctx, v.User); err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Boards = slices.DeleteFunc(d.Boards, func(b *ent.Board) bool {
			return b.ID != t.BoardID && !s.svc.CanMoveTo(v.User, b)
		})
		if d.Sections, err = s.svc.SectionsOf(ctx, d.Boards); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	// 1 楼给搜索引擎和分享卡片用（描述、配图、结构化数据），第一页以外另外查一次。
	if hasOP && posts[0].DeletedAt == nil {
		d.OP = posts[0]
	} else if !hasOP {
		if d.OP, err = s.svc.PostAt(ctx, t.ID, 1); err != nil && !errors.Is(err, forum.ErrNotFound) {
			s.serverError(w, r, err)
			return
		}
	}
	p := s.page(r, t.Title)
	p.Canonical = pagedURL("/t/"+strconv.Itoa(t.ID), page)
	if only != nil {
		p.Canonical = pagedURL("/t/"+strconv.Itoa(t.ID), 1) // 只看某人是同一个帖子的一部分，搜索引擎只认全部的那一页
	}
	p.Share = views.Share{Article: true, Published: t.CreatedAt, Image: t.VideoCover}
	if d.OP != nil {
		p.Desc = views.Excerpt(d.OP.BodyHTML, 120)
		if p.Share.Image == "" {
			p.Share.Image = views.FirstImage(ctx, d.OP.BodyHTML)
		}
	}
	if forum.PicsGuarded(t.Edges.Board) {
		p.Share.Image = "" // 会员版块、指定的人才能看的版块，页面上不出现图片原来的地址（见 views/vip.go）
	}
	if t.DeletedAt != nil {
		p.NoIndex = true // 删掉的主题只有版主看得到
	} else if !forum.BoardPublic(t.Edges.Board) {
		p.NoIndex = true // 不是谁都能看的版块，没有订阅
	} else {
		p.Feeds = append([]views.FeedLink{views.ThreadFeed(ctx, t)}, p.Feeds...)
	}
	// 只看某人时，翻到最后一页才提示这个人的新发言，前面的页上提示了也没地方放。
	if t.DeletedAt == nil && (only == nil || page == pages) {
		p.LiveThread = t.ID
		if only != nil {
			d.Only.Live = s.liveAuthor(t.ID, only.User.ID)
		}
		if p.User != nil {
			p.LiveMe = s.liveAuthor(t.ID, p.User.ID)
		}
	}
	if p.Unread > 0 {
		// 这一页上的楼层算读过了：把对应的通知标为已读，铃铛上的数字跟着变。
		var live []int
		for _, post := range posts {
			if post.DeletedAt == nil {
				live = append(live, post.ID)
			}
		}
		if n, err := s.svc.MarkPostsRead(ctx, viewer, live); err != nil {
			s.log.Warn("标记通知已读失败", "err", err)
		} else if n > 0 {
			p.Unread = s.unread(r)
		}
	}
	if only == nil {
		d.ReadAt = s.opened(r, t, page)
	}
	if only == nil && page == pages && t.DeletedAt == nil {
		// 看完最后一页才推荐别的。挑不出来时帖子照常显示。
		var reads *forum.ReadState
		if d.More, reads, err = s.moreThreads(ctx, t); err != nil {
			s.log.Warn("挑接着看的帖子失败", "err", err)
		}
		r = r.WithContext(views.WithReads(ctx, reads))
	}
	s.render(w, s.withDraft(r, views.DraftReply(t.ID), draft.body != ""), status, views.ThreadPage(p, d))
}

func (s *Server) reply(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	body := r.PostFormValue("body")
	replyTo := atoi(r.PostFormValue("reply_to"), 0)
	if !s.allowMe(s.postLimit, r) {
		s.replyFailed(w, r, id, body, replyTo, "err.rate_limited", http.StatusTooManyRequests)
		return
	}
	// 版主来补上、楼主自己解决了时，回帖的同时标为已解决（见 forum.ReplySolve）。
	solve := r.PostFormValue("solve") == "1"
	in := forum.ReplyInput{ReplyTo: replyTo, Solve: solve, NoPics: r.PostFormValue("no_pics") == "1"}
	p, err := s.svc.ReplyIn(ctx, currentUser(ctx), id, body, in)
	var fe forum.FormError
	var held *forum.HeldError
	var denied *forum.BoardDenied
	switch {
	case errors.As(err, &held):
		s.replyHeld(w, r, id, held.Item)
		return
	case errors.As(err, &denied):
		s.replyFailed(w, r, id, body, replyTo, views.DeniedText(ctx, denied), http.StatusForbidden)
		return
	case errors.As(err, &fe):
		s.replyFailed(w, r, id, body, replyTo, fe["body"], http.StatusUnprocessableEntity)
		return
	case errors.Is(err, forum.ErrLocked):
		s.replyFailed(w, r, id, body, replyTo, "err.locked", http.StatusForbidden)
		return
	case errors.Is(err, forum.ErrMuted):
		s.replyFailed(w, r, id, body, replyTo, "err.muted", http.StatusForbidden)
		return
	case errors.Is(err, forum.ErrUnverified):
		s.replyFailed(w, r, id, body, replyTo, "err.unverified", http.StatusForbidden)
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}

	s.draftDone(w, r, views.DraftReply(id))
	if solve {
		s.helped.forget()
	}
	if !solve && s.replyUnlocked(w, r, id, p) {
		return
	}
	// HTMX 请求且新楼层就在当前页：只返回这一层楼，追加到列表末尾。否则整页跳到新楼层。
	if isHTMX(r) && forum.PageOfFloor(p.Floor) == atoi(r.PostFormValue("page"), 0) {
		if solve {
			// 标题上的标记、求助卡、每层楼的"采纳"都变了，整页刷新（跳到只有 # 后面不一样的地址不会刷新）。
			w.Header().Set("HX-Refresh", "true")
			return
		}
		t, err := s.svc.ThreadFor(ctx, id, currentUser(ctx))
		if err != nil {
			s.handleErr(w, r, err)
			return
		}
		v, err := s.viewerFor(r, t, []*ent.Post{p})
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.render(w, r, http.StatusOK, views.NewReply(t, p, v, s.sideNews(r, t, nil, atoi(r.PostFormValue("page"), 0), v)))
		return
	}
	redirect(w, r, views.FloorURL(id, p.Floor))
}

// sideNews 准备就地多出几层楼以后右边要换上的那几块：参与的人、潮汐风格的楼层深度尺、最新一层的链接。
// page 是正在看的那一页，不知道时（0）不换。查不出来也不换，新楼层照常出来。
func (s *Server) sideNews(r *http.Request, t *ent.Thread, only *views.OnlyView, page int, v views.Viewer) *views.ThreadData {
	if page < 1 {
		return nil
	}
	ctx := r.Context()
	d := &views.ThreadData{Thread: t, Page: page, Pages: forum.Pages(t), Only: only, Viewer: v}
	var err error
	if only != nil {
		d.Pages = page
		d.Posts, err = s.svc.PostsBy(ctx, t, only.User.ID, page, only.Deleted)
	} else {
		d.Posts, err = s.svc.Posts(ctx, t, page)
	}
	if err == nil {
		d.People, err = s.threadPeople(ctx, t)
	}
	if err == nil && !v.SideCard {
		d.OPFloors, err = s.svc.OPFloors(ctx, t, views.RulerMarks)
	}
	if err != nil {
		s.log.Warn("查帖子右边的内容失败", "err", err)
		return nil
	}
	return d
}

// replyUnlocked 处理"回帖以后才看得到的内容刚打开"：回帖的那一页上有这种内容时就地打开，告诉他能看了；
// 没开 JS 时回到有这种内容的那层楼。这时返回 true。别的情况照平常的来，返回 false。
func (s *Server) replyUnlocked(w http.ResponseWriter, r *http.Request, id int, p *ent.Post) bool {
	ctx := r.Context()
	page := atoi(r.PostFormValue("page"), 0)
	t, err := s.svc.ThreadFor(ctx, id, currentUser(ctx))
	if err != nil {
		return false // 回帖已经发出去了，后面照平常的走，会再报一次
	}
	opened, err := s.svc.Unlocked(ctx, currentUser(ctx), t, p, page)
	if err != nil {
		s.log.Warn("查回复可见的内容失败", "err", err)
	}
	if len(opened) == 0 {
		return false
	}
	if !isHTMX(r) {
		redirect(w, r, views.FloorURL(id, opened[0].Floor))
		return true
	}
	v, err := s.viewerFor(r, t, append([]*ent.Post{p}, opened...))
	if err != nil {
		s.serverError(w, r, err)
		return true
	}
	s.render(w, r, http.StatusOK, views.ReplyUnlocked(t, p, forum.PageOfFloor(p.Floor) == page, v, opened, s.sideNews(r, t, nil, page, v)))
	return true
}

// replyFailed 显示回帖错误（key 是文案键，或者已经写好的一句话）：HTMX 请求只把错误文字放进回复框下面，普通请求重新渲染整页并保留已写的内容。
func (s *Server) replyFailed(w http.ResponseWriter, r *http.Request, threadID int, body string, replyTo int, key string, status int) {
	msg := i18n.T(r.Context(), key)
	if isHTMX(r) {
		w.Header().Set("HX-Retarget", "#reply-error")
		w.Header().Set("HX-Reswap", "innerHTML")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html.EscapeString(msg)))
		return
	}
	t, err := s.svc.ThreadFor(r.Context(), threadID, currentUser(r.Context()))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.renderThread(w, r, t, forum.Pages(t), threadOpts{body: body, err: msg, to: replyTo, solve: r.PostFormValue("solve") == "1", noPics: r.PostFormValue("no_pics") == "1"}, status)
}

func (s *Server) react(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	if !s.allowMe(s.reactLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	p, err := s.svc.ToggleReaction(ctx, u, id, r.PostFormValue("e"))
	var fe forum.FormError
	if errors.As(err, &fe) {
		http.Error(w, "bad reaction", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if isHTMX(r) {
		rx, err := s.svc.ReactionSummary(ctx, []int{id}, u.ID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		tips := 0
		if p.AuthorID == u.ID {
			tips = p.TipTotal // 自己的楼层：打赏总数显示在表态这一排
		}
		s.render(w, r, http.StatusOK, views.Reactions(id, rx[id], true, tips))
		return
	}
	redirect(w, r, views.FloorURL(p.ThreadID, p.Floor))
}

// bookmark 收藏或取消收藏一个主题（on=1 收藏，on=0 取消）。开了 JS 时只换掉按钮，
// 没开 JS 时回到原来那一页。
func (s *Server) bookmark(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	if !s.allowMe(s.reactLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	ctx := r.Context()
	on := r.PostFormValue("on") == "1"
	n, err := s.svc.SetBookmark(ctx, currentUser(ctx), id, on)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	page := min(max(atoi(r.PostFormValue("page"), 1), 1), 1000)
	if isHTMX(r) {
		t, err := s.svc.ThreadFor(ctx, id, currentUser(ctx))
		if err != nil {
			s.handleErr(w, r, err)
			return
		}
		t.BookmarkCount = n
		m, err := s.markOf(ctx, currentUser(ctx).ID, id)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.render(w, r, http.StatusOK, views.BookmarkButton(t, m, true, page))
		return
	}
	redirect(w, r, views.ThreadPageURL(id, page))
}

// ---- 发帖 ----

func (s *Server) newThreadForm(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.CheckWrite(currentUser(r.Context())); errors.Is(err, forum.ErrUnverified) {
		http.Redirect(w, r, "/verify", http.StatusSeeOther)
		return
	} else if err != nil {
		s.handleErr(w, r, err)
		return
	}
	d := views.NewThreadData{WagerCloses: s.svc.WagerCloseDefault()}
	if err := s.boardsToPost(r.Context(), &d); err != nil {
		s.serverError(w, r, err)
		return
	}
	slug := r.URL.Query().Get("board")
	for _, b := range d.Boards {
		if b.Slug != slug {
			continue
		}
		if no := d.Denied[b.ID]; no != nil && !no.Resting {
			// 从不能发主题的版块点过来：说一声为什么，换别的版块还能发。
			d.Errors = map[string]string{"board": views.DeniedIn(r.Context(), b, no)}
		} else {
			d.BoardID = b.ID
			d.Tag = atoi(r.URL.Query().Get("tag"), 0) // 从只看一个标签的列表点过来：先选上它
		}
	}
	// 从首页的今日话题点进来：标题先填上话题，发出去算今天的话题帖。
	if t, ok := s.topicForForm(r.Context(), r.URL.Query().Get("topic")); ok {
		d.Topic, d.Title = &t, t.Text
	}
	p := s.page(r, i18n.T(r.Context(), "new.heading"))
	if !captchaExempt(p.User) {
		s.withCaptcha(w, r, &p, forum.CaptchaThread)
	}
	s.render(w, s.withDraft(r, views.DraftNew(), false), http.StatusOK, views.NewThreadPage(p, d))
}

// boardsToPost 给发帖页装上版块：看得到的都列出来，不能发主题的选不了。
func (s *Server) boardsToPost(ctx context.Context, d *views.NewThreadData) error {
	me := currentUser(ctx)
	var err error
	if d.Boards, err = s.svc.ViewableBoards(ctx, me); err != nil {
		return err
	}
	if d.Sections, err = s.svc.SectionsOf(ctx, d.Boards); err != nil {
		return err
	}
	site, err := s.svc.HoursSettings(ctx)
	if err != nil {
		return err
	}
	d.Denied, d.Rests = map[int]*forum.BoardDenied{}, map[int]time.Time{}
	for _, b := range d.Boards {
		if no := s.svc.ThreadDenied(me, b, site); no != nil {
			d.Denied[b.ID] = no
		} else if at, _ := s.svc.RestingAt(me, b, site); !at.IsZero() {
			d.Rests[b.ID] = at
		}
	}
	return nil
}

func (s *Server) createThread(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d := views.NewThreadData{
		BoardID: atoi(r.PostFormValue("board"), 0),
		Title:   r.PostFormValue("title"),
		Body:    r.PostFormValue("body"),

		PollQuestion: r.PostFormValue("poll_question"),
		PollOptions:  r.PostFormValue("poll_options"),
		PollMax:      atoi(r.PostFormValue("poll_max"), 1),
		PollDays:     atoi(r.PostFormValue("poll_days"), 0),
		PollShow:     r.PostFormValue("poll_show") == "1",

		WagerQuestion: r.PostFormValue("wager_question"),
		WagerOptions:  r.PostFormValue("wager_options"),
		WagerCloses:   r.PostFormValue("wager_closes"),

		Help:   r.PostFormValue("help") == "1",
		Bounty: r.PostFormValue("bounty"),
		NoPics: r.PostFormValue("no_pics") == "1",
	}
	d.Tag = forum.ParseTagValue(d.BoardID, r.PostFormValue("tag"))
	if t, ok := s.topicForForm(ctx, r.PostFormValue("topic")); ok {
		d.Topic = &t
	}
	// 填了选项或者问题就是投票帖（"加个投票"折起来时填过的内容也算）。
	var poll *forum.PollInput
	if strings.TrimSpace(d.PollOptions) != "" || strings.TrimSpace(d.PollQuestion) != "" {
		d.PollOpen = true
		poll = &forum.PollInput{
			Question: d.PollQuestion, Options: forum.PollLines(d.PollOptions),
			MaxChoices: d.PollMax, Days: d.PollDays, ShowResults: d.PollShow,
		}
	}
	// 竞猜也一样：填了选项或者问题就是竞猜帖（封盘时间有默认值，不算）。
	var wager *forum.WagerInput
	if strings.TrimSpace(d.WagerOptions) != "" || strings.TrimSpace(d.WagerQuestion) != "" {
		d.WagerOpen = true
		wager = &forum.WagerInput{Question: d.WagerQuestion, Options: forum.PollLines(d.WagerOptions), Closes: d.WagerCloses}
	}
	if d.WagerCloses == "" {
		d.WagerCloses = s.svc.WagerCloseDefault()
	}
	status := http.StatusUnprocessableEntity
	help, err := s.helpInput(r, d.BoardID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var t *ent.Thread
	me := currentUser(ctx)
	if !s.allowMe(s.postLimit, r) {
		err, status = forum.FormError{"body": "err.rate_limited"}, http.StatusTooManyRequests
	} else if msg, code := s.checkThreadCaptcha(r, me); msg != "" {
		err, status = forum.FormError{"captcha": msg}, code
	} else {
		in := forum.ThreadInput{BoardID: d.BoardID, Title: d.Title, Body: d.Body, Poll: poll, Wager: wager, Help: help, Tag: d.Tag, NoPics: d.NoPics}
		if d.Topic != nil {
			in.TopicDay = d.Topic.Day
		}
		t, err = s.svc.CreateThreadIn(ctx, me, in)
	}
	var denied *forum.BoardDenied
	if errors.As(err, &denied) {
		err, status = forum.FormError{"board": views.DeniedText(ctx, denied)}, http.StatusForbidden
	}
	var fe forum.FormError
	if errors.As(err, &fe) {
		d.Errors = fe
		if err = s.boardsToPost(ctx, &d); err != nil {
			s.serverError(w, r, err)
			return
		}
		if denied != nil && denied.Resting {
			delete(d.Errors, "board") // 页面上面那句"现在是休息时间"已经说了
		} else if denied != nil {
			for _, b := range d.Boards {
				if b.ID == d.BoardID {
					d.Errors["board"] = views.DeniedIn(ctx, b, denied)
				}
			}
		}
		p := s.page(r, i18n.T(ctx, "new.heading"))
		if !captchaExempt(me) {
			s.withCaptcha(w, r, &p, forum.CaptchaThread)
		}
		s.render(w, s.withDraft(r, views.DraftNew(), true), status, views.NewThreadPage(p, d))
		return
	}
	if errors.Is(err, forum.ErrHeld) {
		// 压下来等审核了：草稿照样清掉，去"我的待审核"看它。
		s.draftDone(w, r, views.DraftNew())
		redirect(w, r, "/pending?sent=1")
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if t.Help != 0 {
		s.helped.forget()
	}
	if t.TopicDay != "" {
		s.forgetToday()
	}
	s.draftDone(w, r, views.DraftNew())
	redirect(w, r, "/t/"+strconv.Itoa(t.ID))
}

// ---- 用户 ----

func (s *Server) userPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if oldName(w, r, u, "") {
		return
	}
	if q := r.URL.Query(); q.Get("tab") == "pics" && q.Get("part") == "1" {
		s.userWallPart(w, r, u)
		return
	}
	d, err := s.userData(r, u)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	p := s.page(r, u.Username)
	p.Canonical = "/u/" + url.PathEscape(u.Username)
	if q := (url.Values{}); d.Tab != "" || d.Page > 1 {
		if d.Tab != "" {
			q.Set("tab", d.Tab)
		}
		if d.Page > 1 {
			q.Set("page", strconv.Itoa(d.Page))
		}
		p.Canonical += "?" + q.Encode()
	}
	if d.Tab == "bookmarks" || d.Tab == "drafts" {
		p.NoIndex = true // 收藏、草稿只有本人看得到
	}
	rows := d.Threads
	for _, b := range d.Bookmarks {
		if b.Edges.Thread != nil {
			rows = append(rows, b.Edges.Thread)
		}
	}
	for _, b := range d.Reminders {
		if b.Edges.Thread != nil {
			rows = append(rows, b.Edges.Thread)
		}
	}
	s.render(w, s.withReads(r, rows...), http.StatusOK, views.UserPage(p, d))
}

// userData 准备个人主页要显示的东西（改头衔出错时也用它重新显示）。
func (s *Server) userData(r *http.Request, u *ent.User) (views.UserData, error) {
	ctx := r.Context()
	d := views.UserData{Profile: u, Page: min(max(atoi(r.URL.Query().Get("page"), 1), 1), 1000), TitleValue: u.Title}
	me := currentUser(ctx)
	self := me != nil && me.ID == u.ID
	viewer := 0
	if me != nil {
		viewer = me.ID
	}
	d.CanSame = s.svc.CanAskAbout(ctx, me, u)
	if tags, err := s.svc.SameTags(ctx, []int{u.ID}); err != nil {
		return d, err
	} else if !forum.IsDeleted(u) {
		d.Same = tags[u.ID]
	}
	tab := r.URL.Query().Get("tab")
	if (tab == "bookmarks" || tab == "drafts") && !self {
		tab = "" // 收藏、草稿只有本人看得到，别人打开这个地址看到的是主题标签
	}
	var err error
	if d.Following, d.Followers, err = s.svc.FollowCounts(ctx, u.ID); err != nil {
		return d, err
	}
	if me != nil && !self {
		if d.Followed, err = s.svc.IsFollowing(ctx, me.ID, u.ID); err != nil {
			return d, err
		}
		if d.Blocking, err = s.svc.IsBlocking(ctx, me.ID, u.ID); err != nil {
			return d, err
		}
		d.CanBlock = d.Blocking || !forum.CanModerate(u)
	}
	d.Apps = s.userCards(ctx, u.ID)
	pics, err := s.userPics(ctx, u, self)
	if err != nil {
		return d, err
	}
	if d.PicCount = len(pics); tab == "pics" && d.PicCount == 0 {
		tab = "" // 没有图，或者他不给别人看
	}
	switch tab {
	case "pics":
		d.Tab, d.Page = "pics", 1
		if d.Wall, err = s.userWall(r, u, pics); err != nil {
			return d, err
		}
		d.Wall.Own, d.Wall.Hidden = self, u.PicsHidden
	case "following", "followers":
		d.Tab = tab
		if d.People, d.HasMore, err = s.svc.FollowList(ctx, u.ID, tab == "followers", d.Page); err != nil {
			return d, err
		}
	case "bookmarks":
		d.Tab = "bookmarks"
		if d.Bookmarks, d.HasMore, err = s.svc.UserBookmarks(ctx, u.ID, d.Page); err != nil {
			return d, err
		}
		if d.Now = s.svc.LocalNow(); d.Page == 1 {
			if d.Reminders, err = s.svc.UserReminders(ctx, u.ID); err != nil {
				return d, err
			}
		}
	case "drafts":
		d.Tab, d.Page = "drafts", 1
		if d.Drafts, err = s.svc.Drafts(ctx, me); err != nil {
			return d, err
		}
	case "replies":
		d.Tab = "replies"
		if d.Replies, d.HasMore, err = s.svc.UserReplies(ctx, u.ID, d.Page, viewer); err != nil {
			return d, err
		}
	case "levels":
		// 等级表只有一页，不用查帖子。
		d.Tab, d.Page = "levels", 1
	case "badges":
		d.Tab, d.Page = "badges", 1
		if d.SiteBadges, err = s.svc.SiteBadges(ctx); err != nil {
			return d, err
		}
		if d.Holders, err = s.svc.BadgeHolders(ctx); err != nil {
			return d, err
		}
		if d.Progress, err = s.svc.BadgeProgress(ctx, u.ID, viewer); err != nil {
			return d, err
		}
	default:
		if d.Threads, d.HasMore, err = s.svc.ListThreads(ctx, forum.ListOptions{AuthorID: u.ID, Sort: forum.SortNew, Page: d.Page, HideAnon: !self, Viewer: viewer}); err != nil {
			return d, err
		}
	}
	if d.Stats, err = s.svc.UserStatsOf(ctx, u.ID, viewer); err != nil {
		return d, err
	}
	if d.Badges, err = s.svc.UserBadges(ctx, u.ID); err != nil {
		return d, err
	}
	if d.ModOf, err = s.svc.ModBoardsOf(ctx, u); err != nil {
		return d, err
	}
	// 只有版主能看的版块，别人连名字都看不到。
	d.ModOf = slices.DeleteFunc(d.ModOf, func(b *ent.Board) bool { return !s.svc.CanView(me, b) })
	d.Checkin = s.svc.CheckinStateOf(u)
	if d.Former, err = s.svc.FormerName(ctx, u); err != nil {
		return d, err
	}
	if self {
		d.IsSelf = true
		if d.BookmarkCount, err = s.svc.BookmarkCountOf(ctx, u.ID); err != nil {
			return d, err
		}
		if d.DraftCount, err = s.svc.DraftCount(ctx, u.ID); err != nil {
			return d, err
		}
		d.CanCheckin = s.svc.CanCheckin(me)
		if d.GiftFrames, err = s.svc.GiftFrames(ctx, me); err != nil {
			return d, err
		}
		d.TitleForm = me.Role == user.RoleAdmin || s.svc.CanSetOwnTitle(me)
	} else if forum.CanModerate(me) {
		d.CanRoles = me.Role == user.RoleAdmin
		if d.CanRoles {
			tf, err := s.svc.TwoFactor(ctx, u.ID)
			if err != nil {
				return d, err
			}
			d.TwoFactor = tf != nil
			if d.OldNames, err = s.svc.OldNames(ctx, u.ID); err != nil {
				return d, err
			}
			if d.Why, err = s.svc.Removable(ctx, me, u); err != nil {
				return d, err
			}
		}
		d.CanBan = forum.CanRestrict(me, u)
		d.ShowBan = true
		d.Unverified = s.svc.NeedsVerify(u)
		if d.Ban = s.svc.Restriction(u); d.Ban != nil && d.Ban.By != nil {
			by, err := s.svc.UsersByID(ctx, []int{*d.Ban.By})
			if err != nil {
				return d, err
			}
			d.BanBy = by[*d.Ban.By]
		}
		if forum.CanSeePast(me, u) {
			if d.Past, err = s.svc.PastOf(ctx, me, u); err != nil {
				return d, err
			}
			if d.Mates, err = s.svc.MatesOf(ctx, me, u); err != nil {
				return d, err
			}
		}
	}
	return d, nil
}

// ---- 登录注册 ----

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.URL.Query().Get("next"))
	if currentUser(r.Context()) != nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	d := views.AuthData{Next: next, Passkey: s.webAuthn(r) != nil, OAuth: s.oauthButtons(next), MailLink: s.mailer() != nil}
	// 第三方登录失败跳回来时带着错误代码。
	if key := oauthErrs[r.URL.Query().Get("e")]; key != "" {
		d.Errors = map[string]string{"form": key}
	}
	d.Moved = r.URL.Query().Get("moved") == "1"
	d.ForBoard = r.URL.Query().Get("why") == "board"
	d.ForFile = r.URL.Query().Get("why") == "file"
	p := s.authPage(r, i18n.T(r.Context(), "auth.login_heading"))
	s.withCaptcha(w, r, &p, forum.CaptchaLogin)
	s.render(w, r, http.StatusOK, views.LoginPage(p, d))
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d := views.AuthData{Login: r.PostFormValue("login"), Next: safeNext(r.PostFormValue("next")), Passkey: s.webAuthn(r) != nil, MailLink: s.mailer() != nil}
	d.OAuth = s.oauthButtons(d.Next)
	fail := func(status int, errs map[string]string) {
		d.Errors = errs
		p := s.authPage(r, i18n.T(ctx, "auth.login_heading"))
		s.withCaptcha(w, r, &p, forum.CaptchaLogin)
		s.render(w, r, status, views.LoginPage(p, d))
	}
	if !s.allow(s.authLimit, r) {
		fail(http.StatusTooManyRequests, map[string]string{"form": "err.rate_limited"})
		return
	}
	// 先过人机验证再看密码：机器拿不到"密码对不对"的回答。
	if msg, status := s.checkCaptcha(r, forum.CaptchaLogin); msg != "" {
		fail(status, map[string]string{"captcha": msg})
		return
	}
	key := s.loginKey(r, d.Login)
	if !s.pwLimit.allow(key) {
		msg := "err.login_slow"
		if s.mailer() != nil {
			msg = "err.login_slow_mail"
		}
		fail(http.StatusTooManyRequests, map[string]string{"form": msg})
		return
	}
	u, err := s.svc.Authenticate(ctx, d.Login, r.PostFormValue("password"))
	if err == nil || errors.As(err, &d.Banned) {
		s.pwLimit.forget(key) // 密码对了，前面输错的不算了
	}
	var fe forum.FormError
	if errors.As(err, &fe) {
		fail(http.StatusUnprocessableEntity, fe)
		return
	}
	if errors.As(err, &d.Banned) {
		fail(http.StatusForbidden, nil)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	to, err := s.signIn(w, r, u, d.Next, "")
	if err != nil {
		s.startErr(w, r, err)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (s *Server) registerForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	next := safeNext(r.URL.Query().Get("next"))
	if currentUser(ctx) != nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	first, err := s.svc.IsFirstUser(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	mode, err := s.svc.RegisterMode(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.AuthData{Next: next, FirstUser: first, Mode: mode, Invite: pendingInvite(w, r)}
	d.OAuth = s.registerButtons(mode, first, next)
	p := s.authPage(r, i18n.T(ctx, "auth.register_heading"))
	if first || mode != forum.RegisterClosed {
		s.withCaptcha(w, r, &p, forum.CaptchaRegister)
	}
	s.render(w, r, http.StatusOK, views.RegisterPage(p, d))
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d := views.AuthData{
		Username: r.PostFormValue("username"),
		Email:    r.PostFormValue("email"),
		Next:     safeNext(r.PostFormValue("next")),
		Invite:   postedInvite(r),
	}
	fail := func(status int, errs map[string]string) {
		d.Errors = errs
		d.FirstUser, _ = s.svc.IsFirstUser(ctx)
		d.Mode, _ = s.svc.RegisterMode(ctx)
		d.OAuth = s.registerButtons(d.Mode, d.FirstUser, d.Next)
		p := s.authPage(r, i18n.T(ctx, "auth.register_heading"))
		if d.FirstUser || d.Mode != forum.RegisterClosed {
			s.withCaptcha(w, r, &p, forum.CaptchaRegister)
		}
		s.render(w, r, status, views.RegisterPage(p, d))
	}
	if !s.allow(s.authLimit, r) {
		fail(http.StatusTooManyRequests, map[string]string{"form": "err.rate_limited"})
		return
	}
	// 先过人机验证再检查用户名、邮箱：机器试不出哪些名字被注册了。
	if msg, status := s.checkCaptcha(r, forum.CaptchaRegister); msg != "" {
		fail(status, map[string]string{"captcha": msg})
		return
	}
	if s.regsFull(r) {
		fail(http.StatusTooManyRequests, map[string]string{"form": "err.reg_ip"})
		return
	}
	u, err := s.svc.Register(ctx, d.Username, d.Email, r.PostFormValue("password"), d.Invite)
	var fe forum.FormError
	if errors.As(err, &fe) {
		status := http.StatusUnprocessableEntity
		if fe["form"] == "err.register_closed" {
			status = http.StatusForbidden
		}
		fail(status, fe)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.regDone(r)
	forgetInvite(w, r)
	if err := s.startSession(w, r, u); err != nil {
		s.startErr(w, r, err)
		return
	}
	// 要验证邮箱时发验证邮件。发信失败不影响注册：页头的提示里能重发。
	if err := s.sendVerifyMail(r, u); err != nil {
		s.log.Error("生成验证邮件失败", "user", u.Username, "err", err)
	}
	s.greet(r, u.ID)
	http.Redirect(w, r, d.Next, http.StatusSeeOther)
}

// startErr 是 signIn、startSession 没登录成时的回应：登录的这会儿里刚好改了密码、被封禁的，回登录页从头来。
func (s *Server) startErr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, forum.ErrLogin) {
		s.restartLogin(w, r, "/", "2fa")
		return
	}
	s.serverError(w, r, err)
}

// startSession 真的登录：建会话，写 Cookie。登录的第一步过了以后用 signIn，它会看要不要先填验证码。
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u *ent.User) error {
	c := client(r.Context())
	token, exp, err := s.svc.SignIn(r.Context(), u, c.ip, r.UserAgent())
	if err != nil {
		return err
	}
	s.proveSession(token)
	// 这个浏览器上原来的登录（换了个账号，或者已经登录着又登录一次）：Cookie 马上被换掉，
	// 不退掉的话它会在"登录设备"里一直挂到过期。
	if old, err := r.Cookie(sessionCookie); err == nil {
		if err := s.svc.DeleteSession(r.Context(), old.Value); err != nil {
			s.log.Error("退出这个浏览器原来的登录失败", "err", err)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  exp,
		MaxAge:   int(forum.SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   c.https,
		SameSite: http.SameSiteLaxMode,
	})
	s.rememberBrowser(w, r, u)
	s.step(w, r, u.ID)
	return nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.svc.DeleteSession(r.Context(), c.Value); err != nil {
			s.log.Error("退出登录失败", "err", err)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// setLang 切换界面语言，记在 Cookie 里。
func (s *Server) setLang(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !i18n.Valid(code) {
		s.notFound(w, r)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "lang", Value: code, Path: "/", MaxAge: 365 * 24 * 3600,
		Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
}

// setSkin 换风格。不同风格的页面结构不一样，所以换风格总是刷新整页。
func (s *Server) setSkin(w http.ResponseWriter, r *http.Request) {
	s.setPref(w, r, "skin", r.PathValue("name"), func(name string) bool {
		return theme.ValidSkin(name) || theme.FindPack(s.packs(r).Items, name) != nil
	})
}

// setTheme 换配色。页面上的 JS 会直接改 Cookie 不刷新页面，这个地址给没开 JS 的访客用。
func (s *Server) setTheme(w http.ResponseWriter, r *http.Request) {
	s.setPref(w, r, "theme", r.PathValue("name"), func(name string) bool {
		return theme.Valid(name) || name == theme.Custom && s.look(r.Context()).Color != ""
	})
}

// setMode 换白天、黑夜模式。
func (s *Server) setMode(w http.ResponseWriter, r *http.Request) {
	s.setPref(w, r, "mode", r.PathValue("mode"), theme.ValidMode)
}

// setDensity 换列表密度（舒适、紧凑），和换配色一样，开了 JS 时不刷新页面。
func (s *Server) setDensity(w http.ResponseWriter, r *http.Request) {
	s.setPref(w, r, "density", r.PathValue("density"), theme.ValidDensity)
}

func (s *Server) setPref(w http.ResponseWriter, r *http.Request, name, value string, valid func(string) bool) {
	if !valid(value) {
		s.notFound(w, r)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: 365 * 24 * 3600,
		Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
}

// ---- 管理 ----

// configFile 是配置文件的绝对路径，给管理员看。
func (s *Server) configFile() string {
	if abs, err := filepath.Abs(s.cfg.File); err == nil {
		return abs
	}
	return s.cfg.File
}

func (s *Server) createBoard(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	form := readBoardForm(r)
	_, err := s.svc.CreateBoardIn(forum.By(r.Context(), currentUser(r.Context())), boardInput(form))
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderBoardNew(w, r, http.StatusUnprocessableEntity, form, fe)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/boards", http.StatusSeeOther)
}

// boardEdit 是修改版块的页面。
func (s *Server) boardEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	b, err := s.svc.Board(r.Context(), id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.renderBoardEdit(w, r, http.StatusOK, views.BoardEditData{Board: b, Form: boardFormOf(b)})
}

func boardFormOf(b *ent.Board) views.BoardForm {
	mode, week := forum.BoardHours(b)
	if mode != forum.HoursOwn {
		week = forum.DefaultWeek()
	}
	return views.BoardForm{
		Slug: b.Slug, Name: b.Name, Description: b.Description, Color: b.Color, Icon: b.Icon, Position: b.Position, Section: b.SectionID, Anonymous: b.Anonymous, Help: b.Help, ReplyToView: b.ReplyToView, Trade: b.Trade,
		View: string(b.ViewAccess), Thread: string(b.ThreadAccess), Reply: string(b.ReplyAccess),
		MinLevel: b.MinLevel, MinDays: b.MinDays,
		Hours: mode, Week: forum.WeekText(week),
	}
}

// readBoardForm 读新建、修改版块的表单（地址只有新建时有）。门槛里填的不是数字时当作 -1，保存时会报错。
func readBoardForm(r *http.Request) views.BoardForm {
	num := func(name string) int {
		v := strings.TrimSpace(r.PostFormValue(name))
		if v == "" {
			return 0
		}
		return atoi(v, -1)
	}
	// 没选"单独设"时那七天不用管（页面脚本这时也不提交它们），出错重新显示时填默认的。
	hours, week := r.PostFormValue("hours"), forum.WeekText(forum.DefaultWeek())
	if hours == forum.HoursOwn {
		week = readWeek(r)
	}
	return views.BoardForm{
		Slug:        r.PostFormValue("slug"),
		Name:        r.PostFormValue("name"),
		Description: r.PostFormValue("description"),
		Color:       r.PostFormValue("color"),
		Icon:        r.PostFormValue("icon"),
		Position:    atoi(r.PostFormValue("position"), 0),
		Section:     atoi(r.PostFormValue("section"), 0),
		Anonymous:   r.PostFormValue("anonymous") == "1",
		Help:        r.PostFormValue("help") == "1",
		ReplyToView: r.PostFormValue("reply_to_view") == "1",
		Trade:       r.PostFormValue("trade") == "1",
		View:        r.PostFormValue("view_access"),
		Thread:      r.PostFormValue("thread_access"),
		Reply:       r.PostFormValue("reply_access"),
		MinLevel:    num("min_level"),
		MinDays:     num("min_days"),
		Hours:       hours,
		Week:        week,
	}
}

func boardInput(f views.BoardForm) forum.BoardInput {
	return forum.BoardInput{
		Slug: f.Slug, Name: f.Name, Description: f.Description, Color: f.Color, Icon: f.Icon, Position: f.Position, Section: f.Section, Anonymous: f.Anonymous, Help: f.Help, ReplyToView: f.ReplyToView, Trade: f.Trade,
		View: board.ViewAccess(f.View), Thread: board.ThreadAccess(f.Thread), Reply: board.ReplyAccess(f.Reply),
		MinLevel: f.MinLevel, MinDays: f.MinDays,
		Hours: f.Hours, Week: f.Week,
	}
}

// renderBoardEdit 显示修改版块页，d 里填好版块、表单和出错信息，版主名单在这里查。
func (s *Server) renderBoardEdit(w http.ResponseWriter, r *http.Request, status int, d views.BoardEditData) {
	var err error
	if d.Mods, err = s.svc.BoardMods(r.Context(), d.Board.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Guests, err = s.svc.BoardGuests(r.Context(), d.Board.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Sections, err = s.svc.Sections(r.Context()); err != nil {
		s.serverError(w, r, err)
		return
	}
	if err = s.fillTags(r.Context(), &d); err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Palette = forum.Palette
	s.render(w, r, status, views.BoardEditPage(s.page(r, i18n.T(r.Context(), "admin.board_edit", d.Board.Name)), d))
}

// boardMods 添加（op=add）或撤掉（op=remove）一个版块版主，按用户名。成功了回到修改版块页的版主名单。
func (s *Server) boardMods(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	b, err := s.svc.Board(ctx, id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	op := r.PostFormValue("op")
	if op != "add" && op != "remove" {
		http.Error(w, "unknown op", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("username"))
	fail := func(status int, key string) {
		d := views.BoardEditData{Board: b, Form: boardFormOf(b), ModErr: key}
		if op == "add" {
			d.ModName = name
		}
		s.renderBoardEdit(w, r, status, d)
	}
	target, err := s.svc.UserByName(ctx, name)
	if errors.Is(err, forum.ErrNotFound) {
		fail(http.StatusUnprocessableEntity, "boardmod.err_nouser")
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	_, err = s.svc.SetBoardMod(ctx, currentUser(ctx), b.ID, target, op == "add")
	switch {
	case errors.Is(err, forum.ErrBoardModStaff):
		fail(http.StatusUnprocessableEntity, "boardmod.err_staff")
		return
	case errors.Is(err, forum.ErrBoardModLimit):
		fail(http.StatusUnprocessableEntity, "boardmod.err_limit")
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/admin/boards/"+strconv.Itoa(b.ID)+"#mods")
}

// boardUpdate 保存版块的修改，回到后台的版块列表。
func (s *Server) boardUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	b, err := s.svc.Board(ctx, id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	f := readBoardForm(r)
	f.Slug = b.Slug
	_, err = s.svc.UpdateBoard(forum.By(ctx, currentUser(ctx)), b.ID, boardInput(f))
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderBoardEdit(w, r, http.StatusUnprocessableEntity, views.BoardEditData{Board: b, Form: f, Errors: fe})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetShared() // 权限可能改了
	http.Redirect(w, r, "/admin/boards", http.StatusSeeOther)
}

// ---- 在线升级 ----

func (s *Server) updateData() views.UpdateData {
	return views.UpdateData{
		Status:       s.upd.Status(),
		DB:           s.svc.Dialect(),
		Commit:       version.Commit,
		Built:        version.Date,
		Locked:       s.lockedText(config.KeyUpdate),
		BackupLocked: s.lockedText(config.KeyUpdateBackup),
	}
}

// updatePanel 是后台的"升级"页。升级进行中时页面每秒用 HTMX 请求一次，只换里面那一块。
func (s *Server) updatePanel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	d := s.updateData()
	if !isHTMX(r) {
		d.Clicked = update.Canon(r.URL.Query().Get("clicked"))
		d.ModeOK = r.URL.Query().Get("saved") == "1"
		s.render(w, r, http.StatusOK, views.UpdatePage(s.page(r, i18n.T(r.Context(), "admin.update_page")), d))
		return
	}
	w.Header().Set("Vary", "HX-Request")
	if !d.Progress.Running() {
		// 升完了（或者没升成）：整页重开。只换这一块的话，刚升级完是新版的内容配着旧版的样式，看着是散的
		w.Header().Set("HX-Refresh", "true")
		return
	}
	s.render(w, r, http.StatusOK, views.UpdatePanel(d))
}

func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	// 检查失败的原因会显示在区块里，这里只记日志。
	if err := s.upd.Check(ctx); err != nil && !errors.Is(err, update.ErrDisabled) {
		s.log.Warn("检查更新失败", "err", err)
	}
	s.updateDone(w, r, "")
}

// applyCheck 是点了升级以后，先查有没有更新的最多等多久。连不上更新源的，等完就照已经查到的装。
const applyCheck = 15 * time.Second

func (s *Server) updateApply(w http.ResponseWriter, r *http.Request) {
	clicked := update.Canon(r.PostFormValue("version"))
	// 等的时候关掉了这一页也接着做：他已经点了升级。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), applyCheck)
	defer cancel()
	// 不能升级的原因（没有新版本、正在升级、部署方式不支持、查到的和点的不一样）区块里都会显示，这里不另外报错。
	if err := s.upd.Upgrade(ctx, clicked); err == nil {
		clicked = ""
		s.log.Info("管理员开始在线升级", "user", currentUser(r.Context()).Username)
		s.noted(r, "update", did("update.apply", s.upd.Status().Progress.Target))
	}
	s.updateDone(w, r, clicked)
}

// updateDone 对 HTMX 请求返回新的区块，对普通表单提交跳回"升级"页。clicked 是点了升级、没有开始装的版本。
func (s *Server) updateDone(w http.ResponseWriter, r *http.Request, clicked string) {
	if isHTMX(r) {
		d := s.updateData()
		d.Clicked = clicked
		s.render(w, r, http.StatusOK, views.UpdatePanel(d))
		return
	}
	to := "/admin/update"
	if clicked != "" {
		to += "?clicked=" + url.QueryEscape(clicked)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ---- 备份和迁移 ----

func (s *Server) backupData(r *http.Request) views.BackupData {
	site, ok := s.siteURL(r)
	return views.BackupData{Status: s.bak.Status(), SiteURL: site, MigrateOK: ok, Move: s.sync.status(r.Context()), Conf: s.backupConf(r), Run: runWay(s.cfg, thisExe(), update.InContainer())}
}

// siteURL 是这个站对外的地址：设置了 SUNKENSTAR_BASE_URL 就用它，否则按当前请求推断。
// ok 表示能用令牌迁移：令牌只走 HTTPS，本机地址除外（测试用）。
func (s *Server) siteURL(r *http.Request) (site string, ok bool) {
	site = s.baseURL()
	if site == "" {
		scheme := "http"
		if client(r.Context()).https {
			scheme = "https"
		}
		site = scheme + "://" + r.Host
	}
	u, err := url.Parse(site)
	if err != nil || u.Host == "" {
		return site, false
	}
	if u.Scheme == "https" {
		return site, true
	}
	h := u.Hostname()
	ip, err := netip.ParseAddr(h)
	return site, h == "localhost" || (err == nil && ip.IsLoopback())
}

// backupPanel 是后台的"备份和迁移"页。正在备份时页面每秒用 HTMX 请求一次，只换里面那一块。
func (s *Server) backupPanel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	d := s.backupData(r)
	if !isHTMX(r) {
		// 确认完身份、可以下载了的那一份
		if name := r.URL.Query().Get("ready"); name != "" {
			if _, err := s.bak.Path(name); err == nil {
				d.Ready = name
			}
		}
		// 选了要退回到哪一份：把命令写给他
		if name := r.URL.Query().Get("restore"); backup.CanRestore(name) {
			if _, err := s.bak.Path(name); err == nil {
				d.Restore = name
			}
		}
		s.backupPage(w, r, d)
		return
	}
	d.Live = true
	s.render(w, r, http.StatusOK, views.BackupPanel(d))
}

func (s *Server) backupRun(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	uploads := r.PostFormValue("uploads") == "1"
	if err := s.bak.Start(uploads); err == nil {
		s.log.Info("管理员开始备份", "user", currentUser(r.Context()).Username, "uploads", uploads)
		s.noted(r, "backup", did("backup.run", ""))
	}
	s.backupDone(w, r, s.backupData(r))
}

// backupSync 把还没传上去的备份传到对象存储（"立即上传"按钮）。
func (s *Server) backupSync(w http.ResponseWriter, r *http.Request) {
	if err := s.bak.StartSync(); err == nil {
		s.log.Info("管理员开始上传备份到对象存储", "user", currentUser(r.Context()).Username)
	}
	s.backupDone(w, r, s.backupData(r))
}

func (s *Server) backupDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.bak.Delete(name); err != nil {
		s.log.Warn("删除备份失败", "file", name, "err", err)
	} else {
		s.log.Info("管理员删除了备份", "user", currentUser(r.Context()).Username, "file", name)
		s.noted(r, "backup", undid("backup.delete", name))
	}
	s.backupDone(w, r, s.backupData(r))
}

// backupToken 生成迁移令牌。令牌只在这一次的响应里出现，服务器只存它的哈希。
func (s *Server) backupToken(w http.ResponseWriter, r *http.Request) {
	d := s.backupData(r)
	if d.MigrateOK {
		d.Token, d.TokenExpires = s.bak.NewToken()
		s.log.Info("管理员生成了迁移令牌", "user", currentUser(r.Context()).Username, "expires", d.TokenExpires)
		s.noted(r, "backup", did("backup.token", ""))
	}
	s.backupDone(w, r, d)
}

func (s *Server) backupTokenCancel(w http.ResponseWriter, r *http.Request) {
	s.bak.CancelToken()
	s.log.Info("管理员作废了迁移令牌", "user", currentUser(r.Context()).Username)
	s.noted(r, "backup", undid("backup.token_off", ""))
	s.backupDone(w, r, s.backupData(r))
}

// backupDone 对 HTMX 请求返回新的区块；普通表单提交时整页显示（迁移令牌只能在这一次显示，不能跳转）。
func (s *Server) backupDone(w http.ResponseWriter, r *http.Request, d views.BackupData) {
	w.Header().Set("Cache-Control", "no-store")
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, views.BackupPanel(d))
		return
	}
	if d.Token == "" {
		http.Redirect(w, r, "/admin/backup", http.StatusSeeOther)
		return
	}
	s.backupPage(w, r, d)
}

func (s *Server) backupPage(w http.ResponseWriter, r *http.Request, d views.BackupData) {
	s.render(w, r, http.StatusOK, views.BackupPage(s.page(r, i18n.T(r.Context(), "admin.backup_page")), d))
}

// backupDownload 下载备份文件。文件可能很大，去掉整个响应的写超时。
func (s *Server) backupDownload(w http.ResponseWriter, r *http.Request) {
	p, err := s.bak.Path(r.PathValue("name"))
	if err != nil {
		s.notFound(w, r)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		s.notFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": fi.Name()}))
	w.Header().Set("Cache-Control", "no-store")
	s.log.Info("管理员下载了备份", "user", currentUser(r.Context()).Username, "file", fi.Name())
	s.noted(r, "backup", did("backup.download", fi.Name()))
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

// migrateExport 把整个数据库导出给新服务器。要带上旧站后台生成的迁移令牌（Authorization: Bearer），
// 或者同步转移的同步密钥（新服务器先拉一份快照，再追变更；密钥不会因为导出一次就作废）。
// 先回响应头再做快照，反向代理不会因为等太久没有响应而断开。
func (s *Server) migrateExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		http.Error(w, "migration token required", http.StatusUnauthorized)
		return
	}
	finish, err := s.bak.BeginExport(token)
	doneMsg := "迁移导出完成，令牌已作废"
	if errors.Is(err, backup.ErrBadToken) && s.sync.check(token) {
		var end func()
		end, err = s.bak.BeginSyncExport()
		finish = func(bool) { end() }
		doneMsg = "同步转移的快照导出完成"
	}
	if errors.Is(err, backup.ErrBusy) {
		http.Error(w, "another export is running", http.StatusConflict)
		return
	}
	if err != nil {
		s.badMigrateKey(w, r, "迁移令牌不对或已过期", "invalid or expired migration token")
		return
	}
	done := false
	defer func() { finish(done) }()

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "application/zstd")
	w.Header().Set("Content-Disposition", `attachment; filename="sunkenstar-migrate.tar.zst"`)
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	s.log.Info("新服务器开始拉取数据", "ip", client(r.Context()).ip)
	m, err := s.bak.Dump(r.Context(), w)
	if err != nil {
		s.log.Error("迁移导出失败", "err", err)
		// 直接断开连接，新服务器那边会报错，而不是拿到一个看起来正常结束的半截文件。
		panic(http.ErrAbortHandler)
	}
	done = true
	s.log.Info(doneMsg, "tables", len(m.Tables), "rows", m.TotalRows())
}

// boardGuests 往"指定的人"的名单里加人，一次能加好几个。有没找到的、不用加的名字就留在这一页说清楚。
func (s *Server) boardGuests(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	b, err := s.svc.Board(ctx, id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	names := r.PostFormValue("guests")
	d := views.BoardEditData{Board: b, Form: boardFormOf(b)}
	res, err := s.svc.AddBoardGuests(ctx, currentUser(ctx), b.ID, names)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		d.GuestText, d.GuestMsgs = names, []string{i18n.T(ctx, fe["guests"])}
	case errors.Is(err, forum.ErrGuestLimit):
		d.GuestText, d.GuestMsgs = names, []string{i18n.T(ctx, "err.guest_full", forum.MaxBoardGuests)}
	case err != nil:
		s.handleErr(w, r, err)
		return
	default:
		if len(res.Missing) > 0 {
			d.GuestText = strings.Join(res.Missing, " ")
			d.GuestMsgs = append(d.GuestMsgs, i18n.T(ctx, "guest.missing", strings.Join(res.Missing, i18n.T(ctx, "guest.sep"))))
			if len(res.Added) > 0 {
				d.GuestMsgs = append(d.GuestMsgs, i18n.T(ctx, "guest.others"))
			}
		}
		if len(res.Staff) > 0 {
			d.GuestMsgs = append(d.GuestMsgs, i18n.T(ctx, "guest.staff", strings.Join(res.Staff, i18n.T(ctx, "guest.sep"))))
		}
		if len(d.GuestMsgs) == 0 {
			redirect(w, r, "/admin/boards/"+strconv.Itoa(b.ID)+"#guests")
			return
		}
	}
	s.renderBoardEdit(w, r, http.StatusUnprocessableEntity, d)
}

// boardGuestDrop 把一个人移出名单。
func (s *Server) boardGuestDrop(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	who := atoi(r.PathValue("user"), 0)
	if !ok || who <= 0 {
		s.notFound(w, r)
		return
	}
	if err := s.svc.DropBoardGuest(r.Context(), currentUser(r.Context()), id, who); err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/admin/boards/"+strconv.Itoa(id)+"#guests")
}
