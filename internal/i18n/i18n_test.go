package i18n

import "testing"

// 两种语言的键必须一致，防止漏翻。
func TestCatalogsHaveSameKeys(t *testing.T) {
	for k := range zh {
		if _, ok := en[k]; !ok {
			t.Errorf("en missing %q", k)
		}
	}
	for k := range en {
		if _, ok := zh[k]; !ok {
			t.Errorf("zh missing %q", k)
		}
	}
}
