package push

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/system"
)

const (
	defaultMaxRetry   = 3
	defaultBufferSize = 64
	baseDelay         = time.Second
	maxDelay          = 10 * time.Second
)

// Dispatcher 告警事件分发接口，供 event.Core 依赖注入使用
type Dispatcher interface {
	Dispatch(ctx context.Context, ev *event.Event)
}

// Notifier 只在入队时持锁，各目标独立投递。关闭后清空目标列表。
type Notifier struct {
	mu      sync.RWMutex
	targets []*worker
	pending sync.WaitGroup
	client  *http.Client
}

type worker struct {
	url, secret string
	client      *http.Client
	maxRetry    int
	queue       chan *event.Event
}

func NewNotifier(targets []string, maxRetry, bufferSize int) *Notifier {
	if bufferSize < 1 {
		bufferSize = defaultBufferSize
	}
	if maxRetry < 1 {
		maxRetry = defaultMaxRetry
	}
	n := &Notifier{client: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 50}, Timeout: 10 * time.Second}}
	for _, endpoint := range targets {
		address, key := extractSecret(endpoint)
		target := &worker{url: address, secret: key, client: n.client, maxRetry: maxRetry, queue: make(chan *event.Event, bufferSize)}
		n.targets = append(n.targets, target)
		n.pending.Go(func() {
			for item := range target.queue {
				target.sendWithRetry(item)
			}
		})
	}
	return n
}

func extractSecret(raw string) (string, string) {
	addr, err := url.Parse(raw)
	if err != nil {
		return raw, ""
	}
	params := addr.Query()
	key := params.Get("secret")
	delete(params, "secret")
	addr.RawQuery = params.Encode()
	return addr.String(), key
}
func (n *Notifier) Dispatch(ctx context.Context, ev *event.Event) {
	if ev == nil || n == nil {
		return
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	for i, target := range n.targets {
		select {
		case target.queue <- ev:
		default:
			slog.WarnContext(ctx, "webhook buffer full, event dropped", "target", i)
		}
	}
}
func (n *Notifier) Close() {
	if n == nil {
		return
	}
	n.mu.Lock()
	for _, target := range n.targets {
		close(target.queue)
	}
	n.targets = nil
	n.mu.Unlock()
	n.pending.Wait()
	if n.client != nil {
		n.client.CloseIdleConnections()
	}
}

// webhookPayload 推送给外部 visionnexus 实例的事件 payload
// ImageBase64 携带图片 base64 编码内容，接收方解码后落盘，避免文件路径跨实例失效
type webhookPayload struct {
	DID         string   `json:"did"`
	CID         string   `json:"cid"`
	StartedAt   orm.Time `json:"started_at"`
	EndedAt     orm.Time `json:"ended_at"`
	Label       string   `json:"label"`
	Score       float32  `json:"score"`
	Zones       string   `json:"zones"`
	Model       string   `json:"model"`
	ImageBase64 string   `json:"image_base64,omitempty"` // base64 编码图片，为空则无图片
}

func buildPayload(ev *event.Event) *webhookPayload {
	body := &webhookPayload{DID: ev.DID, CID: ev.CID, Label: ev.Label, Model: ev.Model, Zones: ev.Zones, Score: ev.Score, StartedAt: ev.StartedAt, EndedAt: ev.EndedAt}
	if ev.ImagePath == "" {
		return body
	}
	file, err := os.ReadFile(filepath.Join(system.Getwd(), "configs", "events", ev.ImagePath))
	if err == nil {
		body.ImageBase64 = base64.StdEncoding.EncodeToString(file)
	} else {
		slog.Warn("webhook: read image failed, sending without image", "err", err)
	}
	return body
}

func (w *worker) sendWithRetry(ev *event.Event) {
	data, err := json.Marshal(buildPayload(ev))
	if err != nil {
		slog.Error("webhook: marshal event failed", "err", err)
		return
	}
	for attempt := 0; ; attempt++ {
		status, err := w.doPost(data)
		if err == nil {
			switch status / 100 {
			case 2:
				return
			case 4:
				if status != http.StatusRequestTimeout && status != http.StatusTooManyRequests {
					slog.Error("webhook push permanent failure", "status_code", status)
					return
				}
			}
		}
		if attempt >= w.maxRetry {
			slog.Error("webhook push exhausted retries", "status_code", status, "max_retry", w.maxRetry)
			return
		}
		slog.Warn("webhook push retry", "attempt", attempt+1, "status_code", status, "max_retry", w.maxRetry)
		time.Sleep(calcDelay(attempt))
	}
}
func (w *worker) doPost(data []byte) (int, error) {
	req, err := http.NewRequest(http.MethodPost, w.url, bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	if w.secret != "" {
		req.Header.Set("Secret", w.secret)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := w.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	return res.StatusCode, nil
}
func calcDelay(attempt int) time.Duration {
	delay := baseDelay
	for attempt > 0 && delay < maxDelay {
		delay *= 2
		attempt--
	}
	return time.Duration(float64(min(delay, maxDelay)) * (0.75 + rand.Float64()/2))
}
