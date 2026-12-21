package data_test

import (
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/core/metadata"
	"github.com/icedeng/VisionNexus/internal/core/metadata/store/metadatadb"
	"github.com/icedeng/VisionNexus/internal/core/proxy"
	"github.com/icedeng/VisionNexus/internal/core/proxy/store/proxydb"
	"github.com/icedeng/VisionNexus/internal/core/push"
	"github.com/icedeng/VisionNexus/internal/core/push/store/pushdb"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/domain/uniqueid/store/uniqueiddb"
	"github.com/ixugo/goddd/pkg/hook"
	"github.com/ixugo/goddd/pkg/reason"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

func isolatedStore(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	return db
}

func TestMetadataOwnershipAndRollback(t *testing.T) {
	ctx := t.Context()
	db := isolatedStore(t)
	store := metadatadb.NewDB(db).AutoMigrate(true)
	core := metadata.NewCore(store)
	if _, err := core.GetMetadata(ctx, "page"); !errors.Is(err, reason.ErrNotFound) {
		t.Fatalf("缺失记录 %v", err)
	}
	for _, name := range []string{"first", "second"} {
		saved, err := core.SaveMetadata(ctx, &metadata.SaveMetadataInput{CreatedBy: name, LastUpdatedBy: name, Ext: name}, "page")
		if err != nil || saved.CreatedBy != "first" || saved.LastUpdatedBy != name || saved.Ext != name {
			t.Fatalf("元数据归属错误 %+v %v", saved, err)
		}
	}
	stop := errors.New("rollback")
	err := store.Metadata().Session(ctx, func(tx *gorm.DB) error {
		return tx.Model(&metadata.Metadata{}).Where("id = ?", "page").Update("ext", "temporary").Error
	}, func(*gorm.DB) error { return stop }, func(*gorm.DB) error { t.Fatal("失败仍继续"); return nil })
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	saved, err := core.GetMetadata(ctx, "page")
	if err != nil || saved.Ext != "second" {
		t.Fatal("回滚失败", err)
	}
}

func TestStreamStorageLifecycle(t *testing.T) {
	ctx := t.Context()
	db := isolatedStore(t)
	ids := uniqueid.NewCore(uniqueiddb.NewDB(db).AutoMigrate(true), 5)
	pulls := proxy.NewCore(proxydb.NewDB(db).AutoMigrate(true), ids)
	pushes := push.NewCore(pushdb.NewDB(db).AutoMigrate(true), ids)
	pull, err := pulls.CreateStreamProxy(ctx, &proxy.AddStreamProxyInput{App: "ignored", Stream: "old", SourceURL: "rtsp://example.invalid/live", Enabled: true})
	if err != nil || pull.App != "live" || pull.ID != pull.Stream || len(pull.ID) < 2 || pull.ID[:2] != "sp" {
		t.Fatalf("拉流 ID 错误 %+v %v", pull, err)
	}
	if _, err = pulls.UpdateStreamProxyKey(ctx, "key", pull.ID); err != nil {
		t.Fatal(err)
	}
	after, err := pulls.GetStreamProxyByAppStream(ctx, pull.App, pull.ID)
	if err != nil || !after.Enabled || after.StreamKey != "key" {
		t.Fatal("拉流 key 更新失败", err)
	}
	input := &push.AddStreamPushInput{App: "live", Stream: "camera"}
	pushed, err := pushes.CreateStreamPush(ctx, input)
	if err != nil || len(pushed.ID) < 2 || pushed.ID[:2] != "mp" {
		t.Fatal("推流 ID 错误", err)
	}
	if _, err := pushes.CreateStreamPush(ctx, input); err == nil {
		t.Fatal("重复推流未拒绝")
	}
	start := push.PublishInput{App: input.App, Stream: input.Stream, MediaServerID: "east", Session: "sample", Secret: "test"}
	if err := pushes.Publish(ctx, start); err == nil {
		t.Fatal("无签名推流未拒绝")
	}
	start.Sign = hook.MD5(start.Session + start.Secret)
	if err := pushes.Publish(ctx, start); err != nil {
		t.Fatal(err)
	}
	rows, n, err := pushes.ListStreamPushs(ctx, &push.FindStreamPushInput{PagerFilter: web.NewPagerFilterMaxSize(), Status: push.StatusPushing, Key: "amer"})
	if err != nil || n != 1 || len(rows) != 1 || rows[0].MediaServerID != "east" || rows[0].Session != start.Session || rows[0].PushedAt == nil {
		t.Fatalf("推流状态不符 %d %v %v", n, rows, err)
	}
	play := push.OnPlayInput{App: input.App, Stream: input.Stream, Session: start.Session}
	if err := pushes.OnPlay(ctx, play); err != nil {
		t.Fatal(err)
	}
	if err := pushes.UnPublish(ctx, input.App, input.Stream); err != nil {
		t.Fatal(err)
	}
	if err := pushes.OnPlay(ctx, play); err == nil {
		t.Fatal("停流后旧会话仍可用")
	}
	row, err := pushes.GetStreamPush(ctx, pushed.ID)
	if err != nil || row.Status != push.StatusStopped || row.StoppedAt == nil || row.Session != "" {
		t.Fatal("停止状态不符", err)
	}
}
