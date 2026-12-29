package dbmove

import (
	"context"
	"io"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/say"
)

// origin 是换数据库时的来源：自己正在用的数据库。冻结用的是论坛自己的写入闸门。
type origin struct {
	m   *Mover
	src *backup.SyncSource
}

// stream 把写出来的一行行接到读的那头。读的人先不读了（出错、取消），写的那边跟着停。
func stream(fn func(io.Writer) error) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(fn(pw)) }()
	return pr
}

func (o *origin) Changes(ctx context.Context, req backup.ChangesRequest) (io.ReadCloser, error) {
	return stream(func(w io.Writer) error {
		_, err := o.src.Changes(ctx, req, w)
		return err
	}), nil
}

func (o *origin) Sums(ctx context.Context, req backup.SumsRequest) ([]backup.TableSums, error) {
	rc := stream(func(w io.Writer) error { return o.src.Sums(ctx, req, w) })
	defer rc.Close()
	return backup.ReadSums(rc)
}

func (o *origin) Rows(ctx context.Context, req backup.RowsRequest) (io.ReadCloser, error) {
	return stream(func(w io.Writer) error { return o.src.Rows(ctx, req, w) }), nil
}

// freezeWait 是等正在写的那些写完最多等多久。
const freezeWait = 30 * time.Second

func (o *origin) Freeze(ctx context.Context, d time.Duration) (*backup.FreezeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, freezeWait)
	defer cancel()
	if err := o.m.opt.Gate.Freeze(ctx); err != nil {
		o.m.opt.Gate.Thaw()
		return nil, err
	}
	return &backup.FreezeResult{Until: o.m.hold(d)}, nil
}

func (o *origin) Thaw(context.Context) error {
	o.m.release()
	return nil
}

// Finish 时两边已经一样了：要还冻结着才算数，从现在起一直冻结到重启。
func (o *origin) Finish(context.Context, string) error {
	if !o.m.keep() {
		return say.New("核对得太久，已经恢复发帖了，两边又不一样了。挑人少的时候再换一次")
	}
	return nil
}

func (o *origin) FetchUploads(context.Context, string) (int, int64, error) { return 0, 0, nil }
