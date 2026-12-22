package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strings"

	"sunkenstar/internal/say"
	"sunkenstar/internal/theme"
)

// 静态资源打包进程序，部署时只有一个文件。
//
//go:embed static
var staticFS embed.FS

type assets struct {
	fs     fs.FS
	hashes map[string]string
}

// loadAssets 给每个文件算一个内容哈希，用作地址里的版本号：文件变了地址就变，浏览器可以放心长期缓存。
func loadAssets() (*assets, error) {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	a := &assets{fs: sub, hashes: map[string]string{}}
	err = fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(sub, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		a.hashes[path] = hex.EncodeToString(sum[:5])
		return nil
	})
	return a, err
}

func (a *assets) url(name string) string {
	if h, ok := a.hashes[name]; ok {
		return "/static/" + name + "?v=" + h
	}
	return "/static/" + name
}

// colors 从 app.css 里读出自带的几套配色白天的颜色，再带上默认配色的站标：邮件和标签上的小图标用（见 look.go）。
func (a *assets) colors() (map[string]theme.Light, string, error) {
	css, err := fs.ReadFile(a.fs, "app.css")
	if err != nil {
		return nil, "", err
	}
	icon, err := fs.ReadFile(a.fs, "favicon.svg")
	if err != nil {
		return nil, "", err
	}
	lights := map[string]theme.Light{}
	for _, name := range theme.Names {
		l, ok := theme.ParseLight(string(css), name)
		if !ok {
			return nil, "", say.Errorf("app.css 里配色 %s 不全", name)
		}
		lights[name] = l
	}
	return lights, string(icon), nil
}

func (a *assets) handler() http.Handler {
	files := http.FileServerFS(a.fs)
	return http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "" || strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r) // 不列目录
			return
		}
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		if !a.sendGzipped(w, r) {
			files.ServeHTTP(w, r)
		}
	}))
}
