// Package sdp 只负责国标业务使用的会话描述。版本能力和安全校验由上层决定。
package sdp

import (
	"fmt"
	"iter"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Origin struct {
	Username, NetworkType, AddressType, Address string
	SessionID, SessionVersion                   int64
}
type ConnectionData struct {
	NetworkType, AddressType string
	IP                       net.IP
}
type Timing struct{ Start, End time.Time }
type Attribute struct{ Key, Value string }
type Attributes []Attribute
type MediaDescription struct {
	Type              string
	Port, PortsNumber int
	Protocol          string
	Formats           []string
}
type Media struct {
	Description MediaDescription
	Connection  ConnectionData
	Attributes  Attributes
}
type Message struct {
	Origin          Origin
	Name, URI, SSRC string
	Connection      ConnectionData
	Timing          []Timing
	Attributes      Attributes
	Medias          []Media
}

// ValuesSeq 依报文顺序返回同名属性，调用方可在发现冲突时提前结束。
func (attrs Attributes) ValuesSeq(name string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, attr := range attrs {
			if attr.Key == name && !yield(attr.Value) {
				return
			}
		}
	}
}

func (attrs Attributes) Values(name string) []string {
	return slices.Collect(attrs.ValuesSeq(name))
}

func (m *Media) AddAttribute(key string, parts ...string) {
	m.Attributes = append(m.Attributes, Attribute{Key: key, Value: strings.Join(parts, " ")})
}

// 国标录像使用 Unix 秒。直播起止时间均为 0。
func seconds(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}
func (m *Message) Encode() []byte {
	var b strings.Builder
	line := func(key byte, text string) {
		b.WriteByte(key)
		b.WriteByte('=')
		b.WriteString(text)
		b.WriteString("\r\n")
	}
	// 保留设备使用的 c= 大写 IPv6 格式，o= 沿用调用方原文。
	address := func(c ConnectionData) {
		if c.IP != nil {
			line('c', c.NetworkType+" "+c.AddressType+" "+strings.ToUpper(c.IP.String()))
		}
	}
	attributes := func(attrs Attributes) {
		for _, a := range attrs {
			text := a.Key
			if a.Value != "" {
				text += ":" + a.Value
			}
			line('a', text)
		}
	}
	line('v', "0")
	o := m.Origin
	line('o', fmt.Sprintf("%s %d %d %s %s %s", o.Username, o.SessionID, o.SessionVersion, o.NetworkType, o.AddressType, o.Address))
	line('s', m.Name)
	if m.URI != "" {
		line('u', m.URI)
	}
	address(m.Connection)
	for _, period := range m.Timing {
		line('t', fmt.Sprintf("%d %d", seconds(period.Start), seconds(period.End)))
	}
	attributes(m.Attributes)
	for _, media := range m.Medias {
		d := media.Description
		port := strconv.Itoa(d.Port)
		if d.PortsNumber > 0 {
			port += "/" + strconv.Itoa(d.PortsNumber)
		}
		text := d.Type + " " + port + " " + d.Protocol
		if len(d.Formats) > 0 {
			text += " " + strings.Join(d.Formats, " ")
		}
		line('m', text)
		address(media.Connection)
		attributes(media.Attributes)
	}
	// SSRC 的合法性由各业务入口校验，空值也保留原始行。
	line('y', m.SSRC)
	return []byte(b.String())
}
