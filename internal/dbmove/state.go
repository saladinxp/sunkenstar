// Package dbmove 让站长在后台开着论坛换数据库：先复制一份到新数据库，跟着旧数据库里的新内容，
// 站长点一下就停一会儿发帖，两边逐表核对一致，把设置改成新的，重启一次就换过去了。
//
// 数据怎么拿、怎么核对用的是换服务器那一套（internal/backup 的 SyncSource、Applier、SyncJob），
// 只是来源不是旧站，是自己正在用的数据库。图片不用动：还是同一个数据目录。
//
// 换到哪一步记在数据目录的 db-move.json 里，中途重启了接着来；换过去以后新数据库要是用不了，启动时自动换回来（boot.go）。
package dbmove

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
)

// StateFile 是数据目录里记着换到哪一步的文件，里面有新数据库的密码，权限 0600。
const StateFile = "db-move.json"

// Phase 是换到哪一步了。
type Phase string

const (
	None    Phase = ""
	Copying Phase = "copy"    // 正在复制第一份
	Failed  Phase = "failed"  // 没复制成，Err 是原因
	Follow  Phase = "follow"  // 跟着旧数据库里的新内容；核对过以后随时能换过去
	Switch  Phase = "switch"  // 停下发帖，搬最后几条、核对
	Restart Phase = "restart" // 设置改好了，正在重启
	Wait    Phase = "wait"    // 两边一样了，等站长自己改设置、重启（设置写在环境变量里，程序改不了）
	Done    Phase = "done"    // 换好了，等站长看过
)

// DB 是一个数据库。
type DB struct {
	Driver string `json:"driver"`
	DSN    string `json:"dsn"`
}

type state struct {
	Phase   Phase              `json:"phase"`
	From    DB                 `json:"from"`
	To      DB                 `json:"to"`
	Old     DB                 `json:"old"` // 配置文件里原来写的，没写的是空的
	Started time.Time          `json:"started"`
	Cursor  *backup.SyncCursor `json:"cursor,omitempty"`
	Err     string             `json:"err,omitempty"`
	Tries   int                `json:"tries,omitempty"` // 用新数据库启动了几次还没成

	Checked  time.Time     `json:"checked,omitzero"` // 上次核对完是什么时候，核对了多久
	Took     time.Duration `json:"took,omitempty"`
	Size     int64         `json:"size,omitempty"`  // 那时新数据库占多少硬盘
	Frozen   time.Time     `json:"frozen,omitzero"` // 从什么时候开始不能发帖
	Finished time.Time     `json:"finished,omitzero"`
}

func statePath(dataDir string) string { return filepath.Join(dataDir, StateFile) }

func load(dataDir string) (*state, error) {
	b, err := os.ReadFile(statePath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return &state{}, nil
	}
	if err != nil {
		return &state{}, err
	}
	st := &state{}
	if err := json.Unmarshal(b, st); err != nil {
		return &state{}, err
	}
	return st, nil
}

// save 先写临时文件再改名；没有在换的时候删掉。
func (st *state) save(dataDir string) error {
	path := statePath(dataDir)
	if st.Phase == None {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dataDir, StateFile+".*.tmp") // CreateTemp 建的就是 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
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

// Label 是给人看的数据库在哪，不带账号和密码：SQLite 是文件路径，PostgreSQL 是 地址/数据库名。
func (d DB) Label() string {
	if d.Driver == "sqlite" {
		p := db.SQLitePath(d.DSN)
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	host, name := d.where()
	return host + "/" + name
}

// where 是 PostgreSQL 的地址（不是 5432 时带端口）和数据库名。连接串有两种写法：postgres://… 和 host=… dbname=…。
func (d DB) where() (host, name string) {
	port := ""
	if u, err := url.Parse(d.DSN); err == nil && strings.HasPrefix(u.Scheme, "postgres") {
		host, port, name = u.Hostname(), u.Port(), strings.TrimPrefix(u.Path, "/")
	} else {
		for _, p := range strings.Fields(d.DSN) {
			k, v, _ := strings.Cut(p, "=")
			switch strings.ToLower(k) {
			case "host":
				host = v
			case "port":
				port = v
			case "dbname":
				name = v
			}
		}
	}
	if port != "" && port != "5432" {
		host += ":" + port
	}
	return host, name
}

// Host 是在哪台：PostgreSQL 的地址，SQLite 是文件名。
func (d DB) Host() string {
	if d.Driver == "sqlite" {
		return filepath.Base(d.Label())
	}
	host, _ := d.where()
	return host
}

// bare 去掉账号和密码，只留在哪台、叫什么。
func (d DB) bare() DB {
	if d.Driver != "sqlite" {
		host, name := d.where()
		d.DSN = "postgres://" + host + "/" + name
	}
	return d
}

// same 表示是不是同一个数据库。站长照着抄进配置里的写法可能不完全一样，只看在哪台、叫什么。
func (d DB) same(o DB) bool { return d.Driver == o.Driver && d.Label() == o.Label() }

// current 是现在的设置用的数据库。
func current(cfg *config.Config) DB { return DB{cfg.DBDriver, cfg.DBDSN} }

// own 表示数据库的设置程序自己改得了：不是用环境变量、启动参数给的（那样改了配置文件也会被盖住），配置文件也写得进去。
func own(cfg *config.Config) bool {
	for _, k := range []string{config.KeyDBDriver, config.KeyDBDSN} {
		if s := cfg.Source(k); s == config.FromEnv || s == config.FromFlag {
			return false
		}
	}
	dir := filepath.Dir(cfg.File)
	f, err := os.CreateTemp(dir, ".try-*")
	if err != nil {
		return false
	}
	f.Close()
	return os.Remove(f.Name()) == nil
}

// inFile 是配置文件里现在写的数据库，没写的那一项是空的。
func inFile(cfg *config.Config) DB {
	var d DB
	if cfg.Source(config.KeyDBDriver) == config.FromFile {
		d.Driver = cfg.DBDriver
	}
	if cfg.Source(config.KeyDBDSN) == config.FromFile {
		d.DSN = cfg.DBDSN
	}
	return d
}

func (d DB) settings() []config.Setting {
	return []config.Setting{{Key: config.KeyDBDriver, Value: d.Driver}, {Key: config.KeyDBDSN, Value: d.DSN}}
}
