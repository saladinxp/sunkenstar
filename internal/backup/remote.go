package backup

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"sunkenstar/internal/s3"
	"sunkenstar/internal/say"
)

// RemoteTTL 是后台页面上远端列表的缓存时间。
const RemoteTTL = 2 * time.Minute

// ErrNoRemote 表示没有设置异地备份。
var ErrNoRemote = say.New("没有设置对象存储（SUNKENSTAR_BACKUP_S3_BUCKET）")

// Remote 是异地备份的位置：S3 兼容对象存储（R2、S3、B2、MinIO……）里的一个目录。
// 每次备份完，把备份包传上去，远端只留最近 Keep 份；本地的图片也补传过去（见 images.go）。
type Remote struct {
	Client *s3.Client
	Prefix string // 对象名前缀，比如 backups/
	Keep   int    // 远端保留最近几份；0 表示从不删除远端的备份
	Images bool   // 本地存的图片也传过去
}

// SyncResult 是一次上传到远端的结果。
type SyncResult struct {
	Uploaded int   // 传了几个
	Bytes    int64 // 传了多少字节
	Deleted  int   // 删了远端几个超出保留份数的
	Pending  int   // 还有几个没传（失败时）
	// Images 是传图片的结果；没有要传的目录、没打开或者没轮到（连备份包的列表都读不到）时为 nil。
	Images *ImageSync
	// 失败时：Step 是 list（读远端列表）、upload（上传）或 delete（删除旧的），File 是出错的文件，Err 是原因。
	Step     string
	File     string
	Err      string
	Started  time.Time
	Finished time.Time
}

// RemoteStatus 是后台页面上异地备份的状态。
type RemoteStatus struct {
	Name    string // 桶 @ 服务地址
	Where   string // 桶/前缀 @ 服务地址
	Prefix  string
	Keep    int
	Files   []File // 远端的备份包，从新到旧
	Loaded  bool   // 读到过远端列表
	Loading bool   // 正在读远端列表
	Err     string // 读远端列表失败的原因
	Last    *SyncResult
	Images  bool // 本地的图片也会传过去
	// Progress 是正在传图片时的进度，不在传时为 nil。
	Progress *ImageSync
}

// same 说明是不是同一个地方（桶、目录、账号都一样）。保留几份、传不传图片不算。
func (r *Remote) same(o *Remote) bool {
	if r == nil || o == nil {
		return r == o
	}
	a, b := r.Client, o.Client
	return r.Prefix == o.Prefix && a.Same(b) && a.Region == b.Region && a.AccessKey == b.AccessKey && a.SecretKey == b.SecretKey
}

// Try 试着在远端写一个小文件再删掉，看地址、桶、密钥和权限对不对。
func (r *Remote) Try(ctx context.Context) error {
	key := r.Prefix + "sunkenstar-check.txt"
	if err := r.Client.PutBytes(ctx, key, []byte("SunkenStar\n"), http.Header{"Content-Type": {"text/plain"}}); err != nil {
		return err
	}
	_, err := r.List(ctx) // 不能列出来的话，不知道该传哪几份、删哪几份
	return errors.Join(err, r.Client.Delete(ctx, key))
}

// List 列出远端的备份包，从新到旧（按文件名里的时间）。
func (r *Remote) List(ctx context.Context) ([]File, error) {
	objs, err := r.Client.ListDir(ctx, r.Prefix) // 不进子目录：uploads/ 里可能有几十万张图片
	if err != nil {
		return nil, err
	}
	var out []File
	for _, o := range objs {
		name := strings.TrimPrefix(o.Key, r.Prefix)
		if strings.Contains(name, "/") || fileKind(name) != "backup" {
			continue
		}
		f := File{Name: name, Size: o.Size, Time: o.Modified, Kind: "backup", Remote: true}
		// 显示备份的时间，不是上传的时间（补传的那几份上传得晚）。
		if t, ok := nameTime(name); ok {
			f.Time = t
		}
		out = append(out, f)
	}
	sortNewest(out)
	return out, nil
}

// Open 从远端下载一个备份包；name 为 latest 时取最新的一个。返回内容和文件信息，用完要关掉。
func (r *Remote) Open(ctx context.Context, name string) (io.ReadCloser, File, error) {
	if name == "latest" || name == "" {
		files, err := r.List(ctx)
		if err != nil {
			return nil, File{}, err
		}
		if len(files) == 0 {
			return nil, File{}, say.Errorf("%s 里还没有备份", r.Client.Name()+"/"+r.Prefix)
		}
		name = files[0].Name
	}
	if name != filepath.Base(name) || strings.ContainsAny(name, `/\`) || fileKind(name) != "backup" {
		return nil, File{}, ErrNotFound
	}
	rc, n, err := r.Client.Get(ctx, r.Prefix+name)
	if s3.NotFound(err) {
		return nil, File{}, say.Errorf("%w：%s", ErrNotFound, r.Prefix+name)
	}
	if err != nil {
		return nil, File{}, err
	}
	return rc, File{Name: name, Size: n, Kind: "backup", Remote: true}, nil
}

// nameTime 从备份包的文件名里读出备份的时间（文件名里是 UTC）。
func nameTime(name string) (time.Time, bool) {
	s := strings.TrimSuffix(strings.TrimPrefix(name, Prefix), Ext)
	if len(s) < 15 {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("20060102-150405", s[:15], time.UTC)
	return t, err == nil
}

func sortNewest(files []File) {
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(backupKey(b.Name), backupKey(a.Name)) })
}

// planSync 算出要上传和要删除的：本地和远端合起来最新的 keep 份（keep 为 0 表示全部）应该都在远端，
// 其中远端没有的（或者大小对不上的）从本地传上去；远端超出这些的删掉。要上传的从新到旧排。
func planSync(local, remote []File, keep int) (up []File, del []string) {
	have := map[string]int64{}
	for _, f := range remote {
		have[f.Name] = f.Size
	}
	all := map[string]bool{}
	for _, f := range local {
		all[f.Name] = true
	}
	for _, f := range remote {
		all[f.Name] = true
	}
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(backupKey(b), backupKey(a)) })
	if keep > 0 && len(names) > keep {
		names = names[:keep]
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	sortNewest(local)
	for _, f := range local {
		if size, ok := have[f.Name]; want[f.Name] && (!ok || size != f.Size) {
			up = append(up, f)
		}
	}
	for _, f := range remote {
		if !want[f.Name] {
			del = append(del, f.Name)
		}
	}
	return up, del
}

// sync 把本地的备份包传到远端，再删掉远端超出保留份数的，最后补传图片。调用方要先 claim。
func (m *Manager) sync(ctx context.Context, r *Remote) *SyncResult {
	res := &SyncResult{Started: m.opt.Now()}
	fail := func(step, file string, err error) {
		res.Step, res.File, res.Err = step, file, err.Error()
	}
	lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	remote, err := r.List(lctx)
	cancel()
	if err != nil {
		fail("list", "", err)
	} else {
		files, ferr := m.Files()
		var local []File
		for _, f := range files {
			if f.Kind == "backup" {
				local = append(local, f)
			}
		}
		up, del := planSync(local, remote, r.Keep)
		if ferr != nil {
			fail("list", "", ferr)
			up, del = nil, nil
		}
		for i, f := range up {
			err := r.Client.PutFile(ctx, r.Prefix+f.Name, filepath.Join(m.opt.Dir, f.Name), http.Header{"Content-Type": {"application/zstd"}})
			if err != nil {
				fail("upload", f.Name, err)
				res.Pending = len(up) - i
				break
			}
			res.Uploaded++
			res.Bytes += f.Size
		}
		// 上传没成功就先不删远端的旧备份：宁可多留几份。
		for _, name := range del {
			if res.Err != "" {
				break
			}
			if err := r.Client.Delete(ctx, r.Prefix+name); err != nil {
				fail("delete", name, err)
				break
			}
			res.Deleted++
		}
		lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		remote, err = r.List(lctx)
		cancel()
	}
	// 先让页面看到备份包传完了，再传图片：第一次传图片可能要很久。备份包有一份没传上去也照样传图片。
	images := r.Images && m.hasUploads() && res.Step != "list" && ctx.Err() == nil
	m.mu.Lock()
	m.setRemoteLocked(r, remote, err)
	if images {
		m.phase = "images"
	}
	m.mu.Unlock()
	took := m.opt.Now().Sub(res.Started).Round(time.Millisecond)
	if res.Err != "" {
		m.opt.Log.Error("上传备份到对象存储失败", "remote", r.Client.Name(), "step", res.Step, "file", res.File, "err", res.Err,
			"uploaded", res.Uploaded, "pending", res.Pending)
	} else {
		m.opt.Log.Info("备份已上传到对象存储", "remote", r.Client.Name(), "uploaded", res.Uploaded, "size", res.Bytes, "deleted", res.Deleted, "took", took)
	}
	if images {
		im := m.syncImages(ctx, r)
		res.Images = im
		attrs := []any{"remote", r.Client.Name(), "total", im.Total, "uploaded", im.Uploaded, "size", im.Bytes, "damaged", im.Bad}
		switch {
		case im.Err == "":
			m.opt.Log.Info("图片已上传到对象存储", attrs...)
		case im.Timeout || m.base.Err() != nil:
			m.opt.Log.Warn("图片还没传完，下次接着传", append(attrs, "pending", im.Pending())...)
		default:
			m.opt.Log.Error("上传图片到对象存储失败", append(attrs, "pending", im.Pending(), "file", im.File, "err", im.Err)...)
		}
	}
	res.Finished = m.opt.Now()
	m.mu.Lock()
	if r.same(m.opt.Remote) {
		m.lastSync = res
	}
	m.mu.Unlock()
	return res
}

// setRemoteLocked 记下从 r 读到的列表。这中间换了地方就不记。
func (m *Manager) setRemoteLocked(r *Remote, files []File, err error) {
	if !r.same(m.opt.Remote) {
		return
	}
	m.remoteChecked = m.opt.Now()
	if err != nil {
		m.remoteErr = err.Error()
		return
	}
	m.remoteFiles, m.remoteErr, m.remoteLoaded = files, "", true
}

// StartSync 在后台把还没传上去的备份包传到远端（后台的"重新上传"按钮），马上返回。
func (m *Manager) StartSync() error {
	r := m.remote()
	if r == nil {
		return ErrNoRemote
	}
	if !m.claim() {
		return ErrBusy
	}
	m.mu.Lock()
	m.phase = "upload"
	m.mu.Unlock()
	go func() {
		defer m.release()
		ctx, cancel := context.WithTimeout(m.base, 6*time.Hour)
		defer cancel()
		m.sync(ctx, r)
	}()
	return nil
}

// remoteStatusLocked 返回远端的状态；列表过期了就在后台重新读一次（页面会轮询到读完）。
func (m *Manager) remoteStatusLocked() *RemoteStatus {
	r := m.opt.Remote
	if r == nil {
		return nil
	}
	if !m.remoteLoading && !m.running && (m.remoteChecked.IsZero() || m.opt.Now().Sub(m.remoteChecked) > RemoteTTL) {
		m.remoteLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(m.base, 15*time.Second)
			defer cancel()
			files, err := r.List(ctx)
			m.mu.Lock()
			m.remoteLoading = false
			m.setRemoteLocked(r, files, err)
			m.mu.Unlock()
		}()
	}
	return &RemoteStatus{
		Name: r.Client.Name(), Where: r.Client.Bucket + "/" + r.Prefix + " @ " + r.Client.Host(), Prefix: r.Prefix, Keep: r.Keep,
		Files: m.remoteFiles, Loaded: m.remoteLoaded, Loading: m.remoteLoading, Err: m.remoteErr, Last: m.lastSync,
		Progress: m.images,
	}
}
