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
	id          string
	params, req url.Values
	resp        chan string
	clos        chan bool
}

func (index *apiRecordList) Get(id string) (item *apiRecordItem, exists bool) {
	index.l.RLock()
	defer index.l.RUnlock()
	item, exists = index.items[id]
	return
}
func (index *apiRecordList) Start(id string, args url.Values) *apiRecordItem {
	item := &apiRecordItem{id: sip.RandString(32), params: args, clos: make(chan bool, 1), resp: make(chan string, 1)}
	index.l.Lock()
	defer index.l.Unlock()
	index.items[id] = item
	return item
}
func (index *apiRecordList) Stop(id string) {
	index.l.Lock()
	defer index.l.Unlock()
	delete(index.items, id)
}

func (item *apiRecordItem) Start() (string, any) {
	seconds := config.Record.Recordmax
	if seconds <= 0 {
		return m.StatusSysERR, errors.New("config record max time invalid.")
	}
	if err := zlmStartRecord(item.params); err != nil {
		return m.StatusParamsERR, err
	}
	go item.watch(time.Duration(seconds) * time.Second)
	return m.StatusSucc, item.id
}
func (item *apiRecordItem) watch(limit time.Duration) {
	expiry := time.NewTimer(limit)
	defer expiry.Stop()
	select {
	case <-item.clos:
		return
	case <-expiry.C:
		item.Stop()
		location := <-item.resp
		notify(notifyRecordStop(location, item.req))
	}
}
func (item *apiRecordItem) Stop() (string, any) {
	if zlmStopRecord(item.params) == nil {
		return m.StatusSucc, ""
	}
	return m.StatusSysERR, ""
}
func (item *apiRecordItem) Resp(location string) { item.resp <- location }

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
	params url.Values
}
