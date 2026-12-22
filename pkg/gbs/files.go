package gbs

import (
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/icedeng/VisionNexus/pkg/gbs/m"
	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
)

// RecordList 是兼容录制接口的临时索引，独立于平台录像数据库。
var RecordList apiRecordList

type apiRecordList struct {
	l     sync.RWMutex
	items map[string]*apiRecordItem
}
type apiRecordItem struct {
	id    string
	query string
	clos  chan struct{}

	mu       sync.Mutex
	cfg      *m.Config
	location string
	received bool
	stopped  bool
	notified bool
}

func (index *apiRecordList) Get(id string) (item *apiRecordItem, exists bool) {
	index.l.RLock()
	defer index.l.RUnlock()
	item, exists = index.items[id]
	return
}
func (index *apiRecordList) Start(id string, args url.Values) *apiRecordItem {
	// 调用方可在返回后复用参数，自动停止必须使用启动时的同一组值。
	item := &apiRecordItem{id: sip.RandString(32), query: args.Encode(), clos: make(chan struct{})}
	index.l.Lock()
	defer index.l.Unlock()
	if index.items == nil {
		index.items = make(map[string]*apiRecordItem)
	}
	if previous := index.items[id]; previous != nil {
		close(previous.clos)
	}
	index.items[id] = item
	return item
}
func (index *apiRecordList) Stop(id string) {
	index.l.Lock()
	defer index.l.Unlock()
	if item := index.items[id]; item != nil {
		close(item.clos)
		delete(index.items, id)
	}
}

func (item *apiRecordItem) Start() (string, any) {
	cfg := legacyConfig()
	if cfg == nil || cfg.Record.Recordmax <= 0 {
		return m.StatusSysERR, errors.New("config record max time invalid.")
	}
	if err := recordCommand(cfg, "startRecord", item.query); err != nil {
		return m.StatusParamsERR, err
	}
	item.mu.Lock()
	item.cfg = cfg
	item.mu.Unlock()
	go item.watch(time.Duration(cfg.Record.Recordmax) * time.Second)
	return m.StatusSucc, item.id
}
func (item *apiRecordItem) watch(limit time.Duration) {
	expiry := time.NewTimer(limit)
	defer expiry.Stop()
	select {
	case <-item.clos:
		return
	case <-expiry.C:
	}
	// 定时器和取消信号同时就绪时优先取消。停止请求一旦发出，移除索引不再丢弃结果。
	select {
	case <-item.clos:
		return
	default:
	}
	if status, _ := item.Stop(); status != m.StatusSucc {
		return
	}
	item.mu.Lock()
	defer item.mu.Unlock()
	item.stopped = true
	item.notifyIfReadyLocked()
}
func (item *apiRecordItem) Stop() (string, any) {
	item.mu.Lock()
	if item.cfg == nil {
		item.cfg = legacyConfig()
	}
	cfg := item.cfg
	item.mu.Unlock()
	if recordCommand(cfg, "stopRecord", item.query) == nil {
		return m.StatusSucc, ""
	}
	return m.StatusSysERR, ""
}
func (item *apiRecordItem) Resp(location string) {
	item.mu.Lock()
	defer item.mu.Unlock()
	if item.received {
		return
	}
	item.location, item.received = location, true
	item.notifyIfReadyLocked()
}

// 自动停止与首次文件回调可以任意先后到达，无需让协程持续等待。
func (item *apiRecordItem) notifyIfReadyLocked() {
	if !item.stopped || !item.received || item.notified {
		return
	}
	item.notified = true
	go notifyWithConfig(item.cfg, notifyRecordStop(item.cfg, item.location, nil))
}

// 历史文件接口未绑定存储。保留调用入口，禁止由此触发录像清理。
func (*apiRecordItem) Down(string) {}
func ClearFiles()                  {}

// Files 保留对外序列化字段。
type Files struct {
	Start  int64  `json:"start" bson:"start"`
	End    int64  `json:"end" bson:"end"`
	Stream string `json:"stream" bson:"stream"`
	FID    string `json:"fid" bson:"fid"`
	Status int    `json:"status" bson:"status"`
	File   string `json:"file" bson:"file"`
	Clear  bool   `json:"clear" bson:"clear"`
}
