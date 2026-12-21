package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/event/store/eventdb"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	sc "github.com/icedeng/VisionNexus/internal/core/sightcore"
	"github.com/icedeng/VisionNexus/pkg/thumbnail"
)

func TestSightCoreEvidenceLifecycle(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var data bytes.Buffer
	check(jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 2, 2)), nil))
	digest := sha256.Sum256(data.Bytes())
	var gets, acks atomic.Int32
	var reject atomic.Bool
	const good = "ffffffff-ffff-4fff-8fff-ffffffffffff"
	slow := uuid.NewString()
	started, resume := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/identity":
			json.NewEncoder(w).Encode(map[string]string{"integration_id": uuid.NewString()})
		case r.Method == http.MethodGet:
			gets.Add(1)
			if r.URL.Path == "/v1/artifacts/"+slow {
				close(started)
				select {
				case <-resume:
				case <-r.Context().Done():
					return
				}
			}
			if reject.Load() && r.URL.Path != "/v1/artifacts/"+good {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Write(data.Bytes())
		case r.Method == http.MethodPost:
			acks.Add(1)
			w.Write([]byte(`{}`))
		default:
			t.Errorf("意外的远端操作 %s", r.Method)
		}
	}))
	defer server.Close()
	store := newSightCoreEventStore(t)
	db := store.DB
	check(db.AutoMigrate(&ipc.Channel{}, &event.Event{}, &event.Action{}, &event.AlarmReport{}, &event.EvidenceTask{}, &event.MediaCleanupTask{}))
	bridge := sightCoreBridge{store: store}
	core := event.NewCore(eventdb.NewDB(db), nil)
	token, source, release := uuid.NewString(), uuid.NewString(), uuid.NewString()
	_, err := store.Save(ctx, sc.ConnectionWrite{BaseRevision: 1, Enabled: true, BaseURL: server.URL, ServiceToken: &token, LeaseSeconds: 60, RequestTimeoutSeconds: 5, UploadTimeoutSeconds: 60}, "test")
	check(err)
	check(db.Create(&ipc.Channel{ID: "channel", DID: "cam"}).Error)
	check(db.Create(&sc.Binding{ChannelID: "channel", SourceID: source, Fence: true}).Error)
	check(db.Create(&sc.Release{ID: release, SourceID: source, ChannelID: "channel", Policy: `{"copy_images":true}`}).Error)
	send := func(incident string, seq int, ids ...string) int64 {
		t.Helper()
		status := "open"
		if seq > 1 {
			status = "active"
		}
		var evidence []map[string]any
		for i, id := range ids {
			evidence = append(evidence, map[string]any{"state": "ready", "kind": []string{"original", "annotated", "crop"}[i%3], "artifact_id": id, "sha256": hex.EncodeToString(digest[:]), "size_bytes": data.Len()})
		}
		raw, err := json.Marshal(map[string]any{"source_id": source, "incident_id": incident, "client_release_ref": release, "transition_id": uuid.NewString(), "sequence": seq, "status": status, "occurred_at": time.Now().UTC(), "evidence": evidence})
		check(err)
		check(store.Ingest(raw, nil))
		check(store.Ingest(raw, nil))
		var row sc.Incident
		check(db.Where("id = ?", incident).Take(&row).Error)
		if row.Sequence != int64(seq) {
			t.Fatal("变化序号未推进")
		}
		return row.EventID
	}
	remove := func(id int64) {
		t.Helper()
		_, err := core.DeleteEvent(ctx, id)
		check(err)
	}
	file := func(id string) string { return filepath.Join("configs", "events", "sightcore", id+".jpg") }
	assertImages := func(want bool, ids ...string) {
		t.Helper()
		for _, id := range ids {
			for _, path := range []string{file(id), thumbnail.Path(file(id))} {
				_, err := os.Stat(path)
				if want && err != nil || !want && !os.IsNotExist(err) {
					t.Fatalf("%s 应存在=%v，实际错误 %v", path, want, err)
				}
			}
		}
	}

	// 下载暂停时删除，首张不能发布，后续任务和迟到变化都不得再次下载。
	incident := uuid.NewString()
	id := send(incident, 1, slow, uuid.NewString())
	done := make(chan struct{})
	go func() { defer close(done); bridge.copyEvidence(ctx) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("转存未开始")
	}
	_, err = core.DeleteEvent(ctx, id)
	close(resume)
	<-done
	check(err)
	send(incident, 2, uuid.NewString())
	bridge.copyEvidence(ctx)
	var cancelled sc.Evidence
	check(db.Where("id = ?", slow).Take(&cancelled).Error)
	if gets.Load() != 1 || acks.Load() != 0 || cancelled.Status != "cancelled" {
		t.Fatal("删除后仍转存或确认图片")
	}
	assertImages(false, slow)

	// 同一事件跨帧转存。先删普通事件时保留裁剪图，先删来源事件时保留被引用的原图。
	incident = uuid.NewString()
	ids := []string{uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()}
	id = send(incident, 1, ids[:3]...)
	bridge.copyEvidence(ctx)
	send(incident, 2, ids[3])
	bridge.copyEvidence(ctx)
	for _, id := range ids {
		_, err := thumbnail.Ensure(ctx, file(id))
		check(err)
	}
	first := event.Event{ImagePath: "sightcore/" + ids[2] + ".jpg"}
	last := event.Event{ImagePath: "sightcore/" + ids[0] + ".jpg"}
	check(db.Create(&first).Error)
	check(db.Create(&last).Error)
	remove(first.ID)
	assertImages(true, ids...)
	remove(id)
	assertImages(false, ids[1:]...)
	assertImages(true, ids[0])
	remove(last.ID)
	assertImages(false, ids[0])

	// 首批全失败时，下一批仍有机会处理后续正常图片。
	reject.Store(true)
	for i := range 8 {
		send(uuid.NewString(), 1, fmt.Sprintf("10000000-0000-4000-8000-%012d", i))
	}
	send(uuid.NewString(), 1, good)
	before := gets.Load()
	bridge.copyEvidence(ctx)
	if gets.Load()-before != 8 {
		t.Fatal("单轮转存数量异常")
	}
	assertImages(false, good)
	bridge.copyEvidence(ctx)
	_, err = os.Stat(file(good))
	check(err)
}
