package onvifadapter

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beevik/etree"
	"github.com/google/uuid"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

type Event struct {
	Device    string            `json:"device"`
	UTC       string            `json:"utc"`
	Topic     string            `json:"topic"`
	Operation string            `json:"operation"`
	Source    map[string]string `json:"source"`
	Data      map[string]string `json:"data"`
}

// 每个订阅独立维护设备分配的地址和引用参数，拉取期间不持有设备锁。
type PullPoint struct {
	mu           sync.Mutex
	camera       *soapCamera
	id, endpoint string
	refs         []*etree.Element
	renewAt      time.Time
	closed       bool
}

func (a *Adapter) Subscribe(ctx context.Context, id string) (*PullPoint, error) {
	c, f, err := a.session(ctx, id)
	if err != nil {
		return nil, err
	}
	if !f.Events {
		return nil, ErrUnsupported
	}
	return c.subscribe(ctx, id)
}
func (c *soapCamera) subscribe(ctx context.Context, id string) (*PullPoint, error) {
	p := &PullPoint{camera: c, id: id, endpoint: c.endpoints["tev"]}
	res, err := p.send(ctx, "CreatePullPointSubscription", func(op *etree.Element) { wire.Field(op, "tev:InitialTerminationTime", "PT60S") })
	if err != nil {
		return nil, err
	}
	ref := res.SelectElement("SubscriptionReference")
	raw := strings.TrimSpace(wire.Text(ref, "Address"))
	dst, err := url.Parse(raw)
	if err != nil || raw == "" {
		return nil, errors.New("设备未返回有效订阅地址")
	}
	root, _ := url.Parse(p.endpoint)
	dst = root.ResolveReference(dst)
	dst.Scheme, dst.Host, dst.User = root.Scheme, root.Host, nil
	p.endpoint = dst.String()
	if params := ref.SelectElement("ReferenceParameters"); params != nil {
		for _, child := range params.ChildElements() {
			copy := child.Copy()
			for el := child.Parent(); el != nil; el = el.Parent() {
				for _, at := range el.Attr {
					if (at.Space == "xmlns" || at.FullKey() == "xmlns") && copy.SelectAttr(at.FullKey()) == nil {
						copy.CreateAttr(at.FullKey(), at.Value)
					}
				}
			}
			copy.CreateAttr("wsa:IsReferenceParameter", "true")
			p.refs = append(p.refs, copy)
		}
	}
	p.expiry(res)
	return p, nil
}
func (p *PullPoint) expiry(r *etree.Element) {
	ttl := time.Minute
	now, err := time.Parse(time.RFC3339, wire.Text(r, "CurrentTime"))
	end, e := time.Parse(time.RFC3339, wire.Text(r, "TerminationTime"))
	if err == nil && e == nil && end.After(now) {
		ttl = end.Sub(now)
	}
	p.renewAt = time.Now().Add(ttl * 2 / 3)
}
func (p *PullPoint) send(ctx context.Context, method string, fill func(*etree.Element)) (*etree.Element, error) {
	prefix, action := "tev:", wire.Events+"/EventPortType/CreatePullPointSubscriptionRequest"
	switch method {
	case "PullMessages":
		action = wire.Events + "/PullPointSubscription/PullMessagesRequest"
	case "Renew", "Unsubscribe":
		prefix = "wsnt:"
		action = "http://docs.oasis-open.org/wsn/bw-2/SubscriptionManager/" + method + "Request"
	}
	return p.camera.request(ctx, p.endpoint, prefix+method, method, fill, func(h *etree.Element) {
		wire.Field(h, "wsa:Action", action)
		wire.Field(h, "wsa:To", p.endpoint)
		wire.Field(h, "wsa:MessageID", "urn:uuid:"+uuid.NewString())
		for _, ref := range p.refs {
			h.AddChild(ref.Copy())
		}
	})
}
func (p *PullPoint) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = p.send(ctx, "Unsubscribe", nil)
	}
}
func (p *PullPoint) Pull(ctx context.Context, limit int) ([]Event, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errors.New("订阅已关闭")
	}
	if time.Now().After(p.renewAt) {
		r, err := p.send(ctx, "Renew", func(op *etree.Element) { wire.Field(op, "wsnt:TerminationTime", "PT60S") })
		if err != nil {
			return nil, err
		}
		p.expiry(r)
	}
	limit = min(64, max(1, limit))
	res, err := p.send(ctx, "PullMessages", func(op *etree.Element) {
		wire.Field(op, "tev:Timeout", "PT1S")
		wire.Field(op, "tev:MessageLimit", strconv.Itoa(limit))
	})
	if err != nil {
		return nil, err
	}
	var events []Event
	for _, n := range res.SelectElements("NotificationMessage") {
		msg := n.FindElement("Message/Message")
		if msg == nil {
			continue
		}
		items := func(path string) map[string]string {
			m := map[string]string{}
			for _, el := range msg.FindElements(path + "/SimpleItem") {
				m[el.SelectAttrValue("Name", "")] = el.SelectAttrValue("Value", "")
			}
			return m
		}
		events = append(events, Event{Device: p.id, Topic: wire.Text(n, "Topic"), Operation: msg.SelectAttrValue("PropertyOperation", ""), UTC: msg.SelectAttrValue("UtcTime", ""), Source: items("Source"), Data: items("Data")})
		if len(events) >= limit {
			break
		}
	}
	return events, nil
}
func (a *Adapter) Pull(ctx context.Context, p *PullPoint, limit int) ([]Event, error) {
	c, _, err := a.session(ctx, p.id)
	if err != nil || c != p.camera {
		return nil, errors.New("设备连接已变更，请重新订阅")
	}
	return p.Pull(ctx, limit)
}
