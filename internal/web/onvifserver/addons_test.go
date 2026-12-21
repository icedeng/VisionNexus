package onvifserver

import (
	"context"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/beevik/etree"
	cam "github.com/icedeng/VisionNexus/internal/adapter/onvifadapter"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

func TestSnapshotSignatureAndProfile(t *testing.T) {
	cfg := conf.DefaultConfig()
	cfg.Server.ONVIF.Password = "test"
	p := StreamProvider{conf: &cfg, image: func(_ context.Context, id string) ([]byte, error) {
		if id != "a" {
			t.Fatal(id)
		}
		return []byte{255, 216, 255, 224, 1}, nil
	}, soap: profileDirectory{channels: []*ipc.Channel{{ID: "a", DID: "d", IsOnline: true}}, devices: map[string]deviceMeta{"d": {online: true}}}}
	if p.GetSnapshotURI("b", "camera") != "" {
		t.Fatal("missing channel")
	}
	raw := p.GetSnapshotURI("a", "camera")
	if raw == "" {
		t.Fatal("missing url")
	}
	u, _ := url.Parse(raw)
	q := u.Query()
	q.Set("id", "b")
	expired := "1"
	for uri, want := range map[string]int{raw: 200, raw + "x": 403, u.Path + "?" + q.Encode(): 403, u.Path + "?id=a&expires=1&sig=" + p.signature("a", expired): 403} {
		w := httptest.NewRecorder()
		p.snapshot(w, httptest.NewRequest("GET", uri, nil))
		if w.Code != want {
			t.Fatal(w.Code, want)
		}
	}
}
func TestPTZMappingAndPermission(t *testing.T) {
	op := etree.NewElement("ContinuousMove")
	v := op.CreateElement("Velocity")
	pt := v.CreateElement("PanTilt")
	pt.CreateAttr("x", "-0.5")
	pt.CreateAttr("y", "1")
	input, ok := ptzInput(op)
	if !ok || input.Action != "left_up" || input.Speed != 255 {
		t.Fatal(input)
	}
	pt.CreateAttr("x", "NaN")
	if _, ok = ptzInput(op); ok {
		t.Fatal("invalid velocity")
	}
	e := &extensions{}
	if _, ok := e.respond(httptest.NewRequest("POST", "/", nil), op, etree.NewElement("Body"), "host"); ok {
		t.Fatal("ptz authorized by default")
	}
}
func TestSearchLifetimeAndPaging(t *testing.T) {
	e := &extensions{subscriptions: map[string]*subscription{}}
	body := etree.NewElement("Body")
	if !e.startSearch(body, []cam.Recording{{Token: "1"}, {Token: "2"}}) {
		t.Fatal()
	}
	key := wire.Text(body, "FindRecordingsResponse/SearchToken")
	op := etree.NewElement("GetRecordingSearchResults")
	wire.Field(op, "SearchToken", key)
	wire.Field(op, "MaxResults", "1")
	for _, want := range []string{"1", "2"} {
		b := etree.NewElement("Body")
		if !e.searchResults(op, b) || wire.Text(b, "GetRecordingSearchResultsResponse/ResultList/RecordingInformation/RecordingToken") != want {
			t.Fatal(want)
		}
	}
	if e.get(key, false, false, false) != nil {
		t.Fatal("search key used as subscription")
	}
	e.mu.Lock()
	e.subscriptions[key].expires = time.Now().Add(-time.Minute)
	e.mu.Unlock()
	if e.searchResults(op, body) {
		t.Fatal("expired search")
	}
}
