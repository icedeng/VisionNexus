package data

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/icedeng/VisionNexus/internal/conf"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestResolveDatabase(t *testing.T) {
	for _, key := range strings.Fields("DB_DRIVER DB_HOST DB_PORT DB_NAME DB_USER DB_PASSWORD_FILE DB_TIMEZONE DB_MAX_OPEN_CONNS DB_MAX_IDLE_CONNS VISIONNEXUS_DATABASE_DSN") {
		t.Setenv(key, "")
	}
	cfg := conf.Database{Dsn: "./configs/data.db", MaxOpenConns: 50, MaxIdleConns: 10}
	resolve := func(want string) gorm.Dialector {
		t.Helper()
		copy := cfg
		d, e := resolveDatabase(&copy, false)
		if want == "" {
			if e == nil {
				t.Fatal("expected configuration error")
			}
			return nil
		}
		if e != nil || d.Name() != want {
			t.Fatalf("expected %s, got %v", want, e)
		}
		if want == "sqlite" && copy.MaxOpenConns != 1 {
			t.Fatal("SQLite pool")
		}
		return d
	}
	resolve("sqlite")
	t.Setenv("VISIONNEXUS_DATABASE_DSN", "postgre://host/db")
	resolve("")
	t.Setenv("VISIONNEXUS_DATABASE_DSN", "postgres://visionnexus@db:5432/visionnexus?sslmode=disable&TimeZone=Asia/Shanghai")
	if got := resolve("postgres").(*postgres.Dialector).DSN; got != os.Getenv("VISIONNEXUS_DATABASE_DSN") {
		t.Fatal("explicit postgres DSN changed")
	}
	t.Setenv("DB_DRIVER", "mysql")
	resolve("")
	t.Setenv("DB_DRIVER", "typo")
	resolve("")
	t.Setenv("VISIONNEXUS_DATABASE_DSN", "")
	t.Setenv("DB_DRIVER", "postgres")
	resolve("")
	file := filepath.Join(t.TempDir(), "secret")
	const value = "test@:/?#%+"
	if err := os.WriteFile(file, []byte(value+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DB_HOST", "db")
	t.Setenv("DB_NAME", "visionnexus")
	t.Setenv("DB_USER", "visionnexus")
	t.Setenv("DB_TIMEZONE", "Asia/Shanghai")
	t.Setenv("DB_PASSWORD_FILE", file)
	u, e := url.Parse(resolve("postgres").(*postgres.Dialector).DSN)
	if e != nil {
		t.Fatal("invalid URL")
	}
	p, _ := u.User.Password()
	if p != value || u.Port() != "5432" || u.Query().Get("TimeZone") != "Asia/Shanghai" || u.Query().Get("default_query_exec_mode") != "describe_exec" {
		t.Fatal("postgres options")
	}
	t.Setenv("DB_DRIVER", "mysql")
	m := resolve("mysql").(visionNexusMySQL).DSNConfig
	if m.Passwd != value || !m.ParseTime || m.Loc.String() != "Asia/Shanghai" {
		t.Fatal("mysql options")
	}
	t.Setenv("DB_PORT", "65536")
	resolve("")
	t.Setenv("DB_PORT", "")
	t.Setenv("DB_MAX_OPEN_CONNS", "-1")
	resolve("")
	t.Setenv("DB_MAX_OPEN_CONNS", "5")
	t.Setenv("DB_MAX_IDLE_CONNS", "6")
	resolve("")
}
