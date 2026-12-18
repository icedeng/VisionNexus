// visionnexus-migrate 仅在停服后的数据库副本上执行。旧格式只存在于此离线工具。
package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	op "github.com/icedeng/VisionNexus/internal/core/openplatform"
	sc "github.com/icedeng/VisionNexus/internal/core/sightcore"
	"github.com/icedeng/VisionNexus/internal/data"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var errPreview = errors.New("仅预检")

func main() {
	apply := flag.Bool("apply", false, "提交事务，默认验证后回滚")
	key := flag.String("sightcore-key", "", "已有的 configs/secrets/sightcore.key 文件路径")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*apply, *key); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(apply bool, key string) error {
	dial, err := data.MaintenanceDialector(true)
	if err != nil {
		return err
	}
	db, err := gorm.Open(dial, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return errors.New("无法连接目标数据库")
	}
	pool, err := db.DB()
	if err != nil {
		return errors.New("无法打开目标连接池")
	}
	defer pool.Close()
	cfg, err := op.ConfigFromEnv("")
	if err != nil {
		return err
	}
	n, err := migrate(db, cfg, key, apply)
	if err != nil {
		return err
	}
	if apply {
		fmt.Printf("已提交，更新 %d 项凭据。\n", n)
	} else {
		fmt.Printf("预检通过，需更新 %d 项凭据，未提交。\n", n)
	}
	return nil
}

func migrate(db *gorm.DB, cfg op.Config, key string, apply bool) (int, error) {
	n := 0
	err := db.Transaction(func(tx *gorm.DB) error {
		tables, err := tx.Migrator().GetTables()
		if err != nil {
			return errors.New("读取数据表失败")
		}
		has := map[string]bool{}
		for _, t := range tables {
			has[t] = true
		}
		if !has["devices"] || has["open_credentials"] != has["open_subscriptions"] {
			return errors.New("请检查目标业务库及开放平台表结构")
		}
		if has["open_credentials"] {
			if err := convertOpen(&op.Service{DB: tx, Config: cfg}, &n); err != nil {
				return errors.New("开放平台转换失败，请核对原密钥环、凭据、订阅及表结构")
			}
		}
		if has["sightcore_connections"] {
			if err := convertConnections(tx, key, &n); err != nil {
				return errors.New("SightCore 转换失败，请检查原密钥文件、权限及连接表")
			}
		}
		if !apply {
			return errPreview
		}
		return nil
	})
	if errors.Is(err, errPreview) {
		return n, nil
	}
	return n, err
}

func convertOpen(s *op.Service, n *int) error {
	var creds []op.Credential
	if err := s.DB.Find(&creds).Error; err != nil {
		return err
	}
	for _, c := range creds {
		if strings.HasPrefix(c.AccessKey, "visionnexus_ak_") {
			if _, e := s.Decrypt(c.AppID, c.AccessKey, c.Secret); e != nil {
				return e
			}
			continue
		}
		suffix, ok := strings.CutPrefix(c.AccessKey, "owl_ak_")
		if !ok || suffix == "" || len(suffix) > 80-len("visionnexus_ak_") {
			return op.ErrAuth
		}
		next := "visionnexus_ak_" + suffix
		secret, err := rewrap(s, c.AppID, c.AccessKey, next, c.Secret)
		if err != nil {
			return err
		}
		if err = s.DB.Model(&op.Nonce{}).Where("access_key = ?", c.AccessKey).Update("access_key", next).Error; err != nil {
			return err
		}
		result := s.DB.Model(&c).Where("access_key = ?", c.AccessKey).Select("access_key", "secret").Updates(&op.Credential{AccessKey: next, Secret: secret})
		if result.Error != nil || result.RowsAffected != 1 {
			return op.ErrUnavailable
		}
		*n++
	}
	var subs []op.Subscription
	if err := s.DB.Find(&subs).Error; err != nil {
		return err
	}
	for _, sub := range subs {
		changed := false
		for i, k := range sub.Keys {
			binding := "callback:" + sub.ID + ":" + k.ID
			if _, err := s.Decrypt(sub.AppID, binding, k.Secret); err == nil {
				continue
			}
			secret, err := rewrap(s, sub.AppID, binding, binding, k.Secret)
			if err != nil {
				return err
			}
			sub.Keys[i].Secret = secret
			changed = true
			*n++
		}
		if changed {
			r := s.DB.Model(&sub).Select("keys").Updates(&sub)
			if r.Error != nil || r.RowsAffected != 1 {
				return op.ErrUnavailable
			}
		}
	}
	return nil
}

// 应用密钥和回调密钥的附加认证数据包含产品名以及业务绑定，不能仅改 AK 列。
func rewrap(s *op.Service, app, old, next string, e op.Encrypted) (op.Encrypted, error) {
	block, err := aes.NewCipher(s.Config.Keys[e.KeyID])
	if err != nil {
		return e, err
	}
	a, err := cipher.NewGCM(block)
	if err != nil {
		return e, err
	}
	nonce, err := base64.RawURLEncoding.DecodeString(e.Nonce)
	if err != nil || len(nonce) != a.NonceSize() {
		return e, op.ErrAuth
	}
	blob, err := base64.RawURLEncoding.DecodeString(e.Ciphertext)
	if err != nil {
		return e, err
	}
	aad := []byte("owl-secret-v1")
	for _, v := range []string{app, old, e.KeyID} {
		aad = binary.BigEndian.AppendUint32(aad, uint32(len(v)))
		aad = append(aad, v...)
	}
	raw, err := a.Open(nil, nonce, blob, aad)
	if err != nil {
		return e, err
	}
	result, err := s.Encrypt(app, next, raw)
	if err != nil {
		return e, err
	}
	check, err := s.Decrypt(app, next, result)
	if err != nil || !bytes.Equal(raw, check) {
		return e, op.ErrAuth
	}
	return result, nil
}

func convertConnections(tx *gorm.DB, path string, n *int) error {
	var rows []sc.Connection
	if err := tx.Where("service_secret <> '' OR admin_secret <> '' OR callback_secret <> ''").Find(&rows).Error; err != nil || len(rows) == 0 {
		return err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return sc.ErrUnavailable
	}
	key, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	a, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	size := a.NonceSize()
	target := []byte("visionnexus:sightcore:v1")
	for _, row := range rows {
		changes := map[string]any{}
		for name, v := range map[string]string{"service_secret": row.ServiceSecret, "admin_secret": row.AdminSecret, "callback_secret": row.CallbackSecret} {
			if v == "" {
				continue
			}
			b, err := base64.StdEncoding.DecodeString(v)
			if err != nil || len(b) < size {
				return sc.ErrUnavailable
			}
			if _, err = a.Open(nil, b[:size], b[size:], target); err == nil {
				continue
			}
			raw, err := a.Open(nil, b[:size], b[size:], []byte("owl:sightcore:v1"))
			if err != nil {
				return err
			}
			nonce := make([]byte, size)
			if _, err = rand.Read(nonce); err != nil {
				return err
			}
			out := a.Seal(nonce, nonce, raw, target)
			check, err := a.Open(nil, out[:size], out[size:], target)
			if err != nil || !bytes.Equal(raw, check) {
				return sc.ErrUnavailable
			}
			changes[name] = base64.StdEncoding.EncodeToString(out)
			*n++
		}
		if len(changes) > 0 {
			r := tx.Model(&row).UpdateColumns(changes)
			if r.Error != nil || r.RowsAffected != 1 {
				return sc.ErrUnavailable
			}
		}
	}
	return nil
}
