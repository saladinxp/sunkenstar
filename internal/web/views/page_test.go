package views

import "testing"

func TestBrandSplit(t *testing.T) {
	for _, c := range []struct{ in, head, tail string }{
		{"SunkenStar", "Sunken", "Star"},
		{"沉星", "沉", "星"},
		{"Sunken Star", "Sunken", " Star"},
		{"nova", "no", "va"},
		{"A", "", "A"},
	} {
		if h, tl := brandSplit(c.in); h != c.head || tl != c.tail {
			t.Errorf("brandSplit(%q) = %q, %q，应为 %q, %q", c.in, h, tl, c.head, c.tail)
		}
	}
}

func TestMeterClass(t *testing.T) {
	for _, c := range []struct {
		n, full int
		want    string
	}{
		{0, 10, "meter lv-0"}, {1, 10, "meter lv-1"}, {10, 10, "meter lv-10"}, {12, 10, "meter lv-10"}, {3, 0, "meter lv-0"},
	} {
		if got := meterClass(c.n, c.full); got != c.want {
			t.Errorf("meterClass(%d, %d) = %q，应为 %q", c.n, c.full, got, c.want)
		}
	}
}
