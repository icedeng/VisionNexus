package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	op "github.com/icedeng/VisionNexus/internal/core/openplatform"
	sc "github.com/icedeng/VisionNexus/internal/core/sightcore"
	"gorm.io/gorm"
)

// 用旧版格式构造离线样本，验证后一步失败时先前的 AK 与回调修改也会撤销。
func TestMigrateCredentials(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	must(err)
	pool, err := db.DB()
	must(err)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	must(db.Exec("CREATE TABLE devices (id TEXT)").Error)
	must(db.AutoMigrate(&op.Credential{}, &op.Subscription{}, &op.Nonce{}))
	dir := t.TempDir()
	keyfile := filepath.Join(dir, "sightcore.key")
	key := bytes.Repeat([]byte{7}, 32)
	must(os.WriteFile(keyfile, key, 0600))
	store, err := sc.New(db, dir, true)
	must(err)
	cfg := op.Config{Enabled: true, KeyID: "k", Keys: map[string][]byte{"k": key}}
	svc := op.Service{Config: cfg, DB: db}
	block, err := aes.NewCipher(key)
	must(err)
	a, err := cipher.NewGCM(block)
	must(err)
	raw := bytes.Repeat([]byte{5}, 32)
	seal := func(binding string, seed byte) op.Encrypted {
		nonce := bytes.Repeat([]byte{seed}, a.NonceSize())
		aad := []byte("owl-secret-v1")
		for _, v := range []string{"app", binding, "k"} {
			aad = binary.BigEndian.AppendUint32(aad, uint32(len(v)))
			aad = append(aad, v...)
		}
		enc := base64.RawURLEncoding.EncodeToString
		return op.Encrypted{KeyID: "k", Nonce: enc(nonce), Ciphertext: enc(a.Seal(nil, nonce, raw, aad))}
	}
	old := "owl_ak_example"
	next := "visionnexus_ak_example"
	must(db.Create(&op.Credential{ID: "cred", AppID: "app", AccessKey: old, Secret: seal(old, 1)}).Error)
	must(db.Create(&op.Nonce{AccessKey: old, Nonce: "n", ExpiresAt: time.Now()}).Error)
	must(db.Create(&op.Subscription{ID: "sub", AppID: "app", Keys: []op.SigningKey{{ID: "cb", Secret: seal("callback:sub:cb", 2)}}}).Error)
	nonce := bytes.Repeat([]byte{3}, a.NonceSize())
	encoded := base64.StdEncoding.EncodeToString(a.Seal(nonce, nonce, raw, []byte("owl:sightcore:v1")))
	must(db.Model(&sc.Connection{ID: 1}).Updates(map[string]any{"enabled": true, "callback_secret": encoded}).Error)
	if _, err = migrate(db, cfg, keyfile+".missing", true); err == nil {
		t.Fatal("缺失密钥应回滚")
	}
	for _, step := range []struct {
		apply bool
		want  int
	}{{false, 3}, {true, 3}, {true, 0}} {
		count, e := migrate(db, cfg, keyfile, step.apply)
		must(e)
		if count != step.want {
			t.Fatalf("更新项 %d, 预期 %d", count, step.want)
		}
		var c op.Credential
		must(db.First(&c).Error)
		var used op.Nonce
		must(db.First(&used).Error)
		if !step.apply {
			if c.AccessKey != old || used.AccessKey != old {
				t.Fatal("预检或失败写入了旧库")
			}
			continue
		}
		if c.AccessKey != next || used.AccessKey != next {
			t.Fatal("AK 与 nonce 不一致")
		}
		sk, e := svc.Decrypt(c.AppID, c.AccessKey, c.Secret)
		must(e)
		var sub op.Subscription
		must(db.First(&sub).Error)
		cb, e := svc.Decrypt(sub.AppID, "callback:sub:cb", sub.Keys[0].Secret)
		must(e)
		token, e := store.CallbackKey(t.Context())
		must(e)
		if !bytes.Equal(sk, raw) || !bytes.Equal(cb, raw) || token != string(raw) {
			t.Fatal("迁移前后凭据不同")
		}
	}
}
