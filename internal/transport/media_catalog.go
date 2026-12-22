package transport

import (
	"context"
	"encoding/hex"
	"errors"
	"time"
)

// 分包组装只在信令接收协程内执行，每个连接至多缓存一组、64 KiB。
type catalogParts struct {
	seq    uint16
	expiry time.Time
	pieces [][]byte
	count  int
}

func (v *session) mergeCatalog(m *message, total, index uint16) (bool, error) {
	if total < 1 || total > 64 || index == 0 || index > total || len(m.body) == 0 {
		return false, invalid
	}
	p := v.parts
	if p == nil || p.seq != m.seq || time.Now().After(p.expiry) {
		p = &catalogParts{seq: m.seq, expiry: time.Now().Add(12 * time.Second), pieces: make([][]byte, total)}
		v.parts = p
	}
	if len(p.pieces) != int(total) {
		return false, invalid
	}
	if p.pieces[index-1] == nil {
		p.pieces[index-1] = m.body
		p.count++
	}
	if p.count != int(total) {
		return false, nil
	}
	m.body = nil
	for _, part := range p.pieces {
		m.body = append(m.body, part...)
	}
	v.parts = nil
	return true, nil
}

type MediaRange struct {
	Channel int   `json:"channel"`
	Start   int64 `json:"start"`
	End     int64 `json:"end"`
}
type MediaRecord struct {
	MediaRange
	Type    byte   `json:"type"`
	Stream  byte   `json:"stream"`
	Storage byte   `json:"storage"`
	Size    uint32 `json:"size"`
}

var jtClock = time.FixedZone("CST", 8*3600)

func (r MediaRange) times(limit time.Duration) ([]byte, error) {
	start, end := time.Unix(r.Start, 0).In(jtClock), time.Unix(r.End, 0).In(jtClock)
	if r.Channel < 1 || r.Channel > 64 || start.Year() < 2000 || end.Year() > 2099 || !end.After(start) || end.Sub(start) > limit {
		return nil, errors.New("录像通道或时间范围无效")
	}
	return hex.DecodeString(start.Format("060102150405") + end.Format("060102150405"))
}
func catalogTime(data []byte) (int64, error) {
	text, err := bcd(data)
	if err != nil {
		return 0, err
	}
	stamp, err := time.ParseInLocation("20060102150405", "20"+text, jtClock)
	return stamp.Unix(), err
}

type catalogResult struct {
	rows []MediaRecord
	err  error
}
type catalogRequest struct {
	MediaRange
	seq    uint16
	result chan catalogResult
}

func (s *Service) endCatalogLocked(v *session) {
	if v.catalog != nil {
		v.catalog.result <- catalogResult{err: errors.New("录像查询被终端拒绝或连接已断开")}
		v.catalog = nil
	}
}
func (s *Service) acceptCatalog(v *session, body []byte) byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := v.catalog
	if s.sessions[v.sim] != v || q == nil || len(body) < 2 || q.seq != be.Uint16(body) {
		return 1
	}
	rows, err := q.parse(body)
	q.result <- catalogResult{rows, err}
	v.catalog = nil
	if err != nil {
		return 2
	}
	return 0
}
func (q *catalogRequest) parse(body []byte) ([]MediaRecord, error) {
	if len(body) < 6 || (len(body)-6)%28 != 0 || int(be.Uint32(body[2:])) != (len(body)-6)/28 {
		return nil, errors.New("终端返回的录像目录不完整，请缩短时间范围")
	}
	rows := make([]MediaRecord, 0, (len(body)-6)/28)
	for b := body[6:]; len(b) > 0; b = b[28:] {
		start, err := catalogTime(b[1:7])
		if err != nil {
			return nil, invalid
		}
		end, err := catalogTime(b[7:13])
		if err != nil || end <= start || int(b[0]) != q.Channel {
			return nil, invalid
		}
		if end <= q.Start || start >= q.End {
			continue
		}
		rows = append(rows, MediaRecord{MediaRange{int(b[0]), start, end}, b[21], b[22], b[23], be.Uint32(b[24:])})
	}
	return rows, nil
}
func (s *Service) Catalog(ctx context.Context, id string, r MediaRange) ([]MediaRecord, error) {
	times, err := r.times(24 * time.Hour)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	v := s.sessions[id]
	if v == nil || v.catalog != nil {
		s.mu.Unlock()
		return nil, errors.New("终端离线或正在查询录像")
	}
	var row Terminal
	if s.db.WithContext(ctx).Where("sim = ?", id).Take(&row).Error != nil || r.Channel > row.Channels {
		s.mu.Unlock()
		return nil, errors.New("通道未建档")
	}
	// 查询指定通道所有报警、媒体、码流和存储器类型。
	body := append([]byte{byte(r.Channel)}, times...)
	body = append(body, make([]byte, 8)...)
	seq, err := v.send(0x9205, append(body, 3, 0, 0))
	if err != nil {
		s.mu.Unlock()
		return nil, errors.New("录像查询发送失败")
	}
	q := &catalogRequest{r, seq, make(chan catalogResult, 1)}
	v.catalog = q
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if v.catalog == q {
			v.catalog = nil
		}
		s.mu.Unlock()
	}()
	select {
	case out := <-q.result:
		return out.rows, out.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(10 * time.Second):
		return nil, errors.New("终端录像查询超时，请缩短时间范围或检查终端能力")
	}
}
