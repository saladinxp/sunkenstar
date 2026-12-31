package views

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// 填 0、没填、填错的，图上都画成不限制。
func TestPaceOff(t *testing.T) {
	for _, c := range []struct {
		v    map[string]string
		want string
	}{
		{map[string]string{"wait": "10", "gap": "30", "threads": "5", "replies": "50", "edit": "60"}, ""},
		{map[string]string{"wait": "0", "gap": "30", "threads": "", "replies": "-1", "edit": "x"}, "no-wait no-threads no-replies no-edit"},
	} {
		if got := (NumbersData{Values: c.v}).paceOff(); got != c.want {
			t.Errorf("%v：%q，应该是 %q", c.v, got, c.want)
		}
	}
}

// 排着的小人点得到的是单选框，别的（1、大过 8 的、填错的）算自己填的，原样放回去。
func TestMorePeople(t *testing.T) {
	for v, more := range map[string]bool{"0": false, "2": false, "8": false, "9": true, "100": true, "1": true, "101": true, "": true, "abc": true} {
		d := NumbersData{Values: map[string]string{"people": v}}
		if d.morePeople() != more {
			t.Errorf("%q：morePeople = %v", v, !more)
		}
		want := "10"
		if more {
			want = v
		}
		if got := d.typedPeople(more); got != want {
			t.Errorf("%q：框里是 %q，应该是 %q", v, got, want)
		}
	}
}

// 图上站几个人写在样式里，小人的个数改了要一起改：最多的那个不用藏，少的每种一条。
func TestReportHideCrew(t *testing.T) {
	css, err := os.ReadFile("../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for n := 2; n < maxHeads; n++ {
		if want := `.rh:has([value="` + strconv.Itoa(n) + `"]:checked) .rh-crew > :nth-child(n+` + strconv.Itoa(n+1) + `)`; !strings.Contains(string(css), want) {
			t.Errorf("app.css 里没有 %s", want)
		}
	}
}
