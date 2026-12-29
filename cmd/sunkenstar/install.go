package main

import (
	"bufio"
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
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/say"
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
// 在终端里运行时先问域名，再问要不要顺便装好 Caddy（见 caddy.go）；不是终端（脚本里）就什么都不问。
// 装过的再运行一次就是手动升级：换掉程序并重启，配置和数据不动。还没过安装向导的不算装过，照样问，域名填错了重来一次就行。
func installCmd(args []string) error {
	if config.PeekLang(args) == "" {
		say.Use(installedLang())
	}
	fs := flag.NewFlagSet("sunkenstar install", flag.ContinueOnError)
	domain := fs.String("domain", "", say.T("论坛的域名，比如 forum.example.com；装在子路径下写成 example.com/forum。不写的话在终端里会问，也可以以后在安装向导里填"))
	port := fs.Int("port", 8080, say.T("论坛在本机监听的端口，再由 Nginx 或 Caddy 转发过来"))
	lang := fs.String("lang", os.Getenv("SUNKENSTAR_LANG"), say.T("用哪种语言：zh-CN、zh-TW 或 en。这里的提示、论坛的默认语言和日志都用它，论坛的语言以后能在后台改"))
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return say.Errorf("不认识的参数 %q，运行 sunkenstar install -h 查看用法", fs.Arg(0))
	}
	if *port < 1 || *port > 65535 {
		return say.Errorf("端口不对：%d", *port)
	}
	if *lang != "" && !i18n.Valid(*lang) {
		return say.Errorf("不支持的语言 %q（可选 zh-CN、zh-TW 或 en）", *lang)
	}
	var base string
	if *domain != "" {
		var err error
		if base, err = baseFromDomain(*domain); err != nil {
			return err
		}
	}
	if runtime.GOOS != "linux" {
		return say.New("install 只能在 Linux 上用；别的系统直接运行 sunkenstar serve 试用")
	}
	if os.Geteuid() != 0 {
		return say.New("要用 root 运行：sudo ./sunkenstar install")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return say.New("这台机器没有 systemd，请改用 Docker 或面板安装")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}

	// 要问的都在动手以前问完，后面不用守着。
	have, err := readEnv(envFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	setup := have == nil // 还没过安装向导
	if !setup {
		_, err := os.Stat(setupCodePath(have))
		setup = err == nil
	}
	useCaddy := false
	if ask := bufio.NewReader(os.Stdin); setup && isTerminal(os.Stdin) {
		if *domain == "" {
			if base, err = askDomain(ask, os.Stdout, have["SUNKENSTAR_BASE_URL"]); err != nil {
				return err
			}
		}
		if ok, why := canCaddy(base); ok {
			useCaddy = askYes(ask, os.Stdout, say.T("要不要顺便装好 Caddy？它把域名转发给论坛，自动申请和续期 HTTPS 证书"))
		} else if why != "" {
			fmt.Println(why)
		}
		fmt.Println()
	}

	if _, err := user.Lookup(serviceUser); err != nil {
		if err := runCmd("useradd", "--system", "--home-dir", stateDir, "--shell", "/usr/sbin/nologin", serviceUser); err != nil {
			return say.Errorf("建系统用户 %s：%w", serviceUser, err)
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
			return say.Errorf("放程序文件：%w", err)
		}
	}
	if err := link(app, binLink); err != nil {
		return err
	}

	if err := makeDir(confDir, 0o750, 0, gid); err != nil {
		return err
	}
	if _, err := os.Stat(envFile); errors.Is(err, os.ErrNotExist) {
		if err := putFile(envFile, 0o640, 0, gid, func(w io.Writer) error {
			example := sunkenstar.EnvExample
			if say.English() {
				example = sunkenstar.EnvExampleEN
			}
			_, err := io.WriteString(w, firstEnv(example, *port, base))
			return err
		}); err != nil {
			return say.Errorf("写配置文件：%w", err)
		}
	} else if err != nil {
		return err
	} else if setup && base != "" && base != have["SUNKENSTAR_BASE_URL"] {
		b, err := os.ReadFile(envFile)
		if err != nil {
			return err
		}
		if err := putFile(envFile, 0o640, 0, gid, func(w io.Writer) error {
			_, err := io.WriteString(w, setEnv(string(b), "SUNKENSTAR_BASE_URL", base))
			return err
		}); err != nil {
			return say.Errorf("改配置文件：%w", err)
		}
	}
	if err := putFile(unitFile, 0o644, 0, 0, func(w io.Writer) error {
		_, err := io.WriteString(w, sunkenstar.ServiceUnit)
		return err
	}); err != nil {
		return say.Errorf("写服务配置：%w", err)
	}
	env, err := readEnv(envFile)
	if err != nil {
		return err
	}
	// 语言写进数据目录里的 config.env，不写进上面那份：那里写死的在安装向导和后台都改不了。
	if setup && *lang != "" && env["SUNKENSTAR_LANG"] == "" {
		if err := makeDir(dataDir(env), 0o750, uid, gid); err != nil {
			return err
		}
		path := filepath.Join(dataDir(env), config.FileName)
		if err := config.SaveFile(path, []config.Setting{{Key: config.KeyLang, Value: *lang}}); err != nil {
			return err
		}
		if err := os.Chown(path, uid, gid); err != nil {
			return err
		}
	}
	addr := env["SUNKENSTAR_ADDR"]
	if addr == "" {
		addr = ":8080"
	}
	// 端口被别的程序（比如 Docker 里的另一份沉星）占着时先说清楚，不然下面看它答话就以为装好了。
	if runCmd("systemctl", "is-active", "--quiet", "sunkenstar") != nil {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return say.Errorf("%s 用不了，可能被别的程序占着（%w）。改 %s 里的 SUNKENSTAR_ADDR 换一个端口，再运行一次", addr, err, envFile)
		}
		l.Close()
	}
	for _, a := range [][]string{{"daemon-reload"}, {"enable", "--quiet", "sunkenstar"}, {"restart", "sunkenstar"}} {
		if err := runCmd("systemctl", a...); err != nil {
			return err
		}
	}

	if !setup && *domain != "" && env["SUNKENSTAR_BASE_URL"] != base {
		say.Printf("以前装过，配置没有动。要换域名，改 %s 里的 SUNKENSTAR_BASE_URL 再运行 systemctl restart sunkenstar。\n", envFile)
	}
	if err := waitHealthy(addr, 30*time.Second); err != nil {
		return say.Errorf("服务装好了，但是没有起来（%w）。看日志：journalctl -u sunkenstar -n 50", err)
	}
	say.Printf("沉星 %s 已经在运行，开机会自动启动。\n", version.Version)
	code, err := os.ReadFile(setupCodePath(env))
	if errors.Is(err, os.ErrNotExist) {
		return nil // 早就装好了，这次是升级
	}
	if err != nil {
		return err
	}
	base = env["SUNKENSTAR_BASE_URL"]
	target := strings.TrimPrefix(web.SetupURL(&config.Config{Addr: addr}, ""), "http://")
	target = strings.TrimSuffix(target, "/setup?code=")
	forwarded := false
	if useCaddy {
		if err := setupCaddy(os.Stdout, have["SUNKENSTAR_BASE_URL"], base, target); err != nil {
			say.Printf("\nCaddy 没弄好，论坛本身不受影响：%v\n", err)
		} else {
			forwarded = true
		}
	}
	printNext(os.Stdout, base, target, strings.TrimSpace(string(code)), forwarded)
	return nil
}

// setupCodePath 是安装码文件的位置。过了安装向导它就没了。
func setupCodePath(env map[string]string) string {
	return filepath.Join(dataDir(env), web.SetupCodeFile)
}

// installedLang 是已经装好的论坛用的语言，没装过、没设过时为空。
func installedLang() string {
	env, err := readEnv(envFile)
	if err != nil {
		return ""
	}
	if l := env["SUNKENSTAR_LANG"]; l != "" {
		return l
	}
	return config.PeekLang([]string{"--data-dir", dataDir(env), "--config", env["SUNKENSTAR_CONFIG"]})
}

// dataDir 是论坛的数据目录。
func dataDir(env map[string]string) string {
	data := env["SUNKENSTAR_DATA_DIR"]
	if data == "" {
		data = "data"
	}
	if !filepath.IsAbs(data) {
		data = filepath.Join(stateDir, data) // 服务的工作目录
	}
	return data
}

// askDomain 问论坛的域名，直接回车是 cur（没有时是以后再填）。填错了说一声再问。
func askDomain(in *bufio.Reader, out io.Writer, cur string) (string, error) {
	for {
		if cur != "" {
			say.Fprintf(out, "论坛的域名（直接回车还用 %s）：", cur)
		} else {
			say.Fprint(out, "论坛的域名，比如 forum.example.com（还没有就直接回车，以后再填）：")
		}
		line, err := in.ReadString('\n')
		if line = strings.TrimSpace(line); line == "" {
			if err != nil {
				fmt.Fprintln(out)
			}
			return cur, nil
		}
		// 网址常常是从别处复制来的，带着 http://；公网的域名都用 https。
		if s, ok := strings.CutPrefix(line, "http://"); ok && caddyHost("https://"+s) != "" {
			line = s
		}
		base, bad := baseFromDomain(line)
		if bad == nil && !strings.ContainsAny(line, ".:") { // 多半是按错了，比如在这里就答了 y；内网的名字写成 http://nas 也行
			bad = say.New("域名要写全，像 forum.example.com 这样")
		}
		if bad == nil {
			return base, nil
		}
		if err != nil { // 没有下一行了
			return "", bad
		}
		say.Fprintf(out, "%v，再填一次。\n", bad)
	}
}

// askYes 问要不要，直接回车是要。
func askYes(in *bufio.Reader, out io.Writer, q string) bool {
	for {
		fmt.Fprintf(out, "%s [Y/n] ", q)
		line, err := in.ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes", "是", "要":
			return true
		case "n", "no", "否", "不", "不要":
			return false
		case "":
			return err == nil // 没有输入了（按了 Ctrl+D）不算答应
		}
		if err != nil {
			return false
		}
	}
}

// printNext 告诉站长接下来做什么：反向代理怎么写（已经弄好的不说）、打开哪个地址。
func printNext(w io.Writer, base, target, code string, forwarded bool) {
	open := base
	if open == "" {
		open = "https://" + say.T("你的域名")
	}
	if forwarded {
		say.Fprintf(w, "\n还差一步：用浏览器打开 %s/setup?code=%s ，填站名和管理员账号。\n安装码：%s（装好之前别给别人看）\n", open, code, code)
		return
	}
	say.Fprintf(w, "\n还差两步：\n\n1. 把域名转发到 %s。装了 Caddy 的话，把下面几行加进 %s，再运行 systemctl reload caddy，证书会自动申请：\n\n", target, caddyfile)
	for line := range strings.Lines(caddyBlock(base, target)) {
		fmt.Fprint(w, "   "+line)
	}
	say.Fprint(w, "\n   用 Nginx 或者面板的，看 README 的\"安装\"一节。\n")
	say.Fprintf(w, "\n2. 打开 %s/setup?code=%s ，填站名和管理员账号。\n   安装码：%s（装好之前别给别人看）\n", open, code, code)
}

// baseFromDomain 把域名变成对外地址：没写协议的算 https。
func baseFromDomain(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	base, err := config.ParseBaseURL(s)
	if err != nil {
		return "", say.Errorf("域名不对：%w", err)
	}
	return base, nil
}

// firstEnv 照配置示例生成第一份配置：只监听本机，数据放在 /var/lib/sunkenstar，别的留空，在安装向导里填。
func firstEnv(example string, port int, base string) string {
	example = setEnv(example, "SUNKENSTAR_ADDR", "127.0.0.1:"+strconv.Itoa(port))
	example = setEnv(example, "SUNKENSTAR_DATA_DIR", stateDir)
	return setEnv(example, "SUNKENSTAR_BASE_URL", base)
}

// setEnv 把配置文件里 k 那一行改成 v，没有这一行就加在最后。
func setEnv(text, k, v string) string {
	re := regexp.MustCompile(`(?m)^` + k + `=.*$`)
	if re.MatchString(text) {
		return re.ReplaceAllLiteralString(text, k+"="+v)
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + k + "=" + v + "\n"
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
	said := false
	for {
		err := checkHealth(addr)
		if errors.Is(err, errStarting) { // 在备份、迁移数据库，论坛大的话要几分钟，等它
			if !said {
				said = true
				say.Println("正在备份和升级数据库，论坛大的话要几分钟……")
			}
			end = time.Now().Add(limit)
		}
		if err == nil || time.Now().After(end) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func runCmd(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return say.Errorf("%s %s：%w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
