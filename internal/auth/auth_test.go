package auth

import (
	"testing"
)

func TestPassword(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := VerifyPassword("correct horse", h); err != nil || !ok {
		t.Fatalf("correct password rejected: %v", err)
	}
	if ok, _ := VerifyPassword("wrong", h); ok {
		t.Fatal("wrong password accepted")
	}
	h2, _ := HashPassword("correct horse")
	if h == h2 {
		t.Fatal("hashes should be salted")
	}
}

func TestToken(t *testing.T) {
	a, _ := NewToken()
	b, _ := NewToken()
	if a == b || len(a) < 40 {
		t.Fatalf("bad tokens %q %q", a, b)
	}
	if HashToken(a) == a || len(HashToken(a)) != 64 {
		t.Fatal("bad token hash")
	}
}

// 这些哈希是用 PHP 生成的：password_hash、md5(md5(密码).盐)，phpass 那个是照 phpBB 3.0 的写法算的
// （第一个是 phpass 自带的测试数据）。
func TestLegacyPasswords(t *testing.T) {
	const pw = "旧密码 pass1"
	for name, h := range map[string]string{
		"bcrypt":   "$2y$04$wPyWGTghbYxeW/Gtd0QgGe95sTmcyjS9ijSRtybtgD98sH7QZVrm.",
		"argon2id": "$argon2id$v=19$m=1024,t=2,p=1$cFVCR3pVdkVoQzRpd0dUUw$w/Z1Zg02Q3v2D3Ay/6u0vYewD5k7EZAQqjWx+Dk96j4",
		"argon2i":  "$argon2i$v=19$m=1024,t=2,p=1$cmIzSEhxN1IwVExtODI0RA$+rfnulGn2NaKKMle7JbfebKpuZBKmYlzw6FuPSpInGI",
		"phpass":   "$H$9abcdefgh772Aq0sdTC.Kgv5MEvZdY1",
		"discuz":   DiscuzHash("4dd419ae72eaeb121cd03c4160d714bf", "a1B2c3"),
		"md5":      "991a60c280005acb96447d08c9dc40d2",
		"md5 大写":   "991A60C280005ACB96447D08C9DC40D2",
		"phpBB 转换": "$CP$991a60c280005acb96447d08c9dc40d2",
	} {
		if ok, err := VerifyPassword(pw, h); err != nil || !ok {
			t.Errorf("%s：对的密码没通过：%v", name, err)
		}
		if ok, _ := VerifyPassword("旧密码 pass2", h); ok {
			t.Errorf("%s：错的密码通过了", name)
		}
		if !NeedsRehash(h) {
			t.Errorf("%s：旧哈希应该换掉", name)
		}
		if !Supported(h) {
			t.Errorf("%s：应该认得", name)
		}
	}
	if ok, err := VerifyPassword("test12345", "$P$9IQRaTwmfeRo7ud9Fh4E2PdI0S3r.L0"); err != nil || !ok {
		t.Errorf("phpass 自带的测试数据没通过：%v", err)
	}
	for _, h := range []string{"", "plain", "$CP$$CP$991a60c280005acb96447d08c9dc40d2", "$dz$salt$nothex", "$H$short",
		// 参数离谱的：不算，导入时也当作导不过来
		"$argon2id$v=19$m=99999999,t=2,p=1$cFVCR3pVdkVoQzRpd0dUUw$w/Z1Zg02Q3v2D3Ay/6u0vYewD5k7EZAQqjWx+Dk96j4",
		"$argon2id$v=19$m=262145,t=2,p=1$cFVCR3pVdkVoQzRpd0dUUw$w/Z1Zg02Q3v2D3Ay/6u0vYewD5k7EZAQqjWx+Dk96j4",
		"$argon2i$v=19$m=1024,t=17,p=1$cmIzSEhxN1IwVExtODI0RA$+rfnulGn2NaKKMle7JbfebKpuZBKmYlzw6FuPSpInGI",
		"$P$TIQRaTwmfeRo7ud9Fh4E2PdI0S3r.L0", "$H$JIQRaTwmfeRo7ud9Fh4E2PdI0S3r.L0",
		"$2y$16$wPyWGTghbYxeW/Gtd0QgGe95sTmcyjS9ijSRtybtgD98sH7QZVrm.",
		"$2y$31$wPyWGTghbYxeW/Gtd0QgGe95sTmcyjS9ijSRtybtgD98sH7QZVrm."} {
		if ok, err := VerifyPassword(pw, h); ok || err == nil {
			t.Errorf("%q 应该报格式不对：%v %v", h, ok, err)
		}
		if Supported(h) {
			t.Errorf("%q 不该认得", h)
		}
	}
	h, _ := HashPassword(pw)
	if NeedsRehash(h) {
		t.Error("自己的哈希不用换")
	}
}
