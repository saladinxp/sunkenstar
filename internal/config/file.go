package config

import (
	"bufio"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"sunkenstar/internal/say"
)

// FileName 是数据目录里配置文件的名字。安装向导把选好的设置写在这里，也可以手动改，改完重启生效。
// 写法和环境变量一样（SUNKENSTAR_SITE_NAME=沉星），同一个名字的环境变量和命令行参数优先于这里。
const FileName = "config.env"

// 只能用环境变量或命令行设置的项：读配置文件之前就要知道（文件就在数据目录里），或者在读配置之前就用到了。
var envOnly = map[string]bool{
	"SUNKENSTAR_DATA_DIR":  true,
	"SUNKENSTAR_CONFIG":    true,
	"SUNKENSTAR_LOG_LEVEL": true,
}

// 没有命令行参数的密钥：不能写在命令行里（会出现在进程列表中），可以写在环境变量或配置文件里。
var secretKeys = []string{
	"SUNKENSTAR_UPDATE_TOKEN",
	"SUNKENSTAR_S3_ACCESS_KEY_ID",
	"SUNKENSTAR_S3_SECRET_ACCESS_KEY",
	"SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID",
	"SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY",
	"SUNKENSTAR_IMGHOST_HEADER",
	"SUNKENSTAR_SMTP_PASSWORD",
	"SUNKENSTAR_OAUTH_QQ_SECRET",
	"SUNKENSTAR_OAUTH_WECHAT_SECRET",
	"SUNKENSTAR_OAUTH_GITHUB_SECRET",
	"SUNKENSTAR_OAUTH_GOOGLE_SECRET",
	"SUNKENSTAR_OAUTH_DISCORD_SECRET",
	"SUNKENSTAR_OAUTH_OIDC_SECRET",
	"SUNKENSTAR_AI_KEY",
	"SUNKENSTAR_IMAGE_REVIEW_ID",
	"SUNKENSTAR_IMAGE_REVIEW_KEY",
	"SUNKENSTAR_SMS_KEY_ID",
	"SUNKENSTAR_SMS_KEY_SECRET",
	"SUNKENSTAR_TURNSTILE_SECRET",
}

var keyRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// readFile 读配置文件。文件不存在时返回空表，不算错误。同一个名字出现多次时以最后一次为准。
func readFile(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, say.Errorf("读取配置文件失败：%w", err)
	}
	vals, err := parseFile(b)
	if err != nil {
		return nil, say.Errorf("配置文件 %s %w", path, err)
	}
	return vals, nil
}

// parseFile 解析 KEY=VALUE 格式：# 开头的行是注释；值可以用双引号（支持 \" \\ \n \t \$ 转义）
// 或单引号（原样）括起来；不加引号时，前后的空白去掉，空格后面的 # 开始是注释。
func parseFile(b []byte) (map[string]string, error) {
	vals := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for n := 1; sc.Scan(); n++ {
		key, val, ok, err := parseLine(sc.Text())
		if err != nil {
			return nil, say.Errorf("第 %d 行：%w", n, err)
		}
		if ok {
			vals[key] = val
		}
	}
	return vals, sc.Err()
}

func parseLine(line string) (key, val string, ok bool, err error) {
	s := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if s == "" || strings.HasPrefix(s, "#") {
		return "", "", false, nil
	}
	s = strings.TrimPrefix(s, "export ")
	k, v, found := strings.Cut(s, "=")
	k = strings.TrimSpace(k)
	if !found || !keyRe.MatchString(k) {
		return "", "", false, say.New("要写成 名字=值，比如 SUNKENSTAR_SITE_NAME=沉星")
	}
	v = strings.TrimSpace(v)
	switch {
	case strings.HasPrefix(v, `"`):
		var out strings.Builder
		i := 1
		for ; i < len(v); i++ {
			c := v[i]
			if c == '"' {
				break
			}
			if c == '\\' && i+1 < len(v) {
				i++
				switch v[i] {
				case 'n':
					out.WriteByte('\n')
				case 't':
					out.WriteByte('\t')
				default: // \" \\ \$ 以及别的字符都原样保留后一个字符
					out.WriteByte(v[i])
				}
				continue
			}
			out.WriteByte(c)
		}
		if i >= len(v) {
			return "", "", false, say.New("双引号没有闭合")
		}
		if rest := strings.TrimSpace(v[i+1:]); rest != "" && !strings.HasPrefix(rest, "#") {
			return "", "", false, say.New("引号后面还有别的内容")
		}
		return k, out.String(), true, nil
	case strings.HasPrefix(v, "'"):
		end := strings.IndexByte(v[1:], '\'')
		if end < 0 {
			return "", "", false, say.New("单引号没有闭合")
		}
		if rest := strings.TrimSpace(v[end+2:]); rest != "" && !strings.HasPrefix(rest, "#") {
			return "", "", false, say.New("引号后面还有别的内容")
		}
		return k, v[1 : end+1], true, nil
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	if i := strings.Index(v, "\t#"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return k, v, true, nil
}

// quote 把值写成配置文件里的样子：简单的值原样写，有空白、引号、# 之类的就加双引号并转义。
func quote(v string) string {
	plain := v != "" && strings.TrimSpace(v) == v && !strings.ContainsAny(v, "\"'#\\\n\r\t$`")
	if plain {
		return v
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`", "\n", `\n`, "\r", "", "\t", `\t`)
	return `"` + r.Replace(v) + `"`
}

// Setting 是要写进配置文件的一项。值为空表示删掉这一项（回到默认值）。
type Setting struct {
	Key, Value string
}

const fileHeader = `# 沉星（SunkenStar）的配置文件，安装向导生成。可以手动修改，改完重启论坛生效。
# 写法和环境变量一样，每一项的说明见 .env.example 或 README 的"配置"一节。
# 同一项设置了环境变量或命令行参数时，以环境变量和命令行参数为准。
`

// SaveFile 把设置合并进配置文件：已有的项原地改值，没有的加到末尾，其他行（注释、别的设置）原样保留。
// 文件权限是 0600（里面可能有数据库密码），先写临时文件再改名，写到一半断电也不会留下半个文件。
func SaveFile(path string, settings []Setting) error {
	for _, s := range settings {
		if !keyRe.MatchString(s.Key) {
			return say.Errorf("配置项名字不对：%q", s.Key)
		}
	}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return say.Errorf("读取配置文件失败：%w", err)
	}
	want := map[string]string{}
	for _, s := range settings {
		want[s.Key] = s.Value
	}
	done := map[string]bool{}
	var out bytes.Buffer
	if len(old) == 0 {
		out.WriteString(say.T(fileHeader))
	}
	lines := strings.SplitAfter(string(old), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		k, _, ok, _ := parseLine(strings.TrimRight(line, "\n"))
		if v, set := want[k]; ok && set {
			if !done[k] && v != "" {
				out.WriteString(k + "=" + quote(v) + "\n")
			}
			done[k] = true // 同一项写了好几行时，后面的删掉，免得后面的旧值盖住新值
			continue
		}
		out.WriteString(line)
		if !strings.HasSuffix(line, "\n") {
			out.WriteByte('\n')
		}
	}
	for _, s := range settings {
		if !done[s.Key] && s.Value != "" {
			out.WriteString(s.Key + "=" + quote(s.Value) + "\n")
			done[s.Key] = true
		}
	}
	return writeAtomic(path, out.Bytes(), 0o600)
}

func writeAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return say.Errorf("创建目录 %s 失败：%w", dir, err)
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return say.Errorf("写配置文件失败：%w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp) // 改名成功以后这里删不到东西
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return say.Errorf("写配置文件失败：%w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return say.Errorf("写配置文件失败：%w", err)
	}
	return nil
}

// FlagName 是配置项对应的命令行参数名：SUNKENSTAR_SITE_NAME → site-name。
func FlagName(key string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(key, "SUNKENSTAR_"), "_", "-"))
}

// envKey 是命令行参数对应的配置项名：site-name → SUNKENSTAR_SITE_NAME。
func envKey(flag string) string {
	return "SUNKENSTAR_" + strings.ToUpper(strings.ReplaceAll(flag, "-", "_"))
}
