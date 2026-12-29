package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sunkenstar/internal/s3"
	"sunkenstar/internal/s3/s3test"
	"sunkenstar/internal/upload"
)

// imageAt 往 dir 的某个月里放一张图片。
func imageAt(t *testing.T, dir, month, data string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(data))
	key := month + "/" + hex.EncodeToString(sum[:16]) + ".png"
	if err := upload.WriteFile(dir, key, []byte(data)); err != nil {
		t.Fatal(err)
	}
	return key
}

// imageManager 是只测传图片用的 Manager，不用真的数据库；备份目录里放 packages 个假的备份包。
func imageManager(t *testing.T, srv *s3test.Server, packages int) *Manager {
	t.Helper()
	dir := t.TempDir()
	m := NewManager(Options{
		Dir: filepath.Join(dir, "backups"), Uploads: filepath.Join(dir, "uploads"),
		Remote: &Remote{Client: srv.Client(), Prefix: "backups/", Keep: 2, Images: true},
	})
	if err := os.MkdirAll(m.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range packages {
		name := fmt.Sprintf("%s202612%02d-030000%s", Prefix, i+1, Ext)
		if err := os.WriteFile(filepath.Join(m.Dir(), name), []byte("package"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func quickRetry(t *testing.T) {
	old := imageBackoff
	imageBackoff = time.Millisecond
	t.Cleanup(func() { imageBackoff = old })
}

func TestImageSync(t *testing.T) {
	quickRetry(t)
	ctx := context.Background()
	srv := s3test.New()
	defer srv.Close()
	srv.PageSize = 2 // 翻页也走一遍
	m := imageManager(t, srv, 3)
	run := func() *SyncResult {
		t.Helper()
		if err := m.StartSync(); err != nil {
			t.Fatal(err)
		}
		return waitIdle(t, m).Remote.Last
	}

	// 还没有人传过图片：不提图片的事。
	if l := run(); l.Images != nil || l.Err != "" || m.Status().Remote.Images {
		t.Fatalf("没有图片目录时不该传图片：%+v", l)
	}

	dir := m.opt.Uploads
	var keys []string
	for i, month := range []string{"2025/11", "2026/01", "2026/01", "2026/01", "2026/12"} {
		keys = append(keys, imageAt(t, dir, month, fmt.Sprintf("image %d", i)))
	}
	// 最后一个换成帖子里的附件。
	file := strings.TrimSuffix(keys[4], ".png") + ".pdf"
	if err := os.Rename(filepath.Join(dir, filepath.FromSlash(keys[4])), filepath.Join(dir, filepath.FromSlash(file))); err != nil {
		t.Fatal(err)
	}
	keys[4] = file
	os.WriteFile(filepath.Join(dir, "2026", "12", ".tmp-1"), []byte("x"), 0o644)
	remote := func(key string) string { b, _ := srv.Object("backups/uploads/" + key); return string(b) }

	var calls atomic.Int32
	m.opt.ImageProgress = func(ImageSync) { calls.Add(1) }
	l := run()
	if im := l.Images; im == nil || im.Err != "" || im.Total != 5 || im.New != 5 || im.Uploaded != 5 || im.Bytes != 5*7 || im.Pending() != 0 || im.Bad != 0 {
		t.Fatalf("第一次应该全传：%+v", im)
	}
	if !m.Status().Remote.Images || m.Status().Remote.Progress != nil || calls.Load() < 5 {
		t.Fatalf("状态不对：%+v，进度报了 %d 次", m.Status().Remote, calls.Load())
	}
	for i, k := range keys {
		if remote(k) != fmt.Sprintf("image %d", i) {
			t.Fatalf("图片 %s 传上去的内容不对：%q", k, remote(k))
		}
	}
	if h := srv.Header("backups/uploads/" + keys[0]); h.Get("Content-Type") != "image/png" {
		t.Fatalf("图片的类型不对：%v", h)
	}
	if h := srv.Header("backups/uploads/" + file); h.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("附件的类型不对：%v", h)
	}

	// 备份包的列表不受图片影响，图片也不会被当成旧备份删掉。
	run()
	st := m.Status()
	if len(st.Remote.Files) != 2 || st.Remote.Last.Images.Uploaded != 0 || st.Remote.Last.Images.Total != 5 {
		t.Fatalf("没有新图片时不该再传：%+v %+v", st.Remote.Files, st.Remote.Last.Images)
	}
	if n := srv.Count("PUT /forum/backups/uploads/"); n != 5 {
		t.Fatalf("图片一共应该只传 5 次，传了 %d 次", n)
	}

	// 新加一张、远端丢了一张、远端有一张大小不对：只补这三张。本地删掉的，远端留着。
	fresh := imageAt(t, dir, "2026/12", "fresh")
	if err := srv.Client().Delete(ctx, "backups/uploads/"+keys[1]); err != nil {
		t.Fatal(err)
	}
	srv.Put("backups/uploads/"+keys[2], []byte("cut"), time.Now())
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(keys[0]))); err != nil {
		t.Fatal(err)
	}
	if im := run().Images; im.Uploaded != 3 || im.New != 3 || im.Total != 5 || im.Err != "" {
		t.Fatalf("应该只补三张：%+v", im)
	}
	if remote(fresh) != "fresh" || remote(keys[1]) != "image 1" || remote(keys[2]) != "image 2" || remote(keys[0]) != "image 0" {
		t.Fatal("补传以后远端的图片不对")
	}

	// 本地的文件坏了（长度变了）：不传，不盖掉远端好的那份，说清楚是哪张。
	broken := filepath.Join(dir, filepath.FromSlash(keys[3]))
	os.WriteFile(broken, []byte("bad"), 0o644)
	if im := run().Images; im.Bad != 1 || im.BadFile != keys[3] || im.Uploaded != 0 || im.Err != "" || im.Pending() != 0 {
		t.Fatalf("损坏的图片应该跳过并记下来：%+v", im)
	}
	if remote(keys[3]) != "image 3" {
		t.Fatal("损坏的图片盖掉了远端好的那份")
	}
	// 从远端取回来，坏的那张换成好的，删掉的也回来。
	got, err := m.opt.Remote.FetchImages(ctx, dir, nil)
	if err != nil || got.New != 2 || got.Fetched != 2 || got.Remote != 6 || got.Bad != 0 {
		t.Fatalf("应该取回两张：%+v %v", got, err)
	}
	if b, _ := os.ReadFile(broken); string(b) != "image 3" {
		t.Fatalf("坏的那张没有换回来：%q", b)
	}

	// 关掉以后不传。
	m.opt.Remote.Images = false
	imageAt(t, dir, "2026/12", "not sent")
	if l := run(); l.Images != nil || m.Status().Remote.Images {
		t.Fatalf("关掉以后不该传图片：%+v", l.Images)
	}
}

func TestImageSyncFailures(t *testing.T) {
	quickRetry(t)
	ctx := context.Background()
	setup := func(t *testing.T, n int) (*s3test.Server, *Manager, func() *SyncResult) {
		srv := s3test.New()
		t.Cleanup(srv.Close)
		m := imageManager(t, srv, 1)
		for i := range n {
			imageAt(t, m.opt.Uploads, "2026/12", fmt.Sprintf("image %d", i))
		}
		return srv, m, func() *SyncResult {
			t.Helper()
			if err := m.StartSync(); err != nil {
				t.Fatal(err)
			}
			return waitIdle(t, m).Remote.Last
		}
	}
	const put = "PUT /forum/backups/uploads/"

	t.Run("偶尔失败会重试", func(t *testing.T) {
		srv, _, run := setup(t, 3)
		srv.SetFailTimes(put, http.StatusServiceUnavailable, 2)
		if im := run().Images; im.Err != "" || im.Uploaded != 3 {
			t.Fatalf("重试以后应该都传上去：%+v", im)
		}
		if n := srv.Count(put); n != 5 {
			t.Fatalf("应该发 5 次请求（2 次失败），发了 %d 次", n)
		}
	})
	t.Run("一直失败就停下，下次接着传", func(t *testing.T) {
		srv, _, run := setup(t, 60)
		srv.SetFail(put, http.StatusServiceUnavailable)
		im := run().Images
		if im.Err == "" || im.File == "" || im.Uploaded != 0 || im.Pending() != 60 || im.Timeout || !strings.Contains(im.Reason(), im.File) {
			t.Fatalf("应该记下失败：%+v", im)
		}
		if n := srv.Count(put); n > (imageFails+imageWorkers)*imageTries {
			t.Fatalf("失败够多就该停下，却试了 %d 次", n)
		}
		srv.SetFail(put, 0)
		// 停下时还在路上的几个请求，可能等到不失败了才到，也就传上去了：下次要传的会少几张，但是合起来一张不少。
		im = run().Images
		have := 0
		for _, k := range srv.Keys() {
			if strings.HasPrefix(k, "backups/uploads/") {
				have++
			}
		}
		if im.Err != "" || im.New < 60-imageWorkers || im.Uploaded != im.New || have != 60 {
			t.Fatalf("恢复以后应该接着传：%+v，远端有 %d 张", im, have)
		}
	})
	t.Run("有几张传不上去，别的照样传", func(t *testing.T) {
		srv, m, run := setup(t, 30)
		var bad string
		upload.Walk(m.opt.Uploads, func(key string, _ int64) error { bad = key; return nil })
		srv.SetFail(put+bad, http.StatusInternalServerError)
		im := run().Images
		if im.Uploaded != 29 || im.File != bad || im.Pending() != 1 || !strings.Contains(im.Err, "500") {
			t.Fatalf("只有一张传不上去：%+v", im)
		}
	})
	t.Run("没有权限马上停", func(t *testing.T) {
		srv, _, run := setup(t, 60)
		srv.SetFail(put, http.StatusForbidden)
		if im := run().Images; !strings.Contains(im.Err, "403") || im.Pending() != 60 {
			t.Fatalf("应该记下没有权限：%+v", im)
		}
		if n := srv.Count(put); n > imageWorkers {
			t.Fatalf("没有权限不用一张张试，却试了 %d 次", n)
		}
	})
	t.Run("备份包传不上去，图片照样传", func(t *testing.T) {
		srv, _, run := setup(t, 3)
		srv.SetFail("PUT /forum/backups/"+Prefix, http.StatusRequestEntityTooLarge)
		l := run()
		if l.Step != "upload" || l.Images == nil || l.Images.Uploaded != 3 {
			t.Fatalf("备份包失败不该耽误图片：%+v %+v", l, l.Images)
		}
	})
	t.Run("读不到列表", func(t *testing.T) {
		srv, _, run := setup(t, 3)
		srv.SetFail("GET /forum/?list", http.StatusForbidden)
		if l := run(); l.Step != "list" || l.Images != nil {
			t.Fatalf("连备份包的列表都读不到时不用再试图片：%+v", l)
		}
	})
	t.Run("读不到图片的列表", func(t *testing.T) {
		srv, m, _ := setup(t, 3)
		srv.SetFail("GET /forum/?list", http.StatusServiceUnavailable)
		im := m.syncImages(ctx, m.remote())
		if im.Planned || im.File != "" || !strings.Contains(im.Err, "图片列表") || !strings.Contains(im.Reason(), "503") || srv.Count(put) != 0 {
			t.Fatalf("读不到列表时不该传：%+v", im)
		}
	})
	t.Run("时间到了和被叫停", func(t *testing.T) {
		_, m, _ := setup(t, 5)
		done, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
		defer cancel()
		if im := m.syncImages(done, m.remote()); !im.Timeout || im.Err == "" || im.Uploaded != 0 {
			t.Fatalf("时间到了：%+v", im)
		}
		stopped, stop := context.WithCancel(ctx)
		stop()
		if im := m.syncImages(stopped, m.remote()); im.Timeout || im.Err == "" {
			t.Fatalf("被叫停：%+v", im)
		}
	})
}

// 关论坛时正在传图片：很快停下来，传了多少算多少。
func TestImageSyncShutdown(t *testing.T) {
	quickRetry(t)
	srv := s3test.New()
	defer srv.Close()
	m := imageManager(t, srv, 1)
	cl := srv.Client()
	started, once := make(chan struct{}), sync.Once{}
	cl.HTTP = &http.Client{Transport: httpFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/uploads/") {
			once.Do(func() { close(started) })
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	m.opt.Remote.Client = cl
	for i := range 20 {
		imageAt(t, m.opt.Uploads, "2026/12", fmt.Sprintf("image %d", i))
	}
	if err := m.StartSync(); err != nil {
		t.Fatal(err)
	}
	<-started
	st := m.Status()
	if st.Phase != "images" || st.Remote.Progress == nil || st.Remote.Progress.New != 20 {
		t.Fatalf("正在传图片时应该有进度：%+v %+v", st.Phase, st.Remote.Progress)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.Shutdown(ctx); err != nil {
		t.Fatalf("没有及时停下来：%v", err)
	}
	if im := m.lastSync.Images; im == nil || im.Pending() != 20 || im.Timeout {
		t.Fatalf("应该记下没传完：%+v", im)
	}
}

type httpFunc func(*http.Request) (*http.Response, error)

func (f httpFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetchImages(t *testing.T) {
	quickRetry(t)
	ctx := context.Background()
	srv := s3test.New()
	defer srv.Close()
	srv.PageSize = 3
	r := &Remote{Client: srv.Client(), Prefix: "a/", Images: true}
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "uploads")
	if got, err := r.FetchImages(ctx, dst, nil); err != nil || got != (ImageFetch{}) {
		t.Fatalf("远端没有图片：%+v %v", got, err)
	}
	var keys []string
	for i := range 8 {
		data := fmt.Sprintf("image %d", i)
		k := imageAt(t, src, fmt.Sprintf("2026/%02d", i%3+1), data)
		keys = append(keys, k)
		srv.Put("a/uploads/"+k, []byte(data), time.Now())
	}
	// 不是图片的、想跑到目录外面的、内容坏了的都不写。
	srv.Put("a/uploads/notes.txt", []byte("x"), time.Now())
	srv.Put("a/uploads/../../evil.png", []byte("x"), time.Now())
	srv.Put("a/uploads/2026/12/"+strings.Repeat("0", 32)+".png", []byte("tampered"), time.Now())
	srv.SetFailTimes("GET /forum/a/uploads/"+keys[0], http.StatusBadGateway, 1)

	got, err := r.FetchImages(ctx, dst, nil)
	if err != nil || got.Remote != 9 || got.New != 9 || got.Fetched != 8 || got.Bad != 1 || !strings.HasPrefix(got.BadFile, "2026/12/000") {
		t.Fatalf("取回的不对：%+v %v", got, err)
	}
	var have []string
	upload.Walk(dst, func(key string, _ int64) error { have = append(have, key); return nil })
	slices.Sort(keys)
	if !slices.Equal(have, keys) {
		t.Fatalf("本地的图片不对：%v", have)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(dst)), "evil.png")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("写到了图片目录外面")
	}
	// 再来一次：已经有的不取。
	before := srv.Count("GET /forum/a/uploads/")
	if got, err := r.FetchImages(ctx, dst, nil); err != nil || got.Fetched != 0 || got.New != 1 || srv.Count("GET /forum/a/uploads/") != before+1 {
		t.Fatalf("已经有的不该再取：%+v %v", got, err)
	}
	// 没有权限：说清楚是哪张、为什么。
	if err := os.RemoveAll(dst); err != nil {
		t.Fatal(err)
	}
	srv.SetFail("GET /forum/a/uploads/2026", http.StatusForbidden)
	if _, err := r.FetchImages(ctx, dst, nil); err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "2026/") {
		t.Fatalf("应该说清楚原因：%v", err)
	}
	// 写不进去（目录的位置上是个文件）：不用重试。上一步停下时取消的请求可能晚一点才到，会数错，所以换一个新的服务器。
	srv2 := s3test.New()
	defer srv2.Close()
	for _, k := range keys {
		data, _ := srv.Object("a/uploads/" + k)
		srv2.Put("a/uploads/"+k, data, time.Now())
	}
	os.WriteFile(dst, []byte("x"), 0o644)
	if _, err := (&Remote{Client: srv2.Client(), Prefix: "a/", Images: true}).FetchImages(ctx, dst, nil); err == nil {
		t.Fatal("写不进去应该报错")
	}
	if n := srv2.Count("GET /forum/a/uploads/"); n > len(keys) {
		t.Fatalf("写不进去再试也没用，却下载了 %d 次", n)
	}
}

func TestImageErrors(t *testing.T) {
	net := &url.Error{Op: "Put", URL: "x", Err: errors.New("connection reset")}
	for name, c := range map[string]struct {
		err                 error
		transient, hopeless bool
	}{
		"网络不通":  {net, true, false},
		"超时":    {context.DeadlineExceeded, true, false},
		"503":   {&s3.Error{Status: 503, Code: "SlowDown"}, true, false},
		"429":   {&s3.Error{Status: 429}, true, false},
		"传太慢":   {&s3.Error{Status: 400, Code: "RequestTimeout"}, true, false},
		"没有权限":  {&s3.Error{Status: 403, Code: "AccessDenied"}, false, true},
		"桶不在":   {&s3.Error{Status: 404, Code: "NoSuchBucket"}, false, true},
		"对象不在":  {&s3.Error{Status: 404, Code: "NoSuchKey"}, false, false},
		"读不了文件": {fmt.Errorf("x：%w", &fs.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}), false, false},
	} {
		if transient(c.err) != c.transient || hopeless(c.err) != c.hopeless {
			t.Errorf("%s：transient=%v hopeless=%v", name, transient(c.err), hopeless(c.err))
		}
	}
}

// 彻底删除的图：远端的也删；没设远端时什么也不做；正在往上传的那张等一等。
func TestRemoveImage(t *testing.T) {
	ctx := context.Background()
	srv := s3test.New()
	defer srv.Close()
	m := imageManager(t, srv, 0)
	key := imageAt(t, m.opt.Uploads, "2026/12", "image")
	r := m.remote()
	if _, err := r.putImage(ctx, m.opt.Uploads, key); err != nil {
		t.Fatal(err)
	}
	m.sending = map[string]bool{key: true}
	if err := m.RemoveImage(ctx, key); !errors.Is(err, ErrSending) {
		t.Fatal("正在传的不该删：", err)
	}
	m.sending = nil
	for range 2 { // 本来就没有也算删了
		if err := m.RemoveImage(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := srv.Object("backups/uploads/" + key); ok {
		t.Fatal("远端还有")
	}
	if err := m.RemoveImage(ctx, "../x"); err == nil {
		t.Fatal("路径不对也删")
	}
	if _, err := m.sendImage(ctx, r, key); err != nil || len(m.sending) != 0 {
		t.Fatal(err, m.sending)
	}
	m.opt.Remote = nil
	if err := m.RemoveImage(ctx, key); err != nil {
		t.Fatal(err)
	}
}
