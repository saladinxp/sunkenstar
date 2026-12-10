package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"sunkenstar"
	"sunkenstar/internal/config"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web"
)

// 装好以后各样东西的位置。程序目录属于服务用户，这样后台才能在线升级。
const (
	serviceUser = "sunkenstar"
	appDir      = "/opt/sunkenstar"
	confDir     = "/etc/sunkenstar"
	envFile     = confDir + "/sunkenstar.env"
	stateDir    = "/var/lib/sunkenstar"
	unitFile    = "/etc/systemd/system/sunkenstar.service"
	binLink     = "/usr/local/bin/sunkenstar"
)

// installCmd 把自己装成 systemd 服务：建系统用户、放好程序、第一次安装时生成配置、启动，最后打印安装向导的地址。
// 装过的再运行一次就是手动升级：换掉程序并重启，配置和数据不动。
func installCmd(args []string) error {
	fs := flag.NewFlagSet("sunkenstar install", flag.ContinueOnError)
	domain := fs.String("domain", "", "论坛的域名，比如 forum.example.com；装在子路径下写成 example.com/forum。也可以以后在安装向导里填")
	port := fs.Int("port", 8080, "论坛在本机监听的端口，再由 Nginx 或 Caddy 转发过来")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("不认识的参数 %q，运行 sunkenstar install -h 查看用法", fs.Arg(0))
	}
	if *port < 1 || *port > 65535 {
		return fmt.Errorf("端口不对：%d", *port)
	}
	var base string
	if *domain != "" {
		var err error
		if base, err = baseFromDomain(*domain); err != nil {
			return err
		}
	}
	if runtime.GOOS != "linux" {
		return errors.New("install 只能在 Linux 上用；别的系统直接运行 sunkenstar serve 试用")
	}
	if os.Geteuid() != 0 {
		return errors.New("要用 root 运行：sudo ./sunkenstar install")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("这台机器没有 systemd，请改用 Docker 或面板安装")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}

	if _, err := user.Lookup(serviceUser); err != nil {
		if err := runCmd("useradd", "--system", "--home-dir", stateDir, "--shell", "/usr/sbin/nologin", serviceUser); err != nil {
			return fmt.Errorf("建系统用户 %s：%w", serviceUser, err)
		}
	}
	u, err := user.Lookup(serviceUser)
	if err != nil {
		return err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return err
	}

	if err := makeDir(appDir, 0o755, uid, gid); err != nil {
		return err
	}
	app := filepath.Join(appDir, "sunkenstar")
	if self != app {
		if err := putFile(app, 0o755, uid, gid, func(w io.Writer) error {
			f, err := os.Open(self)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(w, f)
			return err
		}); err != nil {
			return fmt.Errorf("放程序文件：%w", err)
		}
	}
	if err := link(app, binLink); err != nil {
		return err
	}

	if err := makeDir(confDir, 0o750, 0, gid); err != nil {
		return err
	}
	fresh := false
	if _, err := os.Stat(envFile); errors.Is(err, os.ErrNotExist) {
		fresh = true
		if err := putFile(envFile, 0o640, 0, gid, func(w io.Writer) error {
			_, err := io.WriteString(w, firstEnv(sunkenstar.EnvExample, *port, base))
			return err
		}); err != nil {
			return fmt.Errorf("写配置文件：%w", err)
		}
	} else if err != nil {
		return err
	}
	if err := putFile(unitFile, 0o644, 0, 0, func(w io.Writer) error {
		_, err := io.WriteString(w, sunkenstar.ServiceUnit)
		return err
	}); err != nil {
		return fmt.Errorf("写服务配置：%w", err)
	}
	env, err := readEnv(envFile)
	if err != nil {
		return err
	}
	addr := env["SUNKENSTAR_ADDR"]
	if addr == "" {
		addr = ":8080"
	}
	// 端口被别的程序（比如 Docker 里的另一份沉星）占着时先说清楚，不然下面看它答话就以为装好了。
	if runCmd("systemctl", "is-active", "--quiet", "sunkenstar") != nil {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("%s 用不了，可能被别的程序占着（%w）。改 %s 里的 SUNKENSTAR_ADDR 换一个端口，再运行一次", addr, err, envFile)
		}
		l.Close()
	}
	for _, a := range [][]string{{"daemon-reload"}, {"enable", "--quiet", "sunkenstar"}, {"restart", "sunkenstar"}} {
		if err := runCmd("systemctl", a...); err != nil {
			return err
		}
	}

	if !fresh && *domain != "" && env["SUNKENSTAR_BASE_URL"] != base {
		fmt.Printf("以前装过，配置没有动。要换域名，改 %s 里的 SUNKENSTAR_BASE_URL 再运行 systemctl restart sunkenstar。\n", envFile)
	}
	if err := waitHealthy(addr, 30*time.Second); err != nil {
		return fmt.Errorf("服务装好了，但是没有起来（%w）。看日志：journalctl -u sunkenstar -n 50", err)
	}
	fmt.Printf("沉星 %s 已经在运行，开机会自动启动。\n", version.Version)
	data := env["SUNKENSTAR_DATA_DIR"]
	if data == "" {
		data = "data"
	}
	if !filepath.IsAbs(data) {
		data = filepath.Join(stateDir, data) // 服务的工作目录
	}
	code, err := os.ReadFile(filepath.Join(data, web.SetupCodeFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil // 早就装好了，这次是升级
	}
	if err != nil {
		return err
	}
	printNext(env["SUNKENSTAR_BASE_URL"], addr, strings.TrimSpace(string(code)))
	return nil
}

// printNext 告诉站长接下来做什么：反向代理怎么写、打开哪个地址。
func printNext(base, addr, code string) {
	target := strings.TrimPrefix(web.SetupURL(&config.Config{Addr: addr}, ""), "http://")
	target = strings.TrimSuffix(target, "/setup?code=")
	host, path := "你的域名", ""
	if base != "" {
		host, path, _ = strings.Cut(strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://"), "/")
	}
	fmt.Printf("\n还差两步：\n\n1. 把域名转发到 %s。装了 Caddy 的话，把下面几行加进 /etc/caddy/Caddyfile，再运行 systemctl reload caddy，证书会自动申请：\n\n", target)
	if path == "" {
		fmt.Printf("   %s {\n   \treverse_proxy %s\n   }\n", host, target)
	} else {
		fmt.Printf("   %s {\n   \tredir /%s /%s/\n   \thandle /%s/* {\n   \t\treverse_proxy %s\n   \t}\n   }\n", host, path, path, path, target)
	}
	fmt.Print("\n   用 Nginx 或者面板的，看 README 的\"安装\"一节。\n")
	if base == "" {
		base = "https://" + host
	}
	fmt.Printf("\n2. 打开 %s/setup?code=%s ，填站名和管理员账号。\n   安装码：%s\n", base, code, code)
}

// baseFromDomain 把域名变成对外地址：没写协议的算 https。
func baseFromDomain(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	base, err := config.ParseBaseURL(s)
	if err != nil {
		return "", fmt.Errorf("域名不对：%w", err)
	}
	return base, nil
}

// firstEnv 照配置示例生成第一份配置：只监听本机，数据放在 /var/lib/sunkenstar，别的留空，在安装向导里填。
func firstEnv(example string, port int, base string) string {
	for k, v := range map[string]string{
		"SUNKENSTAR_ADDR":     "127.0.0.1:" + strconv.Itoa(port),
		"SUNKENSTAR_DATA_DIR": stateDir,
		"SUNKENSTAR_BASE_URL": base,
	} {
		example = regexp.MustCompile(`(?m)^`+k+`=.*$`).ReplaceAllLiteralString(example, k+"="+v)
	}
	return example
}

// readEnv 读 systemd 的 EnvironmentFile：一行一个 名字=值，# 开头的是说明，值可以带引号。
func readEnv(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		if !ok || line[0] == '#' || line[0] == ';' {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		env[strings.TrimSpace(k)] = v
	}
	return env, nil
}

func makeDir(path string, mode os.FileMode, uid, gid int) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	if err := os.Chmod(path, mode); err != nil { // MkdirAll 会受 umask 影响
		return err
	}
	return os.Chown(path, uid, gid)
}

// putFile 先写到旁边的临时文件再换上去：正在运行的程序不能直接覆盖，写到一半断了也不会留下半个文件。
func putFile(path string, mode os.FileMode, uid, gid int, write func(io.Writer) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // 换上去以后这个名字就没了
	err = write(f)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Chown(uid, gid)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// link 让 name 指向 target。以前的版本把程序直接放在这里，换成链接。
func link(target, name string) error {
	if have, err := os.Readlink(name); err == nil && have == target {
		return nil
	}
	if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Symlink(target, name)
}

func waitHealthy(addr string, limit time.Duration) error {
	end := time.Now().Add(limit)
	for {
		err := checkHealth(addr)
		if err == nil || time.Now().After(end) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func runCmd(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s：%w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
