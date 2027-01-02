package db

import (
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/ent/anonalias"
	"sunkenstar/internal/ent/apitoken"
	"sunkenstar/internal/ent/app"
	"sunkenstar/internal/ent/appcard"
	"sunkenstar/internal/ent/appcoin"
	"sunkenstar/internal/ent/appgrant"
	"sunkenstar/internal/ent/apphide"
	"sunkenstar/internal/ent/appnote"
	"sunkenstar/internal/ent/appvip"
	"sunkenstar/internal/ent/attachment"
	"sunkenstar/internal/ent/block"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/bookmark"
	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/ent/checkin"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/conversation"
	"sunkenstar/internal/ent/daystat"
	"sunkenstar/internal/ent/diceroll"
	"sunkenstar/internal/ent/digest"
	"sunkenstar/internal/ent/draft"
	"sunkenstar/internal/ent/draw"
	"sunkenstar/internal/ent/drawwinner"
	"sunkenstar/internal/ent/emoji"
	"sunkenstar/internal/ent/emojipack"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/follow"
	"sunkenstar/internal/ent/footprint"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/hookjob"
	"sunkenstar/internal/ent/identity"
	"sunkenstar/internal/ent/invite"
	"sunkenstar/internal/ent/linkcard"
	"sunkenstar/internal/ent/mailnote"
	"sunkenstar/internal/ent/message"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/modnote"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/oldname"
	"sunkenstar/internal/ent/passkey"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/piccheck"
	"sunkenstar/internal/ent/poll"
	"sunkenstar/internal/ent/polloption"
	"sunkenstar/internal/ent/pollvote"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/postrevision"
	"sunkenstar/internal/ent/purgedfile"
	"sunkenstar/internal/ent/pushsub"
	"sunkenstar/internal/ent/reaction"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/salvage"
	"sunkenstar/internal/ent/samecheck"
	"sunkenstar/internal/ent/samepair"
	"sunkenstar/internal/ent/section"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/shopcode"
	"sunkenstar/internal/ent/shopitem"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/ent/sitebadge"
	"sunkenstar/internal/ent/sitenote"
	"sunkenstar/internal/ent/sitenoteto"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/threadread"
	"sunkenstar/internal/ent/threadview"
	"sunkenstar/internal/ent/threadwatch"
	"sunkenstar/internal/ent/tip"
	"sunkenstar/internal/ent/topupbatch"
	"sunkenstar/internal/ent/topupcode"
	"sunkenstar/internal/ent/twofactor"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/userbadge"
	"sunkenstar/internal/ent/userframe"
	"sunkenstar/internal/ent/usertoken"
	"sunkenstar/internal/ent/wager"
	"sunkenstar/internal/ent/wagerbet"
	"sunkenstar/internal/ent/wageroption"
)

// EntityTables 是 Ent 类型名到表名：变更日志里记的是类型名，照着它去找那一行。加了新的表要登记进来，
// 不然搬家时同步不过去（见 backup 包 sync.go），清图时也看不到刚写进去的图（见 forum 包 picclean.go）。
var EntityTables = map[string]string{
	ent.TypeAICheck:      aicheck.Table,
	ent.TypeAPIToken:     apitoken.Table,
	ent.TypeAnonAlias:    anonalias.Table,
	ent.TypeApp:          app.Table,
	ent.TypeAppCard:      appcard.Table,
	ent.TypeAppCoin:      appcoin.Table,
	ent.TypeAppGrant:     appgrant.Table,
	ent.TypeAppHide:      apphide.Table,
	ent.TypeAppNote:      appnote.Table,
	ent.TypeAppVIP:       appvip.Table,
	ent.TypeAttachment:   attachment.Table,
	ent.TypeBoard:        board.Table,
	ent.TypeBookmark:     bookmark.Table,
	ent.TypeChangeLog:    changelog.Table,
	ent.TypeCheckin:      checkin.Table,
	ent.TypeCoinLog:      coinlog.Table,
	ent.TypeComment:      comment.Table,
	ent.TypeConversation: conversation.Table,
	ent.TypeThreadWatch:  threadwatch.Table,
	ent.TypeFollow:       follow.Table,
	ent.TypeFootprint:    footprint.Table,
	ent.TypeHeldPost:     heldpost.Table,
	ent.TypeHookJob:      hookjob.Table,
	ent.TypeBlock:        block.Table,
	ent.TypeDayStat:      daystat.Table,
	ent.TypeDiceRoll:     diceroll.Table,
	ent.TypeDigest:       digest.Table,
	ent.TypeDraft:        draft.Table,
	ent.TypeDraw:         draw.Table,
	ent.TypeDrawWinner:   drawwinner.Table,
	ent.TypeEmoji:        emoji.Table,
	ent.TypeEmojiPack:    emojipack.Table,
	ent.TypeExpLog:       explog.Table,
	ent.TypeIdentity:     identity.Table,
	ent.TypeInvite:       invite.Table,
	ent.TypeLinkCard:     linkcard.Table,
	ent.TypeMailNote:     mailnote.Table,
	ent.TypeMessage:      message.Table,
	ent.TypeModLog:       modlog.Table,
	ent.TypeModNote:      modnote.Table,
	ent.TypeNotification: notification.Table,
	ent.TypeOldName:      oldname.Table,
	ent.TypePasskey:      passkey.Table,
	ent.TypePic:          pic.Table,
	ent.TypePicCheck:     piccheck.Table,
	ent.TypePoll:         poll.Table,
	ent.TypePollOption:   polloption.Table,
	ent.TypePollVote:     pollvote.Table,
	ent.TypePurgedFile:   purgedfile.Table,
	ent.TypePost:         post.Table,
	ent.TypePostRevision: postrevision.Table,
	ent.TypePushSub:      pushsub.Table,
	ent.TypeReaction:     reaction.Table,
	ent.TypeReport:       report.Table,
	ent.TypeSalvage:      salvage.Table,
	ent.TypeSameCheck:    samecheck.Table,
	ent.TypeSamePair:     samepair.Table,
	ent.TypeSection:      section.Table,
	ent.TypeSession:      session.Table,
	ent.TypeSetting:      setting.Table,
	ent.TypeShopCode:     shopcode.Table,
	ent.TypeShopItem:     shopitem.Table,
	ent.TypeShopOrder:    shoporder.Table,
	ent.TypeSiteBadge:    sitebadge.Table,
	ent.TypeSiteNote:     sitenote.Table,
	ent.TypeSiteNoteTo:   sitenoteto.Table,
	ent.TypeThread:       thread.Table,
	ent.TypeThreadRead:   threadread.Table,
	ent.TypeThreadView:   threadview.Table,
	ent.TypeTip:          tip.Table,
	ent.TypeTopupBatch:   topupbatch.Table,
	ent.TypeTopupCode:    topupcode.Table,
	ent.TypeTwoFactor:    twofactor.Table,
	ent.TypeUpload:       upload.Table,
	ent.TypeUser:         user.Table,
	ent.TypeUserBadge:    userbadge.Table,
	ent.TypeUserFrame:    userframe.Table,
	ent.TypeUserToken:    usertoken.Table,
	ent.TypeWager:        wager.Table,
	ent.TypeWagerBet:     wagerbet.Table,
	ent.TypeWagerOption:  wageroption.Table,
}
