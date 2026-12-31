package views

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/i18n"
	"sunkenstar/internal/version"
)

const day = 24 * time.Hour

// 什么时候该换、说什么话、刻度上涂到哪。
func TestDatabaseNeed(t *testing.T) {
	ctx := context.Background()
	lite := DatabaseData{Posts: 145, Age: 400 * day, Recent: 126}
	pg := DatabaseData{Postgres: true, Same: true, Posts: 2_000_000, Age: 400 * day, Recent: 100_000}
	with := func(d DatabaseData, f func(*DatabaseData)) DatabaseData { f(&d); return d }
	for _, c := range []struct {
		what       string
		d          DatabaseData
		need, says string
		fill       string // 三段里涂了哪几段，标出名字的那一段大写
	}{
		{"小站", lite, "", "距离一百万条帖子尚远", "A.."},
		{"新开的站，算不出速度", with(lite, func(d *DatabaseData) { d.Age, d.Recent = 3*day, 90_000 }), "", "尚远", "A.."},
		{"没人发帖", with(lite, func(d *DatabaseData) { d.Posts, d.Recent = 999_999, 0 }), "", "尚远", "A.."},
		{"还要几年", with(lite, func(d *DatabaseData) { d.Posts, d.Recent = 100_000, 25_000 }), "", "大约还需 3 年达到一百万条帖子", "A.."},
		{"还要几个月", with(lite, func(d *DatabaseData) { d.Posts, d.Recent = 500_000, 50_000 }), "", "大约还需 10 个月达到一百万条帖子", "A.."},
		{"开了 10 天，按 10 天算", with(lite, func(d *DatabaseData) { d.Age, d.Posts, d.Recent = 10*day, 100_000, 100_000 }), "", "大约还需 3 个月", "A.."},
		{"快到了", with(lite, func(d *DatabaseData) { d.Posts, d.Recent = 950_000, 50_000 }), "", "可以开始准备", "A.."},
		{"差一层", with(lite, func(d *DatabaseData) { d.Posts = sqlitePosts - 1 }), "", "可以开始准备", "A.."},
		{"SQLite 到头了", with(lite, func(d *DatabaseData) { d.Posts = sqlitePosts }), "pg", "搜索会越来越慢", ".B."},
		{"SQLite 再大也是先换 PostgreSQL", with(lite, func(d *DatabaseData) { d.Posts, d.Busy = 80_000_000, 20 }), "pg", "搜索会越来越慢", ".B."},
		{"PostgreSQL 够用，四十年就不说几年了", pg, "", "距离五千万条帖子尚远", "aB."},
		{"小站忙，不怪数据库", with(pg, func(d *DatabaseData) { d.Busy = 24 }), "", "", "aB."},
		{"大站偶尔忙", with(pg, func(d *DatabaseData) { d.Posts, d.Busy = busyPosts, busyHours-1 }), "", "", "aB."},
		{"大站常忙", with(pg, func(d *DatabaseData) { d.Posts, d.Busy = busyPosts, busyHours }), "apart", "有 3 个小时负载过高", "..C"},
		{"五千万层", with(pg, func(d *DatabaseData) { d.Posts = onePosts }), "apart", "争用处理器和内存", "..C"},
		{"已经单独部署", with(pg, func(d *DatabaseData) { d.Same, d.Posts, d.Busy = false, 90_000_000, 24 }), "", "论坛和数据库已分开部署", "abC"},
	} {
		if got := c.d.Need(); got != c.need {
			t.Errorf("%s：该换成 %q，应该是 %q", c.what, got, c.need)
		}
		if got := c.d.says(ctx); !strings.Contains(got, c.says) {
			t.Errorf("%s：说的是 %q，应该有 %q", c.what, got, c.says)
		}
		fill := ""
		for i, z := range c.d.zones(ctx) {
			s := "."
			if z.Fill {
				s = string("abc"[i])
			}
			if z.Now {
				s = strings.ToUpper(s)
			}
			fill += s
		}
		if fill != c.fill {
			t.Errorf("%s：刻度涂成 %s，应该是 %s", c.what, fill, c.fill)
		}
	}
}

func TestDatabaseWords(t *testing.T) {
	ctx := context.Background()
	for n, want := range map[int]string{0: "0 条", 145: "145 条", 9_999: "9999 条", 10_000: "1 万条", 12_999: "1.2 万条", 1_500_145: "150 万条", 99_999_999: "9999.9 万条", 123_000_000: "1.2 亿条"} {
		if got := floors(ctx, n); got != want {
			t.Errorf("%d 层写成 %q，应该是 %q", n, got, want)
		}
	}
	en := i18n.WithLang(ctx, i18n.EN)
	for n, want := range map[int]string{145: "145", 12_800: "12.8K", 1_500_145: "1.5M", 123_000_000: "123M"} {
		if got := floors(en, n); got != want {
			t.Errorf("英文 %d 层写成 %q，应该是 %q", n, got, want)
		}
	}
	// 位置：一千层以内在最左边，一百万在中间，五千万在 78，十亿在最右边。样式里的分界要对得上。
	for n, want := range map[int]string{0: "dt-0 du-0", 1000: "dt-0 du-0", 1_000_000: "dt-5 du-0", 50_000_000: "dt-7 du-8", 1_000_000_000: "dt-10 du-0", 5_000_000_000: "dt-10 du-0"} {
		if got := (DatabaseData{Posts: n}).spot(); got != want {
			t.Errorf("%d 层在 %q，应该在 %q", n, got, want)
		}
	}
	for size, want := range map[int64]string{0: "只需几分钟", 1 << 30: "只需几分钟", 16 << 30 / 10: "大约需要 7 分钟", 20 << 30: "大约需要 80 分钟", 31 << 30: "大约需要 2 个小时"} {
		if got := (DatabaseData{Size: size}).moveTime(ctx); !strings.HasPrefix(got, want) {
			t.Errorf("%d 字节：%q，应该是 %q", size, got, want)
		}
	}
	for want, d := range map[string]DatabaseData{"SQLite · 1.0 MB": {Size: 1 << 20}, "PostgreSQL 17 · 2.0 GB": {Postgres: true, Version: "17", Size: 2 << 30}} {
		if got := d.Short(ctx); got != want {
			t.Errorf("概况上写的是 %q，应该是 %q", got, want)
		}
	}
}

// 刻度上每个位置都有样式。
func TestDatabaseSpotStyles(t *testing.T) {
	b, err := os.ReadFile("../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 11 {
		if c := ".dt-" + itoa(i) + " {"; !strings.Contains(string(b), c) {
			t.Errorf("app.css 里没有 %s", c)
		}
		if c := ".du-" + itoa(i) + " {"; i < 10 && !strings.Contains(string(b), c) {
			t.Errorf("app.css 里没有 %s", c)
		}
	}
}

// "看完整教程"指到的那一节真的在。
func TestBigSiteDoc(t *testing.T) {
	link := BigSiteDoc(context.Background())
	_, frag, _ := strings.Cut(link, "#")
	if !strings.HasPrefix(link, version.Repo+"#") {
		t.Fatalf("中文的教程在 README：%s", link)
	}
	has := func(file, heading string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("../../..", file))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "\n## "+heading+"\n") {
			t.Errorf("%s 里没有 %q 这一节", file, heading)
		}
	}
	has("README.md", frag)
	has("README.en.md", "Large forums")
	if en := BigSiteDoc(i18n.WithLang(context.Background(), i18n.EN)); !strings.HasSuffix(en, "/README.en.md#large-forums") {
		t.Errorf("英文的教程：%s", en)
	}
}
