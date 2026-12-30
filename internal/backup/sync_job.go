package backup

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"sunkenstar/internal/say"
)

// Origin 是数据从哪来：换服务器时是旧站（SyncClient，走网络），换数据库时是自己正在用的这个（见 internal/dbmove）。
type Origin interface {
	Changes(ctx context.Context, req ChangesRequest) (io.ReadCloser, error)
	Sums(ctx context.Context, req SumsRequest) ([]TableSums, error)
	Rows(ctx context.Context, req RowsRequest) (io.ReadCloser, error)
	// Freeze 冻结写入，d 以后自动解冻；Thaw 恢复写入；Finish 是切换完成，以后一直只读。
	Freeze(ctx context.Context, d time.Duration) (*FreezeResult, error)
	Thaw(ctx context.Context) error
	Finish(ctx context.Context, movedTo string) error
	// FetchUploads 把 dir 里缺的图片补齐，返回补了几张、多少字节。
	FetchUploads(ctx context.Context, dir string) (int, int64, error)
}

// SyncJob 是新的那一侧的同步：追变更、逐段核对修复、切换。sunkenstar sync 和后台的换数据库用它。
type SyncJob struct {
	Client  Origin
	Applier *Applier
	Cursor  *SyncCursor
	Uploads string // 本地存图片的目录，为空时不同步图片
	Bucket  int64  // 核对时每段多少个 ID，默认 DefaultBucket
	Limit   int    // 一次最多要多少条变更
	Now     func() time.Time
}

func (j *SyncJob) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

func (j *SyncJob) bucket() int64 {
	if j.Bucket > 0 {
		return j.Bucket
	}
	return DefaultBucket
}

// PullStats 是拉一轮变更的结果。
type PullStats struct {
	Upserts int
	Deletes int
	Latest  int64      // 旧站最新一条变更日志
	Behind  int64      // 新站还落后几条
	Failed  []RowError // 没写进去的行，下一轮点名再要
}

// Pull 拉变更直到拉完这一轮（旧站说没有更多了）。
func (j *SyncJob) Pull(ctx context.Context) (*PullStats, error) {
	st := &PullStats{}
	for range 100000 {
		rc, err := j.Client.Changes(ctx, j.Cursor.Request(j.Limit))
		if err != nil {
			return st, err
		}
		res, err := j.Applier.ApplyChanges(ctx, rc)
		rc.Close()
		if err != nil {
			return st, err
		}
		if res.Header == nil {
			return st, say.New("旧站返回的变更缺少开头")
		}
		j.Cursor.Advance(res.Header, res.Failed, j.now())
		st.Upserts += res.Upserts
		st.Deletes += res.Deletes
		st.Latest, st.Failed = res.Header.Latest, res.Failed
		if !res.Header.More {
			break
		}
	}
	st.Behind = max(0, st.Latest-j.Cursor.After)
	return st, nil
}

// VerifyStats 是一次逐段核对的结果。
type VerifyStats struct {
	Tables   []string // 有对不上的段的表
	Segments int      // 对不上、整段重拉了的段数
	Repair   *ApplyResult
}

// Verify 两边同时算每段的校验值，对不上的段整段重拉。
func (j *SyncJob) Verify(ctx context.Context) (*VerifyStats, error) { return j.verify(ctx, nil) }

// verify 只核对 names 这几张表，为空时是所有表。
func (j *SyncJob) verify(ctx context.Context, names []string) (*VerifyStats, error) {
	size := j.bucket()
	type result struct {
		sums []TableSums
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		s, err := j.Client.Sums(ctx, SumsRequest{Tables: names, Bucket: size})
		ch <- result{s, err}
	}()
	local, lerr := j.Applier.Sums(ctx, names, size)
	r := <-ch
	if r.err != nil {
		return nil, r.err
	}
	if lerr != nil {
		return nil, lerr
	}
	idx := map[string]TableSums{}
	for _, t := range local {
		idx[t.Table] = t
	}
	st := &VerifyStats{}
	diff := map[string][]int64{}
	for _, t := range r.sums {
		l, ok := idx[t.Table]
		if !ok {
			return nil, say.Errorf("本地没有表 %s", t.Table)
		}
		if d := t.Diff(l); len(d) > 0 {
			diff[t.Table] = d
			st.Tables = append(st.Tables, t.Table)
			st.Segments += len(d)
		}
	}
	if len(diff) == 0 {
		return st, nil
	}
	req := RowsRequest{Tables: diff, Bucket: size}
	rc, err := j.Client.Rows(ctx, req)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if st.Repair, err = j.Applier.ApplyRows(ctx, rc, req); err != nil {
		return nil, err
	}
	return st, nil
}

// volatile 是对不上也不要紧的表：会话（有人在看页面）和通知（标记已读）冻结以后旧站还会写，
// 主题被看过多少次、各人读到第几层、没发出去的草稿、网址抓来的卡片、星图的小图、排着要发的群通知不记变更日志。
// 切换时它们最后整段核对一遍，之后的这点改动跟不过去也不要紧。
var volatile = []string{"sessions", "push_subs", "notifications", "user_tokens", "thread_views", "thread_reads", "drafts", "link_cards", "pics", "hook_jobs", "footprints", "same_checks"}

// CutoverStep 是切换的一步，给命令行显示进度。Done 为 false 是开始，true 是做完：
// freeze 带 Until（旧站最晚什么时候自动恢复写入），pull 带 Count（写入的行数），
// verify 带 Count（重拉的段数），uploads 带 Count 和 Bytes（补的图片）。
type CutoverStep struct {
	N, Of int
	Name  string
	Done  bool
	Count int
	Bytes int64
	Until time.Time
}

// Cutover 切换到新站：冻结旧站的写入，拉完最后的变化，逐表核对到完全一致，补齐图片，
// 重置自增序号，最后告诉旧站切换完成（movedTo 不为空时旧站把访问都跳转过去）。
// 冻结以后任何一步失败，都让旧站恢复写入再返回错误，下次可以接着重试。
func (j *SyncJob) Cutover(ctx context.Context, movedTo string, freeze time.Duration, step func(CutoverStep)) (err error) {
	const of = 5
	tell := func(s CutoverStep) {
		if step != nil {
			s.Of = of
			step(s)
		}
	}
	tell(CutoverStep{N: 1, Name: "freeze"})
	fr, err := j.Client.Freeze(ctx, freeze)
	if err != nil {
		return say.Errorf("冻结旧站的写入失败：%w", err)
	}
	finished := false
	defer func() {
		if finished {
			return
		}
		tctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if terr := j.Client.Thaw(tctx); terr != nil {
			err = say.Errorf("%w（让旧站恢复写入也失败了：%v；旧站会在 %s 自动恢复）", err, terr, fr.Until.Local().Format("15:04"))
		}
	}()
	tell(CutoverStep{N: 1, Name: "freeze", Done: true, Until: fr.Until})

	tell(CutoverStep{N: 2, Name: "pull"})
	ps, err := j.Pull(ctx)
	if err != nil {
		return err
	}
	// 冻结以后所有事务都结束了：还缺的变更日志是回滚掉的，不再等。再拉一次确认没有遗漏。
	j.Cursor.Settle()
	ps2, err := j.Pull(ctx)
	if err != nil {
		return err
	}
	tell(CutoverStep{N: 2, Name: "pull", Done: true, Count: ps.Upserts + ps.Deletes + ps2.Upserts + ps2.Deletes})

	tell(CutoverStep{N: 3, Name: "verify"})
	repaired := 0
	var last *VerifyStats
	// 第一遍核对所有表，后面几遍只看上一遍对不上的：旧站冻结着，已经一样的表不会再变。
	// 重拉时删掉一行可能连带改到别的表，但那张表里指着它的行旧站上没有，上一遍也一定对不上。
	var again []string
	for round := 0; ; round++ {
		vs, err := j.verify(ctx, again)
		if err != nil {
			return err
		}
		if len(vs.Tables) == 0 {
			break
		}
		var stuck []string
		for _, t := range vs.Tables {
			if !slices.Contains(volatile, t) {
				stuck = append(stuck, t)
			}
		}
		if round > 0 && len(stuck) == 0 {
			break // 只有会话、通知又变了一点：刚刚整段核对过
		}
		if round >= 2 {
			msg := say.F("核对了三遍还是对不上：%v", stuck)
			if last != nil && last.Repair != nil && len(last.Repair.Failed) > 0 {
				msg += say.F("，比如 %s", last.Repair.Failed[0])
			}
			return errors.New(msg)
		}
		repaired += vs.Segments
		last, again = vs, vs.Tables
	}
	tell(CutoverStep{N: 3, Name: "verify", Done: true, Count: repaired})

	tell(CutoverStep{N: 4, Name: "uploads"})
	n, size, err := j.Client.FetchUploads(ctx, j.Uploads)
	if err != nil {
		return say.Errorf("补齐图片失败：%w", err)
	}
	if err := j.Applier.ResetSequences(ctx); err != nil {
		return err
	}
	tell(CutoverStep{N: 4, Name: "uploads", Done: true, Count: n, Bytes: size})

	tell(CutoverStep{N: 5, Name: "finish"})
	// 旧站切换完成可能已经记下了，只是回应丢了：重试一样（同一个新地址再说一次不会出错）。
	for try := 1; ; try++ {
		err = j.Client.Finish(ctx, movedTo)
		if err == nil {
			break
		}
		var fe *FetchError
		if try == 3 || !errors.As(err, &fe) || fe.Code != "network" {
			return say.Errorf("通知旧站切换失败：%w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(try) * time.Second):
		}
	}
	finished = true
	tell(CutoverStep{N: 5, Name: "finish", Done: true})
	return nil
}
