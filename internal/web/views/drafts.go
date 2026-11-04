package views

import "strconv"

// 草稿的名字：发帖、回帖、编辑、私信的表单上写着（data-draft），app.js 按"登录的人 + 名字"把写了一半的内容
// 存在这台设备上；发帖成功时服务器把同样的名字放进 draft_done Cookie，脚本看到就删掉那份草稿。
// 名字只有小写字母、数字和连字符。

// DraftNew 是发新帖的草稿（每人一份，不分版块）。
func DraftNew() string { return "new" }

// DraftReply 是在某个主题里回帖的草稿。
func DraftReply(threadID int) string { return "reply-" + strconv.Itoa(threadID) }

// DraftEdit 是编辑某层楼的草稿。
func DraftEdit(postID int) string { return "edit-" + strconv.Itoa(postID) }

// DraftDM 是给某个人写私信的草稿。
func DraftDM(peerID int) string { return "dm-" + strconv.Itoa(peerID) }
