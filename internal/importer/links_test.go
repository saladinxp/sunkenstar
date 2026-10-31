package importer

import (
	"net/url"
	"testing"
)

func TestParseOld(t *testing.T) {
	for _, tc := range []struct {
		kind, link string
		want       Target
		ok         bool
	}{
		{"discuz", "/forum.php?mod=viewthread&tid=12&extra=page%3D1&page=3", Target{Kind: "thread", ID: 12, Page: 3}, true},
		{"discuz", "/bbs/thread-12-2-1.html", Target{Kind: "thread", ID: 12, Page: 2}, true},
		{"discuz", "/forum.php?mod=redirect&goto=findpost&ptid=12&pid=345", Target{Kind: "post", ID: 345}, true},
		{"discuz", "/forum.php?mod=redirect&tid=12&goto=lastpost", Target{Kind: "thread", ID: 12}, true},
		{"discuz", "/forum.php?mod=forumdisplay&fid=2", Target{Kind: "board", ID: 2}, true},
		{"discuz", "/forum-2-1.html", Target{Kind: "board", ID: 2}, true},
		{"discuz", "/home.php?mod=space&uid=7&do=profile", Target{Kind: "user", ID: 7}, true},
		{"discuz", "/space-uid-7.html", Target{Kind: "user", ID: 7}, true},
		{"discuz", "/archiver/tid-12.html", Target{Kind: "thread", ID: 12}, true},
		{"discuz", "/archiver/?fid-2.html", Target{Kind: "board", ID: 2}, true},
		{"discuz", "/viewthread.php?tid=12", Target{Kind: "thread", ID: 12}, true},
		{"discuz", "/forum.php", Target{Kind: "home"}, true},
		{"discuz", "/forum.php?mod=viewthread&tid=abc", Target{}, false},
		{"discuz", "/forum.php?mod=viewthread&tid=-1", Target{}, false},
		{"discuz", "/home.php?mod=spacecp", Target{}, false},
		{"discuz", "/thread-12.html", Target{}, false},
		{"phpbb", "/viewtopic.php?f=2&t=12", Target{Kind: "thread", ID: 12}, true},
		{"phpbb", "/forum/viewtopic.php?t=12&start=20", Target{Kind: "thread", ID: 12, Floor: 21}, true},
		{"phpbb", "/viewtopic.php?p=345#p345", Target{Kind: "post", ID: 345}, true},
		{"phpbb", "/viewforum.php?f=2", Target{Kind: "board", ID: 2}, true},
		{"phpbb", "/memberlist.php?mode=viewprofile&u=7", Target{Kind: "user", ID: 7}, true},
		{"phpbb", "/memberlist.php?mode=team", Target{}, false},
		{"phpbb", "/forum.php?mod=viewthread&tid=12", Target{}, false},
		{"flarum", "/d/12", Target{Kind: "thread", ID: 12}, true},
		{"flarum", "/d/12-some-title/5", Target{Kind: "thread", ID: 12, Floor: 5}, true},
		{"flarum", "/d/12-%E4%B8%AD%E6%96%87", Target{Kind: "thread", ID: 12}, true},
		{"flarum", "/t/general", Target{Kind: "board", Name: "general"}, true},
		{"flarum", "/t/%E7%BB%BC%E5%90%88", Target{Kind: "board", Name: "综合"}, true},
		{"flarum", "/t/12", Target{}, false}, // 沉星自己的主题
		{"flarum", "/u/cat", Target{Kind: "user", Name: "cat"}, true},
		{"flarum", "/d/abc", Target{}, false},
		{"other", "/d/12", Target{}, false},
	} {
		u, err := url.Parse(tc.link)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := ParseOld(tc.kind, u)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s %s：%+v %v，应为 %+v %v", tc.kind, tc.link, got, ok, tc.want, tc.ok)
		}
	}
}

func TestIndexRewrite(t *testing.T) {
	base, _ := url.Parse("https://bbs.example.com/sub")
	x := &Index{Kind: "discuz", BaseURL: base, posts: map[int]postRef{40: {thread: 3, floor: 35}}, users: map[int]string{7: "阿 猫"},
		boards: map[int]string{2: "f2"}, threads: map[int]bool{3: true}, opt: &Options{}}
	for in, want := range map[string]string{
		"https://bbs.example.com/sub/thread-3-1-1.html":                "/t/3",
		"http://BBS.example.com/forum.php?mod=viewthread&tid=3&page=2": "/t/3#f11",
		"forum.php?mod=redirect&goto=findpost&pid=40&ptid=3":           "/t/3?page=2#f35",
		"forum-2-1.html":    "/b/f2",
		"space-uid-7.html":  "/u/%E9%98%BF%20%E7%8C%AB",
		"thread-4-1-1.html": "", // 没导入的主题
		"https://other.example.com/thread-3-1-1.html": "",
		"data/attachment/forum/a.png":                 "https://bbs.example.com/sub/data/attachment/forum/a.png",
		"/absolute/path":                              "",
		"mailto:a@example.com":                        "",
	} {
		if got := x.Rewrite(in); got != want {
			t.Errorf("Rewrite(%q) = %q，应为 %q", in, got, want)
		}
	}
	if got := x.OldURL("download/file.php?id=3"); got != "https://bbs.example.com/sub/download/file.php?id=3" {
		t.Errorf("OldURL：%q", got)
	}
}
