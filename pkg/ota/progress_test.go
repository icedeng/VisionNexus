package ota

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestProgressAndFinalCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		updates := make(chan [2]int64, 3)
		r := NewProgressReader(4, strings.NewReader("abcd"), func(n, total int64) { updates <- [2]int64{n, total} })
		if _, err := io.ReadFull(r, make([]byte, 2)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(101 * time.Millisecond)
		if got := <-updates; got != [2]int64{2, 4} {
			t.Fatal(got)
		}
		if rest, err := io.ReadAll(r); err != nil || string(rest) != "cd" {
			t.Fatal(err)
		}
		r.Close()
		if got := <-updates; got != [2]int64{4, 4} {
			t.Fatal(got)
		}
	})
}
func TestReleaseCompatibility(t *testing.T) {
	for _, repo := range []string{"org/repo", "https://github.com/org/repo", "http://api.github.com/repos/org/repo"} {
		o := NewOTA(repo, "app file")
		if o.getDownloadLink() != "https://github.com/org/repo/releases/latest/download/app%20file" || o.SetProgressCallback(nil).Download() != o || o.Error() != nil {
			t.Fatal(repo)
		}
	}
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	for _, status := range []int{404, 200} {
		http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Accept") != "application/vnd.github+json" {
				t.Fatal("请求头变化")
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("{"))}, nil
		})
		_, _, err := NewOTA("org/repo", "app").GetLastVersion()
		if err == nil || status == 404 && !strings.Contains(err.Error(), "404") || status == 200 && !strings.Contains(err.Error(), "解析响应失败") {
			t.Fatal(err)
		}
	}
}
