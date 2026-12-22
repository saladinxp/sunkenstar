package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// 一条命令安装的脚本（deploy/install.sh）：从和 GitHub 一样的地址下载、核对，再把参数交给 sunkenstar install。
// 下载到的"程序"是一个只把参数打印出来的脚本，机器上什么都不会装。
func TestInstallScript(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("只在 Linux 上用")
	}
	for _, need := range []string{"sh", "curl", "tar", "sha256sum"} {
		if _, err := exec.LookPath(need); err != nil {
			t.Skip("没有 " + need)
		}
	}
	pkg := func(version string) []byte {
		body := "#!/bin/sh\n[ \"$1\" = version ] || echo \"" + version + " 参数：$*\"\n"
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		w := tar.NewWriter(z)
		for _, f := range [][2]string{{"README.md", "说明"}, {"sunkenstar", body}} {
			if err := w.WriteHeader(&tar.Header{Name: f[0], Mode: 0o755, Size: int64(len(f[1]))}); err != nil {
				t.Fatal(err)
			}
			w.Write([]byte(f[1]))
		}
		w.Close()
		z.Close()
		return b.Bytes()
	}
	files := map[string][]byte{}
	add := func(version string) {
		var sums strings.Builder
		for _, arch := range []string{"amd64", "arm64"} {
			name := "sunkenstar_" + version + "_linux_" + arch + ".tar.gz"
			files["/releases/download/v"+version+"/"+name] = pkg(version)
			fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(files["/releases/download/v"+version+"/"+name]), name)
		}
		files["/releases/download/v"+version+"/checksums.txt"] = []byte(sums.String())
	}
	add("0.9.0")
	add("0.9.1")
	files["/releases/latest/download/checksums.txt"] = files["/releases/download/v0.9.1/checksums.txt"]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, ok := files[r.URL.Path]; ok {
			w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	bin, tmp := t.TempDir(), t.TempDir()
	// 不用 root、也不用真的 systemd：id 说自己是 root，systemctl 有就行。
	for name, body := range map[string]string{"id": "echo 0", "systemctl": "exit 1"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("../../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	run := func(env []string, args ...string) (string, error) {
		cmd := exec.Command("sh", append([]string{"-s", "--"}, args...)...)
		cmd.Stdin = bytes.NewReader(script)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "TMPDIR="+tmp, "SUNKENSTAR_RELEASES="+srv.URL+"/releases/", "SUNKENSTAR_VERSION=", "SUNKENSTAR_LANG=", "NO_PROXY=*")
		cmd.Env = append(cmd.Env, env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := run(nil, "--domain", "forum.example.com")
	if err != nil || !strings.Contains(out, "0.9.1 参数：install --domain forum.example.com\n") {
		t.Fatalf("装最新的：%v\n%s", err, out)
	}
	for _, v := range []string{"v0.9.0", "0.9.0"} {
		if out, err = run([]string{"SUNKENSTAR_VERSION=" + v}); err != nil || !strings.Contains(out, "0.9.0 参数：install\n") {
			t.Fatalf("装指定的版本 %s：%v\n%s", v, err, out)
		}
	}
	if out, err = run([]string{"SUNKENSTAR_VERSION=v9.9.9"}); err == nil || !strings.Contains(out, "下载失败") {
		t.Fatalf("没有这个版本：%v\n%s", err, out)
	}
	// 英文：参数、环境变量都认，传给安装命令的时候只写一遍。
	for _, c := range []struct {
		env  []string
		args []string
		want string
	}{
		{nil, []string{"--lang", "en"}, "0.9.1 参数：install --lang en\n"},
		{nil, []string{"--port", "9000", "--lang=en"}, "0.9.1 参数：install --port 9000 --lang=en\n"},
		{[]string{"SUNKENSTAR_LANG=en"}, nil, "0.9.1 参数：install --lang en\n"},
		{[]string{"SUNKENSTAR_LANG=zh-CN"}, []string{"--lang", "en"}, "0.9.1 参数：install --lang en\n"},
	} {
		if out, err = run(c.env, c.args...); err != nil || !strings.Contains(out, c.want) || !strings.Contains(out, "Downloading SunkenStar v0.9.1") || strings.Contains(out, "下载") {
			t.Fatalf("英文 %v %v：%v\n%s", c.env, c.args, err, out)
		}
	}
	if out, err = run([]string{"SUNKENSTAR_VERSION=v9.9.9"}, "--lang", "en"); err == nil || !strings.Contains(out, "Download failed") {
		t.Fatalf("英文，没有这个版本：%v\n%s", err, out)
	}
	for _, arch := range []string{"amd64", "arm64"} { // 下载坏了
		files["/releases/download/v0.9.0/sunkenstar_0.9.0_linux_"+arch+".tar.gz"] = pkg("坏的")
	}
	if out, err = run([]string{"SUNKENSTAR_VERSION=v0.9.0"}); err == nil || !strings.Contains(out, "校验值对不上") || strings.Contains(out, "参数") {
		t.Fatalf("校验值对不上还装：%v\n%s", err, out)
	}
	// 用完的临时目录都删了。
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("留下了 %v", left)
	}
}
