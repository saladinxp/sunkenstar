package web

import (
	"context"
	"time"
)

// minuteLoop 每到整分钟做定好时间的事：帖子锁上、解开，收藏的提醒发出去，夜里清没用上的图，彻底删除的图没删完的接着删。刚启动时先做一遍，停机时到点的补上。
func (s *Server) minuteLoop(ctx context.Context) {
	for {
		s.load.sample(time.Now())
		if !s.svc.Gate().Frozen() { // 正在切换服务器：先不动，等冻结解除（或者交给新站）
			if n, err := s.svc.TurnLocks(ctx); err != nil && ctx.Err() == nil {
				s.log.Error("定时锁定失败", "err", err)
			} else if n > 0 {
				s.log.Info("定时锁定、解锁的主题", "count", n)
			}
			if n, err := s.svc.SendReminders(ctx); err != nil && ctx.Err() == nil {
				s.log.Error("收藏的提醒没发出去", "err", err)
			} else if n > 0 {
				s.log.Info("发了收藏的提醒", "count", n)
			}
			// 站长的通知发到一半重启了的，接着发；平时发的人当时就发完了
			if _, err := s.svc.DeliverSiteNotes(ctx, 0); err != nil && ctx.Err() == nil {
				s.log.Error("站长的通知没发完", "err", err)
			}
			s.startPicClean(ctx)     // 每天夜里一次，在另外一边跑
			s.startPurge(ctx, false) // 彻底删除的图，上次没删掉的接着删
		}
		now := time.Now()
		select {
		case <-ctx.Done():
			return
		case <-time.After(now.Truncate(time.Minute).Add(time.Minute + 50*time.Millisecond).Sub(now)):
		}
	}
}
