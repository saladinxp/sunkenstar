package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/dbmove"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/update"
)

// 在后台换了数据库，新的那个打不开，或者里面是空的：把设置改回旧的，再重启一次。
func TestServeMovedBack(t *testing.T) {
	for what, bad := range map[string]func(dir string) (driver, dsn string){
		"连不上": func(string) (string, string) {
			return "postgres", "postgres://x:x@127.0.0.1:1/x?sslmode=disable"
		},
		"是空的": func(dir string) (string, string) { return "sqlite", filepath.Join(dir, "empty.db") },
	} {
		t.Run(what, func(t *testing.T) {
			dir := t.TempDir()
			old := filepath.Join(dir, "sunkenstar.db")
			c, err := db.Open("sqlite", old)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Migrate(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			if _, err := forum.New(c, "sqlite").Register(context.Background(), "站长", "boss@example.com", "password-1", ""); err != nil {
				t.Fatal(err)
			}
			c.Close()

			driver, dsn := bad(dir)
			file := filepath.Join(dir, config.FileName)
			if err := config.SaveFile(file, []config.Setting{{Key: config.KeyDBDriver, Value: driver}, {Key: config.KeyDBDSN, Value: dsn}}); err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(dir, dbmove.StateFile)
			b, _ := json.Marshal(map[string]any{
				"phase": dbmove.Restart, "from": dbmove.DB{Driver: "sqlite", DSN: old}, "to": dbmove.DB{Driver: driver, DSN: dsn},
				"cursor": map[string]any{"after": 1},
			})
			if err := os.WriteFile(state, b, 0o600); err != nil {
				t.Fatal(err)
			}

			err = serve([]string{"--data-dir", dir, "--addr", "127.0.0.1:0"})
			var rr *update.RestartRequest
			if !errors.As(err, &rr) || rr.Exe == "" || rr.Rollback {
				t.Fatalf("应该换回旧数据库再重启一次：%v", err)
			}
			if conf, _ := os.ReadFile(file); strings.Contains(string(conf), dsn) {
				t.Errorf("设置没改回去：\n%s", conf)
			}
			b, _ = os.ReadFile(state)
			var st struct{ Phase, Err string }
			if err := json.Unmarshal(b, &st); err != nil || st.Phase != string(dbmove.Follow) || st.Err == "" {
				t.Errorf("该接着跟，还写着原因：%s", b)
			}
		})
	}
}
