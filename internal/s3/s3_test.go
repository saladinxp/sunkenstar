package s3_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/s3"
	"sunkenstar/internal/s3/s3test"
)

// TestSignVectors 用 AWS 文档里的签名示例，以及 botocore 算出来的几个带查询参数、特殊字符的例子核对签名。
func TestSignVectors(t *testing.T) {
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	const ak, sk = "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	for _, c := range []struct {
		name, method, url, body, hash string
		header                        map[string]string
		signed, sig                   string
	}{
		{"GET Object", "GET", "https://examplebucket.s3.amazonaws.com/test.txt", "", s3.EmptyHash,
			map[string]string{"Range": "bytes=0-9"},
			"host;range;x-amz-content-sha256;x-amz-date", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"PUT Object", "PUT", "https://examplebucket.s3.amazonaws.com/test$file.text", "Welcome to Amazon S3.", "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072",
			map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "X-Amz-Storage-Class": "REDUCED_REDUNDANCY"},
			"date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class", "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		{"GET Bucket（列表）", "GET", "https://examplebucket.s3.amazonaws.com/?prefix=J&max-keys=2", "", s3.EmptyHash, nil,
			"host;x-amz-content-sha256;x-amz-date", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
		{"GET Bucket lifecycle（没有值的参数）", "GET", "https://examplebucket.s3.amazonaws.com/?lifecycle", "", s3.EmptyHash, nil,
			"host;x-amz-content-sha256;x-amz-date", "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
		{"翻页令牌和前缀里的 / + = 空格", "GET", "https://r2.example.com/forum/?prefix=backups%2Fsun+star&list-type=2&continuation-token=1/ab%2B==", "", s3.EmptyHash, nil,
			"host;x-amz-content-sha256;x-amz-date", "585b794b11da838bda7877a6f56e1b65106caf14668580f8740fd5c2d6ae266b"},
		{"路径里的 +", "DELETE", "https://r2.example.com/forum/backups/sunkenstar-2026+1.tar.zst", "", s3.EmptyHash, nil,
			"host;x-amz-content-sha256;x-amz-date", "7a07c7f3a349e4546fb125a176a20082fe649502ef8a0b72dcbfb5a782dd6618"},
	} {
		req, _ := http.NewRequest(c.method, c.url, strings.NewReader(c.body))
		for k, v := range c.header {
			req.Header.Set(k, v)
		}
		s3.Sign(req, ak, sk, "us-east-1", c.hash, at)
		if got := req.Header.Get("Authorization"); !strings.HasSuffix(got, "SignedHeaders="+c.signed+", Signature="+c.sig) {
			t.Errorf("%s 签名不对：%s", c.name, got)
		}
	}
}

func TestClient(t *testing.T) {
	ctx := context.Background()
	srv := s3test.New()
	defer srv.Close()
	srv.PageSize = 2
	c := srv.Client()

	if err := c.PutBytes(ctx, "pics/a b+c.txt", []byte("hello"), http.Header{"Content-Type": {"text/plain"}}); err != nil {
		t.Fatal(err)
	}
	if b, ok := srv.Object("pics/a b+c.txt"); !ok || string(b) != "hello" {
		t.Fatalf("对象没存对：%q %v", b, ok)
	}
	if srv.Header("pics/a b+c.txt").Get("Content-Type") != "text/plain" {
		t.Fatal("没带上类型")
	}

	// 大一点的文件边读边传，签名里的 SHA-256 要和内容一致。
	dir := t.TempDir()
	big := strings.Repeat("沉星", 300000)
	p := filepath.Join(dir, "big.tar.zst")
	if err := os.WriteFile(p, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"backups/sunkenstar-1.tar.zst", "backups/sunkenstar-2.tar.zst", "backups/sunkenstar-3.tar.zst"} {
		if err := c.PutFile(ctx, k, p, nil); err != nil {
			t.Fatalf("PutFile %s：%v", k, err)
		}
	}
	if err := c.PutFile(ctx, "x", filepath.Join(dir, "missing"), nil); err == nil {
		t.Fatal("文件不存在时应该报错")
	}

	objs, err := c.List(ctx, "backups/")
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 3 || objs[0].Key != "backups/sunkenstar-1.tar.zst" || objs[2].Size != int64(len(big)) || objs[1].Modified.IsZero() {
		t.Fatalf("列表不对（要翻两页）：%+v", objs)
	}
	if objs, _ := c.List(ctx, "nothing/"); len(objs) != 0 {
		t.Fatalf("空前缀应该列出空的：%+v", objs)
	}

	// 只列一层：子目录里的不算，子目录本身也不会混进来。
	for _, k := range []string{"backups/a/1", "backups/a/2", "backups/uploads/2026/12/x.png", "backups/zzz"} {
		srv.Put(k, []byte("x"), time.Now())
	}
	objs, err = c.ListDir(ctx, "backups/")
	if err != nil || len(objs) != 4 || objs[0].Key != "backups/sunkenstar-1.tar.zst" || objs[3].Key != "backups/zzz" {
		t.Fatalf("只列一层的列表不对：%+v %v", objs, err)
	}
	pages, total := 0, 0
	stop := errors.New("够了")
	if err := c.Walk(ctx, "backups/", func(p []s3.Object) error { pages++; total += len(p); return nil }); err != nil || pages != 4 || total != 7 {
		t.Fatalf("一页页列：%d 页 %d 个 %v", pages, total, err)
	}
	if err := c.Walk(ctx, "backups/", func([]s3.Object) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("回调说停就该停：%v", err)
	}
	for _, k := range []string{"backups/a/1", "backups/a/2", "backups/uploads/2026/12/x.png", "backups/zzz"} {
		if err := c.Delete(ctx, k); err != nil {
			t.Fatal(err)
		}
	}

	rc, n, err := c.Get(ctx, "backups/sunkenstar-2.tar.zst")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != big || n != int64(len(big)) {
		t.Fatalf("下载的内容不对：%d 字节，报的大小 %d", len(b), n)
	}
	if _, _, err := c.Get(ctx, "backups/none"); !s3.NotFound(err) {
		t.Fatalf("对象不存在时应该是 NotFound：%v", err)
	}

	if err := c.Delete(ctx, "backups/sunkenstar-1.tar.zst"); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "backups/sunkenstar-1.tar.zst"); err != nil {
		t.Fatalf("删除不存在的对象也算成功：%v", err)
	}
	if ks := srv.Keys(); len(ks) != 3 || ks[0] != "backups/sunkenstar-2.tar.zst" {
		t.Fatalf("删除后剩下的不对：%v", ks)
	}

	// 密钥不对：错误里带上状态码和对象存储给的代码。
	bad := srv.Client()
	bad.SecretKey = "wrong"
	err = bad.PutBytes(ctx, "x", []byte("x"), nil)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
		t.Fatalf("签名不对时应该报 403 SignatureDoesNotMatch：%v", err)
	}
	other := srv.Client()
	other.Bucket = "other"
	if _, err := other.List(ctx, ""); !s3.NotFound(err) || !strings.Contains(err.Error(), "NoSuchBucket") {
		t.Fatalf("桶不存在：%v", err)
	}
	srv.SetFail("GET /forum/?list", http.StatusInternalServerError)
	if _, err := c.List(ctx, "backups/"); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("服务出错时应该报 500：%v", err)
	}
}

// 路径里有空格、问号、#、%、汉字时（前缀是站长自己填的），传上去、列出来、读回来都是同一个名字。
func TestOddKeys(t *testing.T) {
	srv := s3test.New()
	defer srv.Close()
	c := srv.Client()
	ctx := context.Background()
	for _, key := range []string{"我的 备份/a?b#c.zst", "100%/x+y&z=1.zst", "a%2Fb.zst"} {
		if err := c.PutBytes(ctx, key, []byte(key), nil); err != nil {
			t.Fatalf("%s：%v", key, err)
		}
		if b, ok := srv.Object(key); !ok || string(b) != key {
			t.Fatalf("%q 存成了别的名字：%q", key, srv.Keys())
		}
		rc, _, err := c.Get(ctx, key)
		if err != nil {
			t.Fatalf("%s：%v", key, err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		if string(b) != key {
			t.Fatalf("%q 读回来是 %q", key, b)
		}
		if err := c.Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if ks := srv.Keys(); len(ks) != 0 {
		t.Fatalf("没删干净：%q", ks)
	}
	if got := (&s3.Client{Endpoint: "https://e.com", Bucket: "b"}).ObjectURL("a b?c#d/汉"); got != "https://e.com/b/a%20b%3Fc%23d/%E6%B1%89" {
		t.Fatalf("地址没转义：%s", got)
	}
}

func TestURLs(t *testing.T) {
	aws := &s3.Client{Region: "us-west-2", Bucket: "b"}
	if aws.ObjectURL("k") != "https://b.s3.us-west-2.amazonaws.com/k" || aws.Name() != "b @ s3.us-west-2.amazonaws.com" {
		t.Fatalf("AWS 地址不对：%s %s", aws.ObjectURL("k"), aws.Name())
	}
	vh := &s3.Client{Endpoint: "https://oss.example.com/", VirtualHost: true, Bucket: "b"}
	if vh.ObjectURL("k") != "https://b.oss.example.com/k" {
		t.Fatalf("虚拟主机风格地址不对：%s", vh.ObjectURL("k"))
	}
	ps := &s3.Client{Endpoint: "https://acc.r2.cloudflarestorage.com", Bucket: "b"}
	if ps.ObjectURL("k") != "https://acc.r2.cloudflarestorage.com/b/k" || ps.Name() != "b @ acc.r2.cloudflarestorage.com" {
		t.Fatalf("路径风格地址不对：%s %s", ps.ObjectURL("k"), ps.Name())
	}
	if !ps.Same(&s3.Client{Endpoint: "https://acc.r2.cloudflarestorage.com/", Bucket: "b", AccessKey: "x"}) || ps.Same(&s3.Client{Endpoint: "https://acc.r2.cloudflarestorage.com", Bucket: "c"}) {
		t.Fatal("Same 判断不对")
	}
}
