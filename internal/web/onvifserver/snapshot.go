package onvifserver

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
)

type Snapshot func(context.Context, string) ([]byte, error)

func (p *StreamProvider) signature(id, expires string) string {
	hash := hmac.New(sha256.New, []byte(p.conf.Server.ONVIF.Password))
	hash.Write([]byte("onvif-snapshot\x00" + id + "\x00" + expires))
	return base64.RawURLEncoding.EncodeToString(hash.Sum(nil))
}
func (p *StreamProvider) GetSnapshotURI(id, host string) string {
	ch, online := p.lookup(id)
	if p.image == nil || p.conf.Server.ONVIF.Password == "" || ch == nil || (!ch.IsRTSP() && !ipc.ChannelReachable(ch, online)) {
		return ""
	}
	expires := strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10)
	query := url.Values{"id": {id}, "expires": {expires}, "sig": {p.signature(id, expires)}}
	return "http://" + host + "/onvif/snapshot?" + query.Encode()
}
func (p *StreamProvider) snapshot(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, expires := q.Get("id"), q.Get("expires")
	end, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || id == "" || p.image == nil || p.conf.Server.ONVIF.Password == "" || time.Now().Unix() >= end || !hmac.Equal([]byte(q.Get("sig")), []byte(p.signature(id, expires))) {
		w.WriteHeader(403)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	img, err := p.image(ctx, id)
	if err != nil || http.DetectContentType(img) != "image/jpeg" {
		w.WriteHeader(502)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(img)
}
