package transport

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/icedeng/VisionNexus/internal/conf"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 在线状态只认当前已经鉴权的连接，不从持久记录恢复。
type Terminal struct {
	SIM          string        `gorm:"column:sim;primaryKey;size:20" json:"sim"`
	Name         string        `gorm:"size:96" json:"name"`
	Serial       string        `gorm:"size:30" json:"serial"`
	Channels     int           `json:"channels"`
	Plate        string        `gorm:"size:96" json:"plate"`
	Digest       string        `gorm:"size:64" json:"-"`
	Peer         string        `gorm:"size:64" json:"peer"`
	LastSeen     int64         `json:"last_seen"`
	PositionAt   int64         `json:"position_at"`
	Positioned   bool          `json:"positioned"`
	Latitude     float64       `json:"latitude"`
	Longitude    float64       `json:"longitude"`
	Speed        float64       `json:"speed"`
	Heading      int           `json:"heading"`
	ACC          bool          `gorm:"column:acc" json:"acc"`
	Alarm        string        `gorm:"size:8" json:"alarm"`
	Online       bool          `gorm:"-" json:"online"`
	Registered   bool          `gorm:"-" json:"registered"`
	Registration *Registration `gorm:"-" json:"registration,omitempty"`
}

func (Terminal) TableName() string { return "jt_terminals" }

type Service struct {
	db         *gorm.DB
	cfg        conf.Transport
	Warning    string
	mu         sync.Mutex
	logMu      sync.Mutex
	recent     map[AccessEvent]time.Time
	sessions   map[string]*session
	previews   map[string]*preview
	listeners  []net.Listener
	udp        *net.UDPConn
	alarmReady chan struct{}
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
}

type session struct {
	sim, ip string
	conn    net.Conn
	mu      sync.Mutex
	seq     uint16
	catalog *catalogRequest
	parts   *catalogParts
}

// Models 仅列出部标持久数据，跨库工具复用此清单，无需启动监听或恢复在线会话。
func Models() []any {
	return []any{new(Terminal), new(Registration), new(AccessEvent), new(Position)}
}

func New(db *gorm.DB, cfg conf.Transport) (*Service, error) {
	if db == nil {
		return nil, errors.New("部标设备数据库不可用")
	}
	if os.Getenv("VISIONNEXUS_SCHEMA_GUARD") != "" {
		for _, model := range Models() {
			if !db.Migrator().HasTable(model) {
				return nil, errors.New("升级保护禁止自动创建部标数据表")
			}
		}
	} else if err := db.AutoMigrate(Models()...); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{alarmReady: make(chan struct{}, 1), db: db, cfg: cfg, ctx: ctx, cancel: cancel, sessions: make(map[string]*session), previews: make(map[string]*preview)}
	if cfg.SignalPort == 0 && cfg.MediaPort == 0 {
		return s, nil
	}
	if err := s.listen(); err != nil {
		s.Warning = "部标服务未启动，请检查监听端口和媒体地址"
		slog.Error(s.Warning, "err", err)
	}
	return s, nil
}
func (s *Service) Enabled() bool { return len(s.listeners) > 0 }
func (s *Service) listen() error {
	if s.cfg.SignalPort < 1 || s.cfg.SignalPort > 65535 || s.cfg.MediaPort < 0 || s.cfg.MediaPort > 65535 {
		return errors.New("端口配置无效")
	}
	if s.cfg.MediaPort > 0 {
		ip := net.ParseIP(s.cfg.MediaIP)
		if ip == nil || ip.To4() == nil || ip.IsUnspecified() || ip.IsMulticast() {
			return errors.New("需要设备可达的 IPv4 地址")
		}
	}
	var sockets []net.Listener
	for _, port := range []int{s.cfg.SignalPort, s.cfg.MediaPort} {
		if port == 0 {
			continue
		}
		l, err := net.Listen("tcp4", ":"+strconv.Itoa(port))
		if err != nil {
			for _, v := range sockets {
				v.Close()
			}
			return err
		}
		sockets = append(sockets, l)
	}
	s.listeners = sockets
	for i, l := range sockets {
		s.wg.Go(func() { s.serve(l, i == 1) })
	}
	return nil
}
func (s *Service) Close() {
	s.cancel()
	for _, l := range s.listeners {
		l.Close()
	}
	s.wg.Wait()
}
func (s *Service) serve(l net.Listener, media bool) {
	slots := make(chan struct{}, 256)
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		s.wg.Go(func() {
			defer func() { conn.Close(); <-slots }()
			stop := context.AfterFunc(s.ctx, func() { conn.Close() })
			defer stop()
			if media {
				s.receive(conn)
			} else {
				s.signal(conn)
			}
		})
	}
}
func (s *Service) List(ctx context.Context) ([]Terminal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []Terminal{}
	db := s.db.WithContext(ctx)
	if err := db.Order("sim").Find(&rows).Error; err != nil {
		return nil, err
	}
	var requests []Registration
	if err := db.Find(&requests).Error; err != nil {
		return nil, err
	}
	bySIM := make(map[string]*Registration, len(requests))
	now := time.Now().Unix()
	for i := range requests {
		r := &requests[i]
		if r.expired(now) {
			r.State = "expired"
		}
		bySIM[r.SIM] = r
	}
	for i := range rows {
		rows[i].Online = s.sessions[rows[i].SIM] != nil
		rows[i].Registered = rows[i].Digest != ""
		if !rows[i].Registered {
			rows[i].Registration = bySIM[rows[i].SIM]
		}
	}
	return rows, nil
}

var number = regexp.MustCompile(`^([0-9]{12}|[0-9]{20})$`)
var serialNumber = regexp.MustCompile(`^[A-Za-z0-9_-]{1,30}$`)
var ErrDB = errors.New("部标档案操作失败")

func (s *Service) Save(ctx context.Context, id, name, serial string, channels int, create bool, actor string) error {
	id = normalize(id)
	name = strings.TrimSpace(name)
	serial = strings.TrimSpace(serial)
	if !number.MatchString(id) || !serialNumber.MatchString(serial) || (len(id) == 12 && len(serial) > 7) || name == "" || utf8.RuneCountInString(name) > 96 || channels < 0 || channels > 64 {
		return errors.New("请检查终端号码、设备名称、终端 ID 和通道数量")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db := s.db.WithContext(ctx)
	if create {
		return db.Transaction(func(tx *gorm.DB) error {
			res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Terminal{SIM: id, Name: name, Serial: serial, Channels: channels})
			if res.Error != nil {
				return ErrDB
			}
			if res.RowsAffected == 0 {
				return errors.New("该号码已建档")
			}
			if (AccessEvent{SIM: id, Actor: actor, Stage: "review", Result: "info", Reason: "已建档，等待终端注册"}).save(tx) != nil {
				return ErrDB
			}
			return nil
		})
	}
	var row Terminal
	if db.Where("sim = ?", id).Take(&row).Error != nil {
		return ErrDB
	}
	if row.Serial != serial && row.Digest != "" {
		return errors.New("请先离线并重置注册，再修改终端 ID")
	}
	for _, p := range s.previews {
		if p.session.sim == id && int(p.channel) > channels {
			return errors.New("请先关闭对应通道预览")
		}
	}
	changes := map[string]any{"name": name, "serial": serial, "channels": channels}
	// 更换物理终端时不能把原车辆的最后坐标、车牌和通信状态展示给新车。
	if row.Serial != serial {
		changes["plate"] = ""
		changes["peer"] = ""
		changes["last_seen"] = 0
		changes["position_at"] = 0
		changes["positioned"] = false
		changes["latitude"] = 0
		changes["longitude"] = 0
		changes["speed"] = 0
		changes["heading"] = 0
		changes["acc"] = false
		changes["alarm"] = ""
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if row.Serial != serial {
			if err := tx.Where("sim = ?", id).Delete(&Registration{}).Error; err != nil {
				return ErrDB
			}
			if err := (AccessEvent{SIM: id, Actor: actor, Stage: "review", Result: "info", Reason: "终端 ID 已变更，需重新申请"}).save(tx); err != nil {
				return ErrDB
			}
		}
		if tx.Model(&row).Updates(changes).Error != nil {
			return ErrDB
		}
		return nil
	})
}
func (s *Service) Remove(ctx context.Context, id string, reset bool, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[id] != nil {
		return errors.New("请先让终端离线")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Where("sim = ?", id).Delete(&Registration{}).Error != nil {
			return ErrDB
		}
		reason := "档案已删除"
		if reset {
			// 尚未发码时仅需撤销申请，避免 MySQL 将空值更新计为 0 行而回滚。
			var row Terminal
			if tx.Select("sim", "digest").Where("sim = ?", id).Take(&row).Error != nil {
				return ErrDB
			}
			if row.Digest != "" {
				res := tx.Model(&row).Update("digest", "")
				if res.Error != nil || res.RowsAffected != 1 {
					return ErrDB
				}
			}
			reason = "已重置注册，需重新申请"
		} else {
			res := tx.Where("sim = ?", id).Delete(&Terminal{})
			if res.Error != nil || res.RowsAffected != 1 {
				return ErrDB
			}
		}
		if (AccessEvent{SIM: id, Actor: actor, Stage: "review", Result: "info", Reason: reason}).save(tx) != nil {
			return ErrDB
		}
		return nil
	})
}
func (s *Service) Locate(id string) error {
	s.mu.Lock()
	v := s.sessions[id]
	s.mu.Unlock()
	if v == nil {
		return errors.New("终端离线")
	}
	if _, err := v.send(0x8201, nil); err != nil {
		return errors.New("定位请求发送失败")
	}
	return nil
}
func (v *session) send(kind uint16, body []byte) (uint16, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.seq++
	_ = v.conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
	_, err := v.conn.Write(message{kind, v.seq, v.sim, body}.encode())
	return v.seq, err
}
func digest(value []byte) string { return fmt.Sprintf("%x", sha256.Sum256(value)) }
func (s *Service) authenticate(v *session, m message) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	var row Terminal
	db := s.db.WithContext(s.ctx)
	event := AccessEvent{SIM: m.sim, Peer: v.ip, Stage: "auth", Result: "failed"}
	fail := func(reason string) bool { event.Reason = reason; s.logAccess(event); return false }
	hit := db.Where("sim = ?", m.sim).Limit(1).Find(&row)
	if hit.Error != nil {
		return fail("读取终端档案失败")
	}
	event.Unknown = hit.RowsAffected == 0
	switch {
	case m.kind != 0x0102:
		event.Stage = "session"
		if m.kind == 2 {
			return fail("未鉴权即发送心跳")
		}
		return fail("未鉴权即发送业务报文")
	case event.Unknown:
		return fail("终端未建档，无法鉴权")
	case row.Digest == "":
		return fail("尚未取得鉴权码，请先完成注册")
	case len(m.credential()) == 0:
		return fail("鉴权报文格式错误或鉴权码为空")
	case subtle.ConstantTimeCompare([]byte(row.Digest), []byte(digest(m.credential()))) != 1:
		return fail("鉴权码不匹配，请核对终端保存的鉴权码")
	}
	if db.Model(&row).Updates(map[string]any{"peer": v.ip, "last_seen": time.Now().Unix()}).Error != nil {
		return fail("保存鉴权状态失败")
	}
	event.Result, event.Reason = "success", "鉴权成功，终端上线"
	s.logAccess(event)
	if old := s.sessions[m.sim]; old != nil && old != v {
		s.endLocked(old)
		s.logAccess(AccessEvent{SIM: old.sim, Peer: old.ip, Stage: "session", Result: "info", Reason: "旧连接已由新会话替换"})
		old.conn.Close()
	}
	// 1078 帧只有 6 字节 BCD。若新的信令连接导致来源不再唯一，终止受影响的预览。
	for _, p := range s.previews {
		if p.session != v && mediaKey(p.session.ip, p.session.sim, p.channel) == mediaKey(v.ip, v.sim, p.channel) {
			p.cancel()
		}
	}
	s.sessions[m.sim] = v
	return true
}
func (s *Service) endLocked(v *session) {
	if s.sessions[v.sim] != v {
		return
	}
	delete(s.sessions, v.sim)
	s.endCatalogLocked(v)
	for _, p := range s.previews {
		if p.session == v {
			p.cancel()
		}
	}
}
func (s *Service) signal(conn net.Conn) {
	ip, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
	v := &session{ip: ip, conn: conn}
	r := bufio.NewReader(conn)
	closed := "终端连接已断开"
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.sessions[v.sim] == v {
			s.endLocked(v)
			s.logAccess(AccessEvent{SIM: v.sim, Peer: v.ip, Stage: "session", Result: "info", Reason: closed})
		}
	}()
	authenticated := false
	deadline := time.Now().Add(15 * time.Second)
	for {
		_ = conn.SetReadDeadline(deadline)
		m, err := v.readMessage(r)
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				closed = "终端心跳超时"
			}
			if errors.Is(err, invalid) {
				closed = "报文格式或校验错误，连接已关闭"
				if !authenticated {
					s.logAccess(AccessEvent{SIM: v.sim, Peer: ip, Stage: "session", Result: "failed", Reason: closed})
				}
			}
			return
		}
		if v.sim == "" {
			v.sim = m.sim
		}
		if v.sim != m.sim {
			closed = "同一连接的终端号码发生变化，连接已关闭"
			if !authenticated {
				s.logAccess(AccessEvent{SIM: v.sim, Peer: ip, Stage: "session", Result: "failed", Reason: closed})
			}
			return
		}
		if !authenticated && m.kind == 0x0100 {
			resp := s.register(m, ip)
			if _, err = v.send(0x8100, resp); err != nil && resp[2] == 0 {
				s.logAccess(AccessEvent{SIM: v.sim, Peer: ip, Stage: "register", Result: "failed", Reason: "注册应答发送失败，请核实后重置注册"})
			}
			if err != nil || resp[2] != 0 {
				return
			}
			continue
		}
		code := byte(0)
		if !authenticated {
			authenticated = s.authenticate(v, m)
			if !authenticated {
				code = 1
			}
		} else if m.kind == 1 {
			if len(m.body) != 5 {
				return
			}
			if m.body[4] != 0 {
				s.reject(v, be.Uint16(m.body), be.Uint16(m.body[2:]))
			}
			continue
		} else {
			code = s.report(v, m)
		}
		answer := be.AppendUint16(nil, m.seq)
		answer = be.AppendUint16(answer, m.kind)
		if _, err = v.send(0x8001, append(answer, code)); err != nil || !authenticated || m.kind == 3 {
			return
		}
		if code == 0 {
			deadline = time.Now().Add(180 * time.Second)
		}
	}
}
func (s *Service) report(v *session, m message) byte {
	var point Position
	updates := map[string]any{}
	switch m.kind {
	case 0x1205:
		return s.acceptCatalog(v, m.body)
	case 2, 3:
		if len(m.body) != 0 {
			return 2
		}
		if m.kind == 3 {
			updates["digest"] = ""
		}
	case 0x0200, 0x0201:
		body := m.body
		if m.kind == 0x0201 {
			if len(body) < 2 {
				return 2
			}
			body = body[2:]
		}
		var err error
		point, err = location(body)
		if err != nil {
			return 2
		}
	default:
		return 3
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[v.sim] != v {
		return 1
	}
	now := time.Now().Unix()
	if m.kind == 0x200 || m.kind == 0x201 {
		point.SIM, point.ReceivedAt = v.sim, now
		if err := s.savePosition(point); err != nil {
			return 1
		}
		return 0
	}
	updates["last_seen"] = now
	if s.db.WithContext(s.ctx).Model(&Terminal{}).Where("sim = ?", v.sim).Updates(updates).Error != nil {
		return 1
	}
	if m.kind == 3 {
		s.logAccess(AccessEvent{SIM: v.sim, Peer: v.ip, Stage: "session", Result: "info", Reason: "终端主动注销，鉴权码已失效"})
		s.endLocked(v)
	}
	return 0
}
