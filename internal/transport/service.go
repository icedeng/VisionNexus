package transport

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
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
	SIM        string  `gorm:"column:sim;primaryKey;size:20" json:"sim"`
	Name       string  `gorm:"size:96" json:"name"`
	Serial     string  `gorm:"size:30" json:"serial"`
	Channels   int     `json:"channels"`
	Plate      string  `gorm:"size:96" json:"plate"`
	Digest     string  `gorm:"size:64" json:"-"`
	Peer       string  `gorm:"size:64" json:"peer"`
	LastSeen   int64   `json:"last_seen"`
	PositionAt int64   `json:"position_at"`
	Positioned bool    `json:"positioned"`
	Latitude   float64 `json:"latitude"`
	Longitude  float64 `json:"longitude"`
	Speed      float64 `json:"speed"`
	Heading    int     `json:"heading"`
	ACC        bool    `gorm:"column:acc" json:"acc"`
	Alarm      string  `gorm:"size:8" json:"alarm"`
	Online     bool    `gorm:"-" json:"online"`
	Registered bool    `gorm:"-" json:"registered"`
}

func (Terminal) TableName() string { return "jt_terminals" }

type Service struct {
	db        *gorm.DB
	cfg       conf.Transport
	Warning   string
	mu        sync.Mutex
	sessions  map[string]*session
	previews  map[string]*preview
	listeners []net.Listener
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
}

type session struct {
	sim, ip string
	conn    net.Conn
	mu      sync.Mutex
	seq     uint16
}

func New(db *gorm.DB, cfg conf.Transport) (*Service, error) {
	if db == nil {
		return nil, errors.New("部标设备数据库不可用")
	}
	if err := db.AutoMigrate(&Terminal{}); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{db: db, cfg: cfg, ctx: ctx, cancel: cancel, sessions: make(map[string]*session), previews: make(map[string]*preview)}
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
	rows := []Terminal{}
	err := s.db.WithContext(ctx).Order("sim").Find(&rows).Error
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range rows {
		rows[i].Online = s.sessions[rows[i].SIM] != nil
		rows[i].Registered = rows[i].Digest != ""
	}
	return rows, err
}

var number = regexp.MustCompile(`^([0-9]{12}|[0-9]{20})$`)
var serialNumber = regexp.MustCompile(`^[A-Za-z0-9_-]{1,30}$`)
var ErrDB = errors.New("部标档案操作失败")

func (s *Service) Save(ctx context.Context, id, name, serial string, channels int, create bool) error {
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
		res := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&Terminal{SIM: id, Name: name, Serial: serial, Channels: channels})
		if res.Error != nil {
			return ErrDB
		}
		if res.RowsAffected == 0 {
			return errors.New("该号码已建档")
		}
		return nil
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
	if db.Model(&row).Updates(changes).Error != nil {
		return ErrDB
	}
	return nil
}
func (s *Service) Remove(ctx context.Context, id string, reset bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[id] != nil {
		return errors.New("请先让终端离线")
	}
	db := s.db.WithContext(ctx).Where("sim = ?", id)
	if reset {
		db = db.Model(&Terminal{}).Update("digest", "")
	} else {
		db = db.Delete(&Terminal{})
	}
	if db.Error != nil || db.RowsAffected != 1 {
		return ErrDB
	}
	return nil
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
func (s *Service) register(m message) []byte {
	reply := be.AppendUint16(nil, m.seq)
	serial, plate, err := m.registration()
	if err != nil {
		return append(reply, 4)
	}
	var key [16]byte
	_, _ = rand.Read(key[:])
	auth := []byte(hex.EncodeToString(key[:]))
	s.mu.Lock()
	defer s.mu.Unlock()
	var row Terminal
	db := s.db.WithContext(s.ctx)
	if db.Where("sim = ? AND serial = ?", m.sim, serial).Take(&row).Error != nil || row.Serial != serial {
		return append(reply, 4)
	}
	if row.Digest != "" || s.sessions[m.sim] != nil {
		return append(reply, 3)
	}
	res := db.Model(&row).Where("digest = ?", "").Updates(map[string]any{"digest": digest(auth), "plate": plate, "last_seen": 0, "peer": ""})
	if res.Error != nil || res.RowsAffected != 1 {
		return append(reply, 4)
	}
	return append(append(reply, 0), auth...)
}
func (s *Service) authenticate(v *session, m message) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	var row Terminal
	db := s.db.WithContext(s.ctx)
	if db.Where("sim = ?", m.sim).Take(&row).Error != nil || row.Digest == "" || subtle.ConstantTimeCompare([]byte(row.Digest), []byte(digest(m.credential()))) != 1 {
		return false
	}
	if db.Model(&row).Updates(map[string]any{"peer": v.ip, "last_seen": time.Now().Unix()}).Error != nil {
		return false
	}
	if old := s.sessions[m.sim]; old != nil && old != v {
		s.endLocked(old)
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
	defer func() { s.mu.Lock(); s.endLocked(v); s.mu.Unlock() }()
	authenticated := false
	deadline := time.Now().Add(15 * time.Second)
	for {
		_ = conn.SetReadDeadline(deadline)
		m, err := readMessage(r)
		if err != nil {
			return
		}
		if v.sim == "" {
			v.sim = m.sim
		}
		if v.sim != m.sim {
			return
		}
		if !authenticated && m.kind == 0x0100 {
			resp := s.register(m)
			if _, err = v.send(0x8100, resp); err != nil || resp[2] != 0 {
				return
			}
			continue
		}
		code := byte(0)
		if !authenticated {
			authenticated = m.kind == 0x0102 && s.authenticate(v, m)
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
	updates := map[string]any{}
	switch m.kind {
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
		updates, err = location(body)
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
	updates["last_seen"] = time.Now().Unix()
	if s.db.WithContext(s.ctx).Model(&Terminal{}).Where("sim = ?", v.sim).Updates(updates).Error != nil {
		return 1
	}
	if m.kind == 3 {
		s.endLocked(v)
	}
	return 0
}
