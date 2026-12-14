package backup

import (
	"context"
	"testing"
	"time"

	"sunkenstar/internal/s3/s3test"
)

// 在后台改了设置：保留几份、传到哪里马上换，不用重启。
func TestManagerConfigure(t *testing.T) {
	ctx := context.Background()
	m, now := newTestManager(t, 0)
	*now = time.Date(2026, 12, 20, AutoHour, 5, 0, 0, time.Local)
	if m.maybeAuto(ctx) {
		t.Fatal("保留 0 份就是不自动备份")
	}
	a, b := s3test.New(), s3test.New()
	defer a.Close()
	defer b.Close()
	to := func(s *s3test.Server) *Remote { return &Remote{Client: s.Client(), Prefix: "backups/", Keep: 5} }

	m.Configure(2, to(a))
	if !m.maybeAuto(ctx) {
		t.Fatal("打开以后，到了钟点该备份")
	}
	if n := len(a.Keys()); n != 1 {
		t.Fatalf("该传到新填的地方：%v", a.Keys())
	}
	if st := m.Status(); st.Keep != 2 || st.Remote == nil || st.Remote.Last == nil || len(st.Remote.Files) != 1 {
		t.Fatalf("状态：%+v %+v", st, st.Remote)
	}

	// 只改保留几份：以前读到的还算数。
	r := to(a)
	r.Keep = 9
	m.Configure(2, r)
	if st := m.Status(); st.Remote.Last == nil || len(st.Remote.Files) != 1 || st.Remote.Keep != 9 {
		t.Fatalf("只改份数：%+v", st.Remote)
	}

	// 换了地方：那边的列表重新读，上次的结果不算这边的。
	m.Configure(2, to(b))
	if st := waitRemote(t, m); st.Last != nil || len(st.Files) != 0 {
		t.Fatalf("换了地方：%+v", st)
	}
	m.Configure(2, nil)
	if st := m.Status(); st.Remote != nil {
		t.Fatalf("关掉以后：%+v", st.Remote)
	}
	if err := m.StartSync(); err != ErrNoRemote {
		t.Fatalf("关掉以后不能传：%v", err)
	}
	if len(b.Keys()) != 0 {
		t.Fatalf("没备份过，不该有东西：%v", b.Keys())
	}
}

// 正在传的时候换了地方：那一次照旧传完，结果不记在新的地方上。
func TestManagerConfigureWhileSyncing(t *testing.T) {
	m, _ := newTestManager(t, 3)
	a, b := s3test.New(), s3test.New()
	defer a.Close()
	defer b.Close()
	m.Configure(3, &Remote{Client: a.Client(), Prefix: "backups/"})
	release := a.Hold("PUT /forum/")
	defer release()
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for a.Count("PUT /forum/") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("一直没开始传")
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.Configure(3, &Remote{Client: b.Client(), Prefix: "backups/"})
	release()
	waitIdle(t, m)
	if len(a.Keys()) != 1 || len(b.Keys()) != 0 {
		t.Errorf("传到了：%v %v", a.Keys(), b.Keys())
	}
	if st := waitRemote(t, m); st.Last != nil || len(st.Files) != 0 {
		t.Errorf("原来那边的结果记到新的地方上了：%+v", st)
	}
}

// waitRemote 等远端的列表读完。
func waitRemote(t *testing.T, m *Manager) *RemoteStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if st := m.Status(); st.Remote != nil && !st.Remote.Loading {
			return st.Remote
		}
		if time.Now().After(deadline) {
			t.Fatal("远端的列表一直没读完")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 试一试地址和密钥：写一个小文件再删掉，什么都不留下。
func TestRemoteTry(t *testing.T) {
	ctx := context.Background()
	srv := s3test.New()
	defer srv.Close()
	r := &Remote{Client: srv.Client(), Prefix: "backups/"}
	if err := r.Try(ctx); err != nil || len(srv.Keys()) != 0 {
		t.Fatalf("%v %v", err, srv.Keys())
	}
	for _, step := range []string{"PUT /forum/", "GET /forum/?list", "DELETE /forum/"} {
		srv.SetFail(step, 403)
		if err := r.Try(ctx); err == nil {
			t.Errorf("%s 不行时该说出来", step)
		}
		srv.SetFail(step, 0)
	}
	r.Client.SecretKey = "wrong"
	if err := r.Try(ctx); err == nil {
		t.Error("密钥不对时该说出来")
	}
}
