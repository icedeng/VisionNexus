package api

import (
	"strings"
	"testing"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/ixugo/goddd/pkg/orm"
)

func TestHistoricalPlaylistContract(t *testing.T) {
	api := RecordingAPI{}
	var records []*recording.Recording
	if api.generateM3U8WithToken(records, "", "") != "" {
		t.Fatal("空列表")
	}
	for i, sec := range []int64{5, 1, 1} {
		item := &recording.Recording{Duration: 3, StartedAt: orm.Time{Time: time.Unix(sec, 0)}}
		item.ID = int64(i + 1)
		records = append(records, item)
	}
	text := api.generateM3U8WithToken(records, "https://example.invalid", "a+b &")
	if records[0].ID != 1 || strings.Contains(text, "example.invalid") || strings.Count(text, "#EXT-X-DISCONTINUITY") != 2 || !strings.Contains(text, "#EXT-X-ENDLIST") || !strings.Contains(text, "#EXT-X-PLAYLIST-TYPE:VOD") {
		t.Fatal(text)
	}
	for index, id := range []string{"2", "3", "1"} {
		prefix, rest, ok := strings.Cut(text, "/recordings/"+id+"/file?token=a%2Bb+%26")
		if !ok || strings.Count(prefix, "#EXT-X-DISCONTINUITY") != min(index, 1) {
			t.Fatal(text)
		}
		text = rest
	}
	if api.generateM3U8VideoOnly(records, "", "") != "" {
		t.Fatal("纯视频入口意外启用")
	}
}
