package backup

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/s3"
	"sunkenstar/internal/say"
	"sunkenstar/internal/upload"
)

// 图片的异地备份：每次备份完，把远端没有的图片一张张传到 <Prefix>uploads/ 下面，路径和本地的一样。
// 图片只增不改，文件名里就是内容的哈希，所以对一遍文件名和大小就知道缺哪些，断了下次接着传，也不用另外记账。
// 本地删掉的图，远端的不跟着删：旧的备份包里可能还引用着。只有管理员彻底删除的才去远端删（RemoveImage）。

const (
	imageWorkers = 4                // 几张一起传
	imageTries   = 3                // 网络不通、对象存储忙的时候一张最多试几次
	imageFails   = 10               // 失败这么多张就停下，下次再来
	imageTimeout = 10 * time.Minute // 一张最多传多久
	imageRunTime = 6 * time.Hour    // 一次最多传多久：第一次传可能很多，别把第二天的备份也挡住
)

// imageBackoff 是重试前等多久，第二次重试加倍。测试时改短。
var imageBackoff = time.Second

// errBadImage 表示图片的内容和文件名里的哈希对不上：文件坏了。
var errBadImage = say.New("图片的内容和文件名里的校验值对不上")

// image 是一张图片的路径（年/月/哈希.扩展名）和大小。
type image struct {
	key  string
	size int64
}

// ImageSync 是一次传图片的进度和结果。
type ImageSync struct {
	Total    int   // 本地一共几张
	New      int   // 其中远端没有的，这次要传；核对完才知道
	Planned  bool  // 核对完了，New 是准的
	Uploaded int   // 传了几张
	Bytes    int64 // 传了多少字节
	// Bad 是本地已经损坏（内容和文件名里的哈希对不上）的图片，不传；BadFile 是其中一张。
	Bad     int
	BadFile string
	// 没传完时：Err 是原因，File 是出错的图片（读远端的列表失败时为空）。
	File    string
	Err     string
	Timeout bool // 时间到了先停下，不是出错
}

// Pending 是还有几张没传（不算损坏的）。
func (s *ImageSync) Pending() int { return max(0, s.New-s.Uploaded-s.Bad) }

// Reason 是没传完的原因，前面带上出错的图片。
func (s *ImageSync) Reason() string {
	if s.File != "" {
		return say.F("%s：%s", s.File, s.Err)
	}
	return s.Err
}

// imagePrefix 是远端放图片的目录。
func (r *Remote) imagePrefix() string { return r.Prefix + uploadsPrefix }

// syncImages 把远端没有的图片传上去。调用方要先 claim；进度放在 m.images 里给后台页面看。
func (m *Manager) syncImages(ctx context.Context, r *Remote) *ImageSync {
	ctx, cancel := context.WithTimeout(ctx, imageRunTime)
	defer cancel()
	st := &ImageSync{}
	// 传的时候几个协程一起改 st，改和读都要拿着锁。
	update := func(fn func()) {
		m.mu.Lock()
		fn()
		cp := *st
		m.images = &cp
		m.mu.Unlock()
		if m.opt.ImageProgress != nil && cp.Planned {
			m.opt.ImageProgress(cp)
		}
	}
	update(func() {})
	defer func() {
		m.mu.Lock()
		m.images = nil
		m.mu.Unlock()
	}()

	todo, total, err := r.planImages(ctx, m.opt.Uploads)
	update(func() { st.Total, st.New, st.Planned = total, len(todo), err == nil })
	file := ""
	if err == nil {
		file, err = eachImage(ctx, todo, func(ctx context.Context, im image) error {
			n, err := m.sendImage(ctx, r, im.key)
			switch {
			case errors.Is(err, errBadImage):
				update(func() { st.Bad, st.BadFile = st.Bad+1, im.key })
				m.opt.Log.Warn("图片在本地已经损坏，没有传到对象存储", "file", im.key)
				return nil
			case errors.Is(err, fs.ErrNotExist):
				update(func() { st.Total, st.New = st.Total-1, st.New-1 }) // 刚被删掉
				return nil
			case err != nil:
				return err
			}
			update(func() { st.Uploaded, st.Bytes = st.Uploaded+1, st.Bytes+n })
			return nil
		})
	}
	if err != nil {
		st.File, st.Err = file, err.Error()
		st.Timeout = errors.Is(ctx.Err(), context.DeadlineExceeded)
		if errors.Is(ctx.Err(), context.Canceled) {
			st.Err = say.T("中途被停下来了") // 按了 Ctrl+C，或者论坛正在关闭
		}
	}
	return st
}

// sendImage 传一张，传的时候记着是哪张：这会儿正好要彻底删除它的，得等传完再删。
func (m *Manager) sendImage(ctx context.Context, r *Remote, key string) (int64, error) {
	m.mu.Lock()
	if m.sending == nil {
		m.sending = map[string]bool{}
	}
	m.sending[key] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.sending, key)
		m.mu.Unlock()
	}()
	return r.putImage(ctx, m.opt.Uploads, key)
}

// ErrSending 表示这张图正在往远端传，过一会儿再删。
var ErrSending = say.New("这张图正在传到异地备份")

// RemoveImage 把一张图（或者附件）从异地备份里删掉，没设异地备份时什么也不做。要先删掉本地的，不然下次备份又传上去了。
func (m *Manager) RemoveImage(ctx context.Context, key string) error {
	if !upload.KeyRe.MatchString(key) {
		return say.Errorf("图片路径不对：%q", key)
	}
	m.mu.Lock()
	r, busy := m.opt.Remote, m.sending[key]
	m.mu.Unlock()
	switch {
	case r == nil:
		return nil
	case busy:
		return ErrSending
	}
	return r.Client.Delete(ctx, r.imagePrefix()+key)
}

// planImages 按月份对一遍本地和远端的图片，返回远端没有（或者大小对不上）的，以及本地一共几张。
func (r *Remote) planImages(ctx context.Context, dir string) (todo []image, total int, err error) {
	var month []image
	flush := func() error {
		if len(month) == 0 {
			return nil
		}
		lctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		have := map[string]int64{}
		err := r.Client.Walk(lctx, r.imagePrefix()+monthOf(month[0].key), func(page []s3.Object) error {
			for _, o := range page {
				have[strings.TrimPrefix(o.Key, r.imagePrefix())] = o.Size
			}
			return nil
		})
		if err != nil {
			return say.Errorf("读远端的图片列表：%w", err)
		}
		for _, im := range month {
			if size, ok := have[im.key]; !ok || size != im.size {
				todo = append(todo, im)
			}
		}
		month = month[:0]
		return nil
	}
	err = upload.Walk(dir, func(key string, size int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// 是按路径顺序走的，同一个月的都挨着。
		if len(month) > 0 && monthOf(month[0].key) != monthOf(key) {
			if err := flush(); err != nil {
				return err
			}
		}
		month = append(month, image{key, size})
		total++
		return nil
	})
	if err == nil {
		err = flush()
	}
	return todo, total, err
}

// monthOf 是图片路径里的 年/月/。
func monthOf(key string) string { return key[:len("2026/12/")] }

// putImage 传一张图片。先核对内容和文件名里的哈希：本地的文件坏了就不传，免得盖掉远端好的那份。
func (r *Remote) putImage(ctx context.Context, dir, key string) (int64, error) {
	h := http.Header{"Content-Type": {upload.ContentType(key)}}
	return r.Client.PutFileIf(ctx, r.imagePrefix()+key, filepath.Join(dir, filepath.FromSlash(key)), h, func(sum string) error {
		if !strings.HasPrefix(sum, upload.HashOf(key)) {
			return errBadImage
		}
		return nil
	})
}

// ImageFetch 是从远端取回图片的进度和结果。
type ImageFetch struct {
	Remote  int   // 远端一共几张
	New     int   // 其中本地没有的
	Fetched int   // 取回了几张
	Bytes   int64 // 取回了多少字节
	// Bad 是远端已经损坏的图片，没有写到本地；BadFile 是其中一张。
	Bad     int
	BadFile string
}

// FetchImages 把远端的图片取回 dir：本地已经有的跳过，每张核对内容和文件名里的哈希。progress 可以为 nil。
func (r *Remote) FetchImages(ctx context.Context, dir string, progress func(ImageFetch)) (ImageFetch, error) {
	var (
		st   ImageFetch
		mu   sync.Mutex
		todo []image
	)
	update := func(fn func()) {
		mu.Lock()
		defer mu.Unlock()
		fn()
		if progress != nil {
			progress(st)
		}
	}
	err := r.Client.Walk(ctx, r.imagePrefix(), func(page []s3.Object) error {
		for _, o := range page {
			key := strings.TrimPrefix(o.Key, r.imagePrefix())
			if !upload.KeyRe.MatchString(key) || o.Size > maxUpload {
				continue // 不是论坛传上去的
			}
			st.Remote++
			if fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(key))); err == nil && fi.Size() == o.Size {
				continue
			}
			todo = append(todo, image{key, o.Size})
		}
		return nil
	})
	if err != nil {
		return st, say.Errorf("读远端的图片列表：%w", err)
	}
	if len(todo) == 0 {
		return st, nil
	}
	update(func() { st.New = len(todo) })
	file, err := eachImage(ctx, todo, func(ctx context.Context, im image) error {
		n, err := r.getImage(ctx, dir, im.key)
		if errors.Is(err, errBadImage) {
			update(func() { st.Bad, st.BadFile = st.Bad+1, im.key })
			return nil
		}
		if err != nil {
			return err
		}
		update(func() { st.Fetched, st.Bytes = st.Fetched+1, st.Bytes+n })
		return nil
	})
	if err != nil && file != "" {
		err = say.Errorf("%s：%w", file, err)
	}
	return st, err
}

// getImage 取回一张，边收边写进 dir，本地那张大小不对的换掉。
func (r *Remote) getImage(ctx context.Context, dir, key string) (int64, error) {
	rc, _, err := r.Client.Get(ctx, r.imagePrefix()+key)
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	n, err := upload.Receive(dir, key, rc, maxUpload, true)
	if errors.Is(err, upload.ErrMismatch) {
		return n, errBadImage
	}
	return n, err
}

// eachImage 几张一起把 items 过一遍。网络不通、对象存储忙的时候一张最多试 imageTries 次，还不行就先跳过做下一张；
// 密钥、权限这种换一张也一样的错，或者失败了 imageFails 张，就整个停下。返回最后出错的那张和原因；ctx 取消时返回 ctx 的错误。
func eachImage(ctx context.Context, items []image, do func(context.Context, image) error) (file string, err error) {
	run, stop := context.WithCancel(ctx)
	defer stop()
	var (
		mu     sync.Mutex
		next   int
		failed int
		wg     sync.WaitGroup
	)
	take := func() (image, bool) {
		mu.Lock()
		defer mu.Unlock()
		if run.Err() != nil || next >= len(items) {
			return image{}, false
		}
		next++
		return items[next-1], true
	}
	for range min(imageWorkers, len(items)) {
		wg.Go(func() {
			for {
				im, ok := take()
				if !ok {
					return
				}
				e := tryImage(run, im, do)
				if e == nil || run.Err() != nil {
					continue
				}
				mu.Lock()
				failed++
				file, err = im.key, e
				if hopeless(e) || failed >= imageFails {
					stop()
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return file, err
}

func tryImage(ctx context.Context, im image, do func(context.Context, image) error) error {
	for try := 1; ; try++ {
		one, cancel := context.WithTimeout(ctx, imageTimeout)
		err := do(one, im)
		cancel()
		if err == nil || try >= imageTries || !transient(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(imageBackoff * time.Duration(try)):
		}
	}
}

// transient 判断过一会儿再试有没有用：网络不通、超时、对象存储忙。读写本地文件出错、对象存储明确拒绝的，再试也一样。
func transient(err error) bool {
	if se := (*s3.Error)(nil); errors.As(err, &se) {
		return se.Status >= 500 || se.Status == http.StatusTooManyRequests || se.Status == http.StatusRequestTimeout || se.Code == "RequestTimeout"
	}
	pe, le := (*fs.PathError)(nil), (*os.LinkError)(nil)
	return !errors.As(err, &pe) && !errors.As(err, &le)
}

// hopeless 判断换一张图片是不是也一样会失败：对象存储明确拒绝（密钥不对、没有权限、桶不在）。
func hopeless(err error) bool {
	se := (*s3.Error)(nil)
	return errors.As(err, &se) && !transient(err) && se.Code != "NoSuchKey"
}
