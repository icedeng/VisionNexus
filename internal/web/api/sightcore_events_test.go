package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	sc "github.com/icedeng/VisionNexus/internal/core/sightcore"
	"gorm.io/gorm"
)

func newSightCoreEventStore(t *testing.T) *sc.Store {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	store, err := sc.New(db, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestSightCoreSinglePlatformConnection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/identity" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") == "Bearer legacy" {
			json.NewEncoder(w).Encode(map[string]string{"integration_id": uuid.NewString()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"credential_id": uuid.NewString(), "scopes": []string{"sources:read", "sources:write", "models:read", "events:read"}})
	}))
	defer server.Close()
	ctx := t.Context()
	token := uuid.NewString()
	input := sc.ConnectionWrite{BaseRevision: 1, Enabled: true, BaseURL: server.URL, ServiceToken: &token, LeaseSeconds: 60, RequestTimeoutSeconds: 5, UploadTimeoutSeconds: 60}
	for _, row := range []any{&sc.Binding{ChannelID: "channel", SourceID: uuid.NewString()}, &sc.SyncState{ID: 1, LastChangeSeq: 8}} {
		orphan := newSightCoreEventStore(t)
		if err := orphan.DB.Create(row).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := orphan.Save(ctx, input, "test"); err == nil {
			t.Fatal("接管了归属不明的历史数据")
		}
	}
	store := newSightCoreEventStore(t)
	save := func() {
		t.Helper()
		cfg, err := store.Save(ctx, input, "test")
		if err != nil || !cfg.SinglePlatform() {
			t.Fatalf("保存单平台连接失败 %v", err)
		}
		input.BaseRevision = cfg.Revision
	}
	save()
	if err := store.DB.Create(&sc.Binding{ChannelID: "channel", SourceID: uuid.NewString()}).Error; err != nil {
		t.Fatal(err)
	}
	token = uuid.NewString()
	save()
	reject := func(in sc.ConnectionWrite) {
		t.Helper()
		if _, err := store.Save(ctx, in, "test"); err == nil {
			t.Fatal("错误允许改变连接归属或保存管理令牌")
		}
		cfg, err := store.Connection(ctx)
		if err != nil || cfg.Revision != input.BaseRevision || !cfg.SinglePlatform() {
			t.Fatal("拒绝保存后原连接已变化")
		}
	}
	legacy := "legacy"
	attempt := input
	attempt.ServiceToken = &legacy
	reject(attempt)
	attempt = input
	attempt.AdminToken = &token
	reject(attempt)
	input.Enabled = false
	save()
	attempt = input
	attempt.BaseURL = "https://other.invalid"
	reject(attempt)
}

func TestSightCoreForeignSourceCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name, ref string
		wantCalls int32
	}{
		{"foreign", "another:camera", 1}, {"pending", "visionnexus:channel", 1}, {"unknown", "", 1}, {"mismatched", "another:camera", 1}, {"unavailable", "", 1}, {"duplicate sequence", "another:camera", 1}, {"legacy", "another:camera", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := uuid.NewString()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				encoder := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/identity":
					if tc.name == "legacy" {
						encoder.Encode(map[string]string{"integration_id": uuid.NewString()})
						return
					}
					encoder.Encode(map[string]any{"credential_id": uuid.NewString(), "scopes": []string{"sources:read", "sources:write", "models:read", "events:read"}})
				case "/v1/event-changes":
					items := []map[string]any{}
					for _, seq := range []int{5, 6} {
						if tc.name == "duplicate sequence" {
							seq = 5
						}
						items = append(items, map[string]any{"change_seq": seq, "transition": sc.Transition{TransitionID: uuid.NewString(), IncidentID: uuid.NewString(), SourceID: source, Sequence: 1, Status: "open", OccurredAt: time.Now().UTC()}})
					}
					encoder.Encode(map[string]any{"cursor": "next", "after_change_seq": 6, "items": items})
				case "/v1/sources/" + source:
					calls.Add(1)
					if tc.name == "unavailable" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					id := source
					if tc.name == "mismatched" {
						id = uuid.NewString()
					}
					encoder.Encode(map[string]string{"id": id, "external_source_ref": tc.ref})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			store := newSightCoreEventStore(t)
			token := uuid.NewString()
			_, err := store.Save(t.Context(), sc.ConnectionWrite{BaseRevision: 1, Enabled: true, BaseURL: server.URL, ServiceToken: &token, LeaseSeconds: 60, RequestTimeoutSeconds: 5, UploadTimeoutSeconds: 60}, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := store.DB.Create(&sc.SyncState{ID: 1, LastChangeSeq: 4, Cursor: "previous"}).Error; err != nil {
				t.Fatal(err)
			}
			bridge := sightCoreBridge{store: store}
			bridge.pullEvents(t.Context())
			var state sc.SyncState
			if err := store.DB.First(&state, 1).Error; err != nil {
				t.Fatal(err)
			}
			status, seq, cursor := "blocked", int64(4), "previous"
			if tc.name == "foreign" {
				status, seq, cursor = "ready", 6, "next"
			}
			if state.Status != status || state.LastChangeSeq != seq || state.Cursor != cursor || calls.Load() != tc.wantCalls {
				t.Fatalf("同步结果 %s，序号 %d，来源查询 %d 次", state.Status, state.LastChangeSeq, calls.Load())
			}
		})
	}
}

func TestSightCoreClosedFrameImage(t *testing.T) {
	t.Chdir(t.TempDir())
	var data bytes.Buffer
	if err := jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data.Bytes())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/identity":
			json.NewEncoder(w).Encode(map[string]string{"integration_id": uuid.NewString()})
		case r.Method == http.MethodGet:
			w.Write(data.Bytes())
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		name, frame, kind string
		late, show        bool
	}{
		{"stored", "f1", "annotated", false, true},
		{"delayed", "f1", "annotated", true, true},
		{"new frame", "f2", "annotated", false, false},
		{"delayed different frame", "f2", "original", true, false},
		{"unknown frame", "", "original", true, false},
		{"crop", "f1", "crop", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			store := newSightCoreEventStore(t)
			db := store.DB
			check(db.AutoMigrate(&ipc.Channel{}, &event.Event{}))
			token := uuid.NewString()
			_, err := store.Save(t.Context(), sc.ConnectionWrite{BaseRevision: 1, Enabled: true, BaseURL: server.URL, ServiceToken: &token, LeaseSeconds: 60, RequestTimeoutSeconds: 5, UploadTimeoutSeconds: 60}, "test")
			check(err)
			bridge := sightCoreBridge{store: store}
			source, release, incident, artifact := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
			check(db.Create(&ipc.Channel{ID: "channel", DID: "cam"}).Error)
			check(db.Create(&sc.Binding{ChannelID: "channel", SourceID: source, Fence: true}).Error)
			check(db.Create(&sc.Release{ID: release, SourceID: source, ChannelID: "channel", Policy: `{"copy_images":true}`}).Error)
			msg := map[string]any{
				"source_id": source, "incident_id": incident, "client_release_ref": release,
				"transition_id": uuid.NewString(), "sequence": 1, "status": "open", "occurred_at": time.Now().UTC(),
				"frame": map[string]string{"frame_id": "f1"},
				"evidence": []map[string]any{{
					"state": "ready", "kind": tc.kind, "artifact_id": artifact,
					"sha256": hex.EncodeToString(digest[:]), "size_bytes": data.Len(),
				}},
			}
			send := func() {
				t.Helper()
				raw, err := json.Marshal(msg)
				check(err)
				check(store.Ingest(raw, nil))
			}
			send()
			if !tc.late {
				bridge.copyEvidence(t.Context())
			}
			msg["transition_id"], msg["sequence"], msg["status"] = uuid.NewString(), 2, "closed"
			msg["frame"], msg["evidence"] = map[string]string{"frame_id": tc.frame}, nil
			send()
			if tc.late {
				bridge.copyEvidence(t.Context())
			}
			var file sc.Evidence
			check(db.First(&file).Error)
			var row event.Event
			check(db.First(&row).Error)
			want := ""
			if tc.show {
				want = "sightcore/" + artifact + ".jpg"
			}
			if row.ImagePath != want || file.Status != "transferred" || file.Sequence != 1 {
				t.Fatalf("主图 %q，期望 %q，转存状态 %s，证据序号 %d", row.ImagePath, want, file.Status, file.Sequence)
			}
		})
	}
}
