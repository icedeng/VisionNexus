package api

import (
	"context"
	"crypto/subtle"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/data"
	"github.com/icedeng/VisionNexus/internal/upgrader"
)

func (uc *Usecase) upgradeTarget(ctx context.Context) upgrader.Target {
	h, _ := uc.getHealth(nil, nil)
	mode := os.Getenv("VISIONNEXUS_DEPLOYMENT")
	switch mode {
	case "quick", "standalone", "production", "native", "development":
	default:
		mode = ""
		if uc.Conf.Debug {
			mode = "development"
		}
	}
	t := upgrader.Target{Version: h.Version, Build: h.GitHash, Mode: mode, Architecture: runtime.GOARCH, OS: runtime.GOOS, RequiredSchema: data.SchemaVersion}
	if uc.DB != nil {
		t.Database = uc.DB.Name()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if db, e := uc.DB.DB(); e == nil {
			var v string
			if db.QueryRowContext(ctx, "SELECT version FROM versions ORDER BY id DESC LIMIT 1").Scan(&v) == nil {
				t.Schema = strings.TrimPrefix(v, "v")
			}
		}
	}
	return t
}
func (uc *Usecase) upgradeActivity(ctx context.Context) (b upgrader.Activity) {
	if uc.DB == nil || uc.SipServer == nil || uc.SMSAPI.smsCore.NodeManager == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	db := uc.DB.WithContext(ctx)
	if db.Model(&event.EvidenceTask{}).Where("state IN ?", []string{"queued", "working"}).Count(&b.Evidence).Error != nil {
		return
	}
	b.Voice, b.Downloads = uc.SipServer.UpgradeActivity()
	var nodes []sms.MediaServer
	if db.Where("disabled = ?", false).Find(&nodes).Error != nil || len(nodes) != 1 {
		return
	}
	core := uc.SMSAPI.smsCore
	node := &nodes[0]
	if !core.IsOnline(node.ID) {
		return
	}
	list, e := core.GetMediaListContext(ctx, node)
	if e != nil || list == nil || list.Code != 0 {
		return
	}
	readers := map[string]int{}
	recording := map[string]bool{}
	for _, item := range list.Data {
		k := item.Vhost + "/" + item.App + "/" + item.Stream
		readers[k] = max(readers[k], item.TotalReaderCount, item.ReaderCount)
		if item.IsRecordingMP4 || item.IsRecordingHLS {
			recording[k] = true
		}
	}
	b.Streams = len(readers)
	b.Recordings = len(recording)
	for _, n := range readers {
		b.Previews += n
	}
	b.Known = true
	return
}

// 仅持有站点探测凭据的代理可临时暂停入口。代理中断时租约自动失效。
func (uc *Usecase) upgradeProbe(c *gin.Context) {
	socket := os.Getenv("VISIONNEXUS_UPGRADER_SOCKET")
	if socket == "" {
		c.Status(404)
		return
	}
	file := os.Getenv("VISIONNEXUS_PROBE_TOKEN_FILE")
	if file == "" {
		file = filepath.Join(filepath.Dir(socket), "probe.token")
	}
	b, err := os.ReadFile(file)
	if err != nil || len(b) != 64 || subtle.ConstantTimeCompare(b, []byte(c.GetHeader("X-Upgrade-Probe"))) != 1 {
		c.Status(403)
		return
	}
	action, _ := io.ReadAll(io.LimitReader(c.Request.Body, 16))
	switch string(action) {
	case "freeze":
		uc.upgradeUntil.Store(time.Now().Add(90 * time.Second).Unix())
	case "release":
		uc.upgradeUntil.Store(0)
	case "read", "verify-agent":
	default:
		c.Status(400)
		return
	}
	ctx := c.Request.Context()
	p := upgrader.Probe{Target: uc.upgradeTarget(ctx), Activity: uc.upgradeActivity(ctx), Guard: os.Getenv("VISIONNEXUS_SCHEMA_GUARD")}
	if p.Mode == "native" && (os.Getenv("DB_NAME") != "" || os.Getenv("VISIONNEXUS_DATABASE_DSN") != "") {
		c.JSON(409, gin.H{"msg": "原生部署覆盖了数据库路径，需人工维护"})
		return
	}
	if string(action) == "verify-agent" {
		status, state := uc.upgrade.Status(ctx, p.Target)
		if state != "ready" || !status.Verified {
			c.Status(409)
			return
		}
		p.AgentSHA = status.BinarySHA256
	}
	uc.upgrade.Authorize(&p)
	c.JSON(200, p)
}
func (uc *Usecase) withUpgradeGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if uc.upgradeUntil.Load() > time.Now().Unix() && p != "/health" && !strings.HasPrefix(p, "/web/") && !strings.HasPrefix(p, "/app/upgrade/") {
			http.Error(w, "应用正在切换版本，请稍后重试", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}
