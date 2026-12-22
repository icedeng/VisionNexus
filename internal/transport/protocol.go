// Package transport 处理车载终端的 JT/T 808 信令与 JT/T 1078 实时音视频、录像回放与对讲。
package transport

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

var be = binary.BigEndian
var invalid = errors.New("部标报文格式错误")

type message struct {
	kind, seq uint16
	sim       string
	body      []byte
}

func bcd(data []byte) (string, error) {
	for _, b := range data {
		if b>>4 > 9 || b&15 > 9 {
			return "", invalid
		}
	}
	return hex.EncodeToString(data), nil
}

// 普通消息只接受单包。录像目录分包由已鉴权会话按序号重组。
func readMessage(r *bufio.Reader) (message, error) {
	return (*session)(nil).readMessage(r)
}

func (v *session) readMessage(r *bufio.Reader) (message, error) {
next:
	var data []byte
	started := false
	for {
		b, err := r.ReadByte()
		if err != nil {
			return message{}, err
		}
		if b == 0x7e {
			if len(data) > 0 {
				break
			}
			started = true
			continue
		}
		if !started {
			continue
		}
		if b == 0x7d {
			v, e := r.ReadByte()
			if e != nil || v < 1 || v > 2 {
				return message{}, invalid
			}
			b = 0x7c + v
		}
		if len(data) >= 1045 {
			return message{}, invalid
		}
		data = append(data, b)
	}
	if len(data) < 13 {
		return message{}, invalid
	}
	var sum byte
	for _, x := range data {
		sum ^= x
	}
	if sum != 0 {
		return message{}, invalid
	}
	attr := be.Uint16(data[2:])
	if attr&0x9c00 != 0 {
		return message{}, invalid
	}
	offset, header := 4, 12
	if attr&0x4000 != 0 {
		if data[4] != 1 {
			return message{}, invalid
		}
		offset, header = 5, 17
	}
	extra := 0
	if attr&0x2000 != 0 {
		extra = 4
	}
	if len(data) != header+extra+int(attr&1023)+1 {
		return message{}, invalid
	}
	sim, err := bcd(data[offset : header-2])
	if err != nil {
		return message{}, err
	}
	m := message{be.Uint16(data), be.Uint16(data[header-2:]), sim, data[header+extra : len(data)-1]}
	if extra > 0 {
		if v == nil || v.sim != sim || m.kind != 0x1205 {
			return message{}, invalid
		}
		complete, err := v.mergeCatalog(&m, be.Uint16(data[header:]), be.Uint16(data[header+2:]))
		if err != nil {
			return message{}, err
		}
		if !complete {
			goto next
		}
	}
	return m, nil
}

func (m message) encode() []byte {
	p := be.AppendUint16(nil, m.kind)
	attr := uint16(len(m.body))
	if len(m.sim) == 20 {
		attr |= 0x4000
	}
	p = be.AppendUint16(p, attr)
	if len(m.sim) == 20 {
		p = append(p, 1)
	}
	sim, _ := hex.DecodeString(m.sim)
	p = append(p, sim...)
	p = be.AppendUint16(p, m.seq)
	p = append(p, m.body...)
	var sum byte
	for _, b := range p {
		sum ^= b
	}
	out := []byte{0x7e}
	for _, b := range append(p, sum) {
		if b == 0x7d || b == 0x7e {
			out = append(out, 0x7d, b-0x7c)
		} else {
			out = append(out, b)
		}
	}
	return append(out, 0x7e)
}

func (m message) registration() (serial, plate string, err error) {
	// 2013 和 2019 的厂商、型号与终端 ID 长度不同。
	start, end := 29, 36
	if len(m.sim) == 20 {
		start, end = 45, 75
	}
	if len(m.body) <= end {
		return "", "", invalid
	}
	serial = string(bytes.Trim(m.body[start:end], "\x00 "))
	plateBytes := bytes.Trim(m.body[end+1:], "\x00 ")
	if len(plateBytes) > 64 || bytes.IndexByte(plateBytes, 0) >= 0 {
		return "", "", invalid
	}
	plate, err = simplifiedchinese.GBK.NewDecoder().String(string(plateBytes))
	return
}
func (m message) credential() []byte {
	if len(m.sim) == 12 {
		return m.body
	}
	if len(m.body) < 36 || len(m.body) != 36+int(m.body[0]) {
		return nil
	}
	return m.body[1 : 1+int(m.body[0])]
}
func location(body []byte) (Position, error) {
	if len(body) < 28 {
		return Position{}, invalid
	}
	status := be.Uint32(body[4:])
	lat, lon := float64(be.Uint32(body[8:]))/1e6, float64(be.Uint32(body[12:]))/1e6
	if lat > 90 || lon > 180 || be.Uint16(body[20:]) > 359 {
		return Position{}, invalid
	}
	if status&4 != 0 {
		lat = -lat
	}
	if status&8 != 0 {
		lon = -lon
	}
	clock, err := bcd(body[22:28])
	if err != nil {
		return Position{}, err
	}
	stamp, err := time.ParseInLocation("20060102150405", "20"+clock, time.FixedZone("CST", 8*3600))
	if err != nil {
		return Position{}, invalid
	}
	for extra := body[28:]; len(extra) > 0; {
		if len(extra) < 2 || len(extra) < int(extra[1])+2 {
			return Position{}, invalid
		}
		extra = extra[2+int(extra[1]):]
	}
	return Position{
		PositionAt: stamp.Unix(), Positioned: status&2 != 0, ACC: status&1 != 0,
		Latitude: lat, Longitude: lon, Speed: float64(be.Uint16(body[18:])) / 10,
		Heading: int(be.Uint16(body[20:])), Alarm: fmt.Sprintf("%08X", be.Uint32(body)),
	}, nil
}

func normalize(id string) string {
	id = strings.TrimSpace(id)
	if len(id) == 11 {
		id = "0" + id
	}
	return id
}
