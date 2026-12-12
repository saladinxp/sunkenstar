package backup

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/s3/s3test"
)

func TestPlanSync(t *testing.T) {
	f := func(stamp string, size int64) File { return File{Name: Prefix + stamp + Ext, Size: size} }
	local := []File{f("20261219-030000", 10), f("20261220-030000", 20), f("20261218-030000", 5)}
	remote := []File{f("20261216-030000", 1), f("20261217-030000", 1), f("20261218-030000", 4)}
	names := func(fs []File) (out []string) {
		for _, x := range fs {
			out = append(out, strings.TrimSuffix(strings.TrimPrefix(x.Name, Prefix), Ext))
		}
		return out
	}
	up, del := planSync(local, remote, 3)
	// 最新的 3 份：20、19、18 日；18 日远端那份大小对不上，重传。16、17 日超出了，删掉。
	if got := names(up); !slices.Equal(got, []string{"20261220-030000", "20261219-030000", "20261218-030000"}) {
		t.Fatalf("要上传的不对：%v", got)
	}
	slices.Sort(del)
	if !slices.Equal(del, []string{Prefix + "20261216-030000" + Ext, Prefix + "20261217-030000" + Ext}) {
		t.Fatalf("要删除的不对：%v", del)
	}
	// 保留 0 份表示不删远端；本地全部补传。
	up, del = planSync(local, remote, 0)
	if len(up) != 3 || len(del) != 0 {
		t.Fatalf("keep=0：上传 %v，删除 %v", names(up), del)
	}
	// 本地比远端保留的还旧的那份不传（传了马上又要删）。
	up, del = planSync([]File{f("20261201-030000", 1)}, []File{f("20261219-030000", 1)}, 1)
	if len(up) != 0 || len(del) != 0 {
		t.Fatalf("太旧的本地备份：上传 %v，删除 %v", names(up), del)
	}
	// 同一秒的序号也按新旧排。
	up, _ = planSync([]File{f("20261220-030000", 1), f("20261220-030000-2", 1), f("20261220-030000-10", 1)}, nil, 2)
	if got := names(up); !slices.Equal(got, []string{"20261220-030000-10", "20261220-030000-2"}) {
		t.Fatalf("序号排序不对：%v", got)
	}
}

func waitIdle(t *testing.T, m *Manager) Status {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		st := m.Status()
		if !st.Running && (st.Remote == nil || !st.Remote.Loading) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatal("一直没结束")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestManagerRemote(t *testing.T) {
	ctx := context.Background()
	srv := s3test.New()
	defer srv.Close()
	m, now := newTestManager(t, 3)
	m.opt.Remote = &Remote{Client: srv.Client(), Prefix: "sunkenstar/backups/", Keep: 2}
	// 桶里别的东西不归我们管：别的前缀、子目录、不是备份包的文件。
	srv.Put("sunkenstar/other.txt", []byte("x"), time.Now())
	srv.Put("sunkenstar/backups/notes.txt", []byte("x"), time.Now())
	srv.Put("sunkenstar/backups/old/"+Prefix+"20200101-000000"+Ext, []byte("x"), time.Now())
	srv.Put("pics/"+Prefix+"20200101-000000"+Ext, []byte("x"), time.Now())

	st := waitIdle(t, m)
	if st.Remote == nil || !st.Remote.Loaded || len(st.Remote.Files) != 0 || st.Remote.Err != "" {
		t.Fatalf("还没备份时远端应该是空的：%+v", st.Remote)
	}
	if st.Remote.Name != "forum @ "+strings.TrimPrefix(srv.URL, "http://") || st.Remote.Keep != 2 {
		t.Fatalf("远端名称不对：%+v", st.Remote)
	}

	var names []string
	for range 3 {
		res, err := m.Backup(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, res.File)
		*now = now.Add(time.Second)
	}
	st = m.Status()
	if st.Remote.Last == nil || st.Remote.Last.Err != "" || st.Remote.Last.Uploaded != 1 || st.Remote.Last.Deleted != 1 {
		t.Fatalf("第三次备份应该传一个、删一个：%+v", st.Remote.Last)
	}
	want := []string{"sunkenstar/backups/" + names[1], "sunkenstar/backups/" + names[2]}
	all := append(append([]string{}, want...), "pics/"+Prefix+"20200101-000000"+Ext, "sunkenstar/backups/notes.txt", "sunkenstar/backups/old/"+Prefix+"20200101-000000"+Ext, "sunkenstar/other.txt")
	slices.Sort(all)
	if got := srv.Keys(); !slices.Equal(got, all) {
		t.Fatalf("远端应该只留最新两份，别的不动：%v", got)
	}
	local, _ := os.ReadFile(filepath.Join(m.Dir(), names[2]))
	if b, _ := srv.Object(want[1]); string(b) != string(local) {
		t.Fatal("传上去的内容和本地不一样")
	}
	if h := srv.Header(want[1]); h.Get("Content-Type") != "application/zstd" {
		t.Fatalf("类型不对：%v", h)
	}
	if len(st.Remote.Files) != 2 || st.Remote.Files[0].Name != names[2] {
		t.Fatalf("远端列表应该从新到旧：%+v", st.Remote.Files)
	}
	for _, f := range st.Files {
		if f.Remote != (f.Name != names[0]) {
			t.Errorf("%s 的已上传标记不对：%v", f.Name, f.Remote)
		}
	}

	// 上传失败：本地备份照样成功，记下失败原因，远端的旧备份不删。
	srv.SetFail("PUT", http.StatusServiceUnavailable)
	res, err := m.Backup(ctx, false)
	if err != nil || res.Err != "" {
		t.Fatalf("上传失败不影响本地备份：%v %+v", err, res)
	}
	names = append(names, res.File)
	*now = now.Add(time.Second)
	st = m.Status()
	if l := st.Remote.Last; l == nil || l.Step != "upload" || l.File != names[3] || !strings.Contains(l.Err, "503") || l.Pending != 1 || l.Deleted != 0 {
		t.Fatalf("应该记下上传失败：%+v", l)
	}
	if got := srv.Keys(); !slices.Contains(got, want[0]) {
		t.Fatalf("上传失败时不该删远端的旧备份：%v", got)
	}

	// 重新上传。
	srv.SetFail("PUT", 0)
	release := srv.Hold("PUT") // 停在上传这一步，不看机器快慢
	defer release()
	if err := m.StartSync(); err != nil {
		t.Fatal(err)
	}
	if err := m.StartSync(); !errors.Is(err, ErrBusy) {
		t.Fatalf("正在上传时应该是 ErrBusy：%v", err)
	}
	release()
	st = waitIdle(t, m)
	if l := st.Remote.Last; l.Err != "" || l.Uploaded != 1 || l.Deleted != 1 {
		t.Fatalf("重新上传应该传一个、删一个：%+v", l)
	}
	if len(st.Remote.Files) != 2 || st.Remote.Files[0].Name != names[3] || st.Remote.Files[1].Name != names[2] {
		t.Fatalf("远端应该是最新两份：%+v", st.Remote.Files)
	}

	// 读不到远端列表。
	srv.SetFail("GET /forum/?list", http.StatusForbidden)
	if _, err := m.Backup(ctx, false); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	st = m.Status()
	if l := st.Remote.Last; l.Step != "list" || !strings.Contains(l.Err, "403") || st.Remote.Err == "" || len(st.Remote.Files) != 2 {
		t.Fatalf("读不到列表时应该记下原因，保留上次的列表：%+v %+v", l, st.Remote)
	}
	srv.SetFail("GET /forum/?list", 0)

	// 从远端下载。
	r := m.opt.Remote
	rc, f, err := r.Open(ctx, "latest")
	if err != nil || f.Name != names[3] {
		t.Fatalf("latest 应该是远端最新的：%v %+v", err, f)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	local, _ = os.ReadFile(filepath.Join(m.Dir(), names[3]))
	if string(b) != string(local) || f.Size != int64(len(local)) {
		t.Fatal("下载下来的和本地的不一样")
	}
	if _, err := Restore(ctx, "sqlite", sqliteDSN(t), strings.NewReader(string(b)), RestoreOptions{}); err != nil {
		t.Fatalf("远端的备份应该能恢复：%v", err)
	}
	for _, bad := range []string{names[0], "notes.txt", "../x", "old/" + Prefix + "20200101-000000" + Ext} {
		if _, _, err := r.Open(ctx, bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("Open(%q) 应该是 ErrNotFound：%v", bad, err)
		}
	}
	empty := &Remote{Client: srv.Client(), Prefix: "nothing/"}
	if _, _, err := empty.Open(ctx, "latest"); err == nil || !strings.Contains(err.Error(), "还没有备份") {
		t.Fatalf("远端没有备份时：%v", err)
	}

	// 没设置远端。
	m2, _ := newTestManager(t, 0)
	if err := m2.StartSync(); !errors.Is(err, ErrNoRemote) {
		t.Fatalf("没设置远端时应该是 ErrNoRemote：%v", err)
	}
	if m2.Status().Remote != nil {
		t.Fatal("没设置远端时状态里不该有远端")
	}
}
