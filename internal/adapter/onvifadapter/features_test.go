package onvifadapter

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/icedeng/VisionNexus/internal/onvifwire"
)

func TestProfileRolesBySource(t *testing.T) {
	r := []Profile{{Source: "a", Width: 640, Height: 360}, {Source: "b", Width: 320, Height: 200}, {Source: "a", Width: 1920, Height: 1080}}
	classifyProfiles(r)
	if r[0].Role != "sub" || r[1].Role != "" || r[2].Role != "main" {
		t.Fatal(r)
	}
}
func TestRecordingCatalogAndReplay(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		env, err := onvifwire.Parse(b)
		if err != nil || !env.Authenticated("reader", "pass") {
			w.WriteHeader(401)
			return
		}
		op := env.Operation()
		var content string
		switch op.Tag {
		case "GetRecordings":
			content = `<RecordingItem><RecordingToken>card</RecordingToken><Configuration><Source><SourceId>camera</SourceId><Name>SD</Name></Source></Configuration></RecordingItem>`
		case "GetRecordingInformation":
			content = `<RecordingInformation><EarliestRecording>2026-01-01T01:00:00Z</EarliestRecording><LatestRecording>2026-01-01T02:00:00Z</LatestRecording></RecordingInformation>`
		case "GetReplayUri":
			if onvifwire.Text(op, "RecordingToken") != "card" || onvifwire.Text(op, "StreamSetup/Transport/Protocol") != "RTSP" {
				t.Error("wrong replay request")
			}
			content = `<Uri>rtsp://other.invalid:8554/card</Uri>`
		default:
			w.WriteHeader(400)
			return
		}
		io.WriteString(w, "<Envelope><Body><"+op.Tag+"Response>"+content+"</"+op.Tag+"Response></Body></Envelope>")
	}))
	defer srv.Close()
	ctx := context.Background()
	c := soapCamera{http: srv.Client(), config: deviceConfig{"test.invalid:80", "reader", "pass"}, endpoints: map[string]string{"trc": srv.URL, "tse": srv.URL, "trp": srv.URL}}
	rows, err := c.recordings(ctx)
	if err != nil || len(rows) != 1 || rows[0].Name != "SD" || rows[0].Start == "" || rows[0].End == "" {
		t.Fatal(rows, err)
	}
	if _, err = c.replayURL(ctx, "other"); err == nil {
		t.Fatal("unknown token")
	}
	raw, err := c.replayURL(ctx, "card")
	if err != nil || !strings.HasSuffix(raw, "@test.invalid:8554/card") {
		t.Fatal("unexpected replay target")
	}
}
