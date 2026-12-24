package upgrader

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	_ "github.com/glebarez/go-sqlite"
	"github.com/pelletier/go-toml/v2"
)

type siteFiles map[string][]byte

func (f siteFiles) digest() string {
	sums := make(map[string]string, len(f))
	for name, b := range f {
		sums[name] = Digest(b)
	}
	b, _ := json.Marshal(sums)
	return Digest(b)
}

// 只备份配置、启动材料与密钥，禁止通过数据目录中的链接读取宿主机文件。
func (a *Agent) configFiles() (siteFiles, error) {
	root, err := os.OpenRoot(a.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := siteFiles{}
	remaining := int64(128 << 20)
	add := func(name string) error {
		st, err := root.Lstat(name)
		if err != nil || !st.Mode().IsRegular() || st.Size() > remaining {
			return errors.New("配置文件缺失、含链接或超过限额")
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, remaining+1))
		if err != nil || int64(len(data)) != st.Size() {
			return errors.New("配置正在变更或不可读")
		}
		remaining -= int64(len(data))
		files[name] = data
		return nil
	}
	dir := a.configPath()
	required := []string{filepath.Join(dir, "config.toml")}
	if a.Deployment.Mode != "native" {
		required = append(required, "docker-compose.yml")
		if a.Deployment.Mode == "quick" {
			required = append(required, "data/zlm.ini")
		} else {
			required = append(required, "data/zlm-config/config.ini")
			if a.Deployment.HostPostgres {
				required = append(required, hostPassfile)
				for k, path := range a.Deployment.Mounts {
					if strings.HasPrefix(k, a.Deployment.Service+":/run/secrets/") && strings.HasSuffix(path, ":ro") {
						name, err := filepath.Rel(a.Root, strings.TrimSuffix(path, ":ro"))
						if err != nil || !filepath.IsLocal(name) {
							return nil, errors.New("密钥路径不在运行目录中")
						}
						if name != hostPassfile {
							required = append(required, name)
						}
					}
				}
			} else {
				required = append(required, "postgres-init.sh")
			}
		}
	}
	for _, name := range required {
		if err := add(name); err != nil {
			return nil, err
		}
	}
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := filepath.Join(dir, entry.Name())
		if entry.Name() == "secrets" {
			if !entry.IsDir() {
				return nil, errors.New("密钥目录异常")
			}
			if err := fs.WalkDir(root.FS(), filepath.ToSlash(name), func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				return add(filepath.FromSlash(path))
			}); err != nil {
				return nil, err
			}
		} else if slices.Contains([]string{".toml", ".ini", ".key", ".pem", ".crt"}, filepath.Ext(name)) && files[name] == nil {
			if err := add(name); err != nil {
				return nil, err
			}
		}
	}
	return files, nil
}
func (files siteFiles) archive(path string) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	z := gzip.NewWriter(out)
	tw := tar.NewWriter(z)
	for name, data := range files {
		err = tw.WriteHeader(&tar.Header{Name: filepath.ToSlash(name), Mode: 0600, Size: int64(len(data)), Typeflag: tar.TypeReg})
		if err == nil {
			_, err = tw.Write(data)
		}
		if err != nil {
			break
		}
	}
	if err := errors.Join(err, tw.Close(), z.Close(), out.Sync(), out.Close()); err != nil {
		return err
	}
	saved, err := readConfigArchive(path)
	if err != nil || len(saved) != len(files) {
		return errors.New("配置备份不完整")
	}
	for name, data := range files {
		if b, ok := saved[name]; !ok || !bytes.Equal(data, b) {
			return errors.New("配置备份校验失败")
		}
	}
	return nil
}

// 只在内存中复核本次配置快照，绝不解压到运行目录。
func readConfigArchive(path string) (siteFiles, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	reader, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	remaining := int64(128<<20) + (1 << 20) // 配置及额外的 .env
	tr := tar.NewReader(io.LimitReader(reader, remaining+(16<<20)))
	files := siteFiles{}
	for {
		entry, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name := filepath.FromSlash(entry.Name)
		if _, exists := files[name]; exists || !filepath.IsLocal(name) || entry.Typeflag != tar.TypeReg || entry.Size > remaining || len(files) >= 16384 {
			return nil, errors.New("配置备份条目异常")
		}
		data, err := io.ReadAll(tr)
		if err != nil || int64(len(data)) != entry.Size {
			return nil, errors.New("配置备份读取失败")
		}
		files[name] = data
		remaining -= entry.Size
	}
	if n, err := io.Copy(io.Discard, io.LimitReader(reader, 1)); err != nil || n != 0 {
		return nil, errors.New("配置备份尾部异常")
	}
	return files, nil
}

func sqliteReadOnly(path string) (*sql.DB, error) { return sqliteExisting(path, "ro") }
func sqliteExisting(path, mode string) (*sql.DB, error) {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return sql.Open("sqlite", (&url.URL{Scheme: "file", Path: p, RawQuery: "mode=" + mode}).String())
}

const schemaQuery = "SELECT version FROM versions ORDER BY id DESC LIMIT 1"

func (a *Agent) sqliteSnapshot(ctx context.Context, dest string) (string, error) {
	path := filepath.Join(a.Root, a.configPath(), "data.db")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", errors.New("未找到登记的 SQLite 业务库")
	}
	var cfg struct {
		Data struct{ Database struct{ Dsn string } }
	}
	b, err := os.ReadFile(filepath.Join(a.Root, a.configPath(), "config.toml"))
	if err != nil || toml.Unmarshal(b, &cfg) != nil {
		return "", errors.New("无法核对 SQLite 配置")
	}
	expected := path
	if a.Deployment.Mode == "quick" {
		expected = filepath.Join("configs", "data.db")
	}
	if filepath.Clean(cfg.Data.Database.Dsn) != expected {
		return "", errors.New("实际数据库路径与登记不符，外部数据库需专项维护")
	}
	db, err := sqliteReadOnly(path)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var schema string
	if err := db.QueryRowContext(ctx, schemaQuery).Scan(&schema); err != nil {
		return "", errors.New("无法读取 SQLite 结构")
	}
	schema = strings.TrimPrefix(schema, "v")
	if dest == "" {
		return schema, nil
	}
	if !space(filepath.Dir(dest), st.Size()) {
		return "", errors.New("SQLite 快照空间不足")
	}
	// 保留写锁直到快照完成，后台写入也不能与快照交错。不创建数据库，不修改数据。
	gate, err := sqliteExisting(path, "rw")
	if err != nil {
		return "", err
	}
	defer gate.Close()
	writer, err := gate.Conn(ctx)
	if err != nil {
		return "", err
	}
	defer writer.Close()
	if _, err := writer.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return "", errors.New("无法暂停 SQLite 写入")
	}
	defer writer.ExecContext(context.Background(), "ROLLBACK")
	// SQLite 在同一读事务中创建一致性快照，包含已提交但尚在 WAL 中的内容。
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		return "", errors.New("SQLite 一致性快照失败")
	}
	if err := os.Chmod(dest, 0600); err != nil {
		return "", err
	}
	snapshot, err := os.OpenFile(dest, os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	if err := errors.Join(snapshot.Sync(), snapshot.Close()); err != nil {
		return "", err
	}
	check, err := sqliteReadOnly(dest)
	if err != nil {
		return "", err
	}
	defer check.Close()
	var ok, saved string
	if check.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&ok) != nil || ok != "ok" || check.QueryRowContext(ctx, schemaQuery).Scan(&saved) != nil || strings.TrimPrefix(saved, "v") != schema {
		return "", errors.New("SQLite 快照校验失败")
	}
	return schema, nil
}
func (a *Agent) backup(ctx context.Context, t *Task) error {
	if !idPattern.MatchString(t.ID) {
		return errors.New("无效备份编号")
	}
	t.Backup = "web-" + t.ID
	dir := filepath.Join(a.Root, "backups", t.Backup)
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	files, err := a.configFiles()
	if err != nil || files.digest() != t.Before.Config {
		return errors.New("配置在备份前已变化")
	}
	if err := atomicJSON(filepath.Join(dir, "before.json"), t.Before); err != nil {
		return err
	}
	if a.Deployment.Mode != "native" {
		env, err := os.ReadFile(filepath.Join(a.Root, ".env"))
		if err != nil || Digest(env) != t.Before.Env {
			return errors.New("环境文件在备份前已变化")
		}
		if err := atomicWrite(filepath.Join(dir, ".env"), env); err != nil {
			return err
		}
		files[".env"] = env
	}
	if err := files.archive(filepath.Join(dir, "config.tar.gz")); err != nil {
		return errors.New("配置备份或回读失败")
	}
	if a.Deployment.Backup == "sqlite" {
		schema, err := a.sqliteSnapshot(ctx, filepath.Join(dir, "data.db"))
		if err != nil {
			return err
		}
		if schema != t.Before.Schema {
			return errors.New("快照与预检结构不一致")
		}
	} else {
		var dumpArgs, readArgs []string
		if a.Deployment.HostPostgres {
			site, e := a.inspect(ctx)
			if e != nil || site != t.Before {
				return errors.New("宿主库备份前现场已变化")
			}
			app, e := a.container(ctx, a.Deployment.Service, true)
			if e != nil {
				return e
			}
			conn, e := a.hostConnection(app)
			if e != nil {
				return e
			}
			dumpArgs = []string{"pg_dump", "-w", "-Fc", "--no-owner", "--no-acl", "-d", conn}
			readArgs = []string{"pg_restore", "--list"}
		} else {
			db, err := a.container(ctx, a.Deployment.Postgres, true)
			if err != nil {
				return err
			}
			dumpArgs = []string{"docker", "exec", db.ID, "sh", "-c", `exec pg_dump -U "${POSTGRES_USER:?}" -d "${POSTGRES_DB:?}" -Fc --no-owner --no-acl`}
			readArgs = []string{"docker", "exec", "-i", db.ID, "pg_restore", "--list"}
		}
		path := filepath.Join(dir, "visionnexus.dump")
		dump, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = a.run(ctx, nil, dump, dumpArgs...)
		if errors.Join(err, dump.Sync(), dump.Close()) != nil {
			return errors.New("数据库备份失败")
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		defer input.Close()
		if _, err = a.run(ctx, input, nil, readArgs...); err != nil {
			return errors.New("数据库备份回读失败")
		}
	}
	return errors.Join(syncDirectory(dir), syncDirectory(filepath.Dir(dir)))
}
