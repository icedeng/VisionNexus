package push

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/icedeng/VisionNexus/internal/core/event"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (fn transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }
func TestDeliveryDecisions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, sample := range []struct {
			responses []int
			attempts  int
		}{{[]int{201}, 1}, {[]int{403, 200}, 1}, {[]int{408, 429, 204}, 3}, {[]int{503, 500, 502, 200}, 3}} {
			endpoint, secret := extractSecret("http://example.invalid/path?secret=sample%2Btest&node=west")
			var bodies []string
			transport := transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != "POST" || r.URL.RawQuery != "node=west" || r.Header.Get("Secret") != "sample+test" || r.Header.Get("Content-Type") != "application/json" {
					t.Fatal("通知头或查询串变化")
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				var payload map[string]any
				if err := json.Unmarshal(raw, &payload); err != nil || len(payload) != 8 || payload["cid"] != "channel" || payload["zones"] != "[]" {
					t.Fatal("通知字段变化", err)
				}
				status := sample.responses[len(bodies)]
				bodies = append(bodies, string(raw))
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(""))}, nil
			})
			sink := worker{client: &http.Client{Transport: transport}, url: endpoint, secret: secret, maxRetry: 2}
			sink.sendWithRetry(&event.Event{CID: "channel", Zones: "[]"})
			if len(bodies) != sample.attempts || len(slices.Compact(bodies)) != 1 {
				t.Fatal("重试次数或负载变化", sample)
			}
		}
	})
}
