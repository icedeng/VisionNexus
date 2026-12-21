package onvifserver

import (
	"context"
	"encoding/base64"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beevik/etree"
	"github.com/google/uuid"
	cam "github.com/icedeng/VisionNexus/internal/adapter/onvifadapter"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

type extensions struct {
	provider      *StreamProvider
	settings      conf.ServerONVIF
	mu            sync.Mutex
	subscriptions map[string]*subscription
}
type svc struct{ name, namespace, addr string }

func (s service) services(host string) []svc {
	if s.extra == nil {
		return nil
	}
	cfg := s.extra.settings
	root := "http://" + host + "/onvif/"
	var entries []svc
	if cfg.AllowEvents {
		entries = append(entries, svc{"Events", wire.Events, root + "events_service"})
	}
	if cfg.AllowPTZ {
		entries = append(entries, svc{"PTZ", wire.PTZ, root + "ptz_service"})
	}
	if cfg.AllowRecordings {
		entries = append(entries, svc{"Recording", wire.Recording, root + "recording_service"}, svc{"Search", wire.Search, root + "search_service"})
	}
	return entries
}
func (e *extensions) respond(r *http.Request, op, body *etree.Element, host string) (bool, bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if op.Tag == "GetServiceCapabilities" {
		switch op.NamespaceURI() {
		case wire.Events:
			if !e.settings.AllowEvents {
				return true, false
			}
			attributes(body.CreateElement("tev:GetServiceCapabilitiesResponse").CreateElement("tev:Capabilities"), "WSPullPointSupport", "true", "WSSubscriptionPolicySupport", "false", "MaxPullPoints", "32")
			return true, true
		case wire.PTZ:
			if !e.settings.AllowPTZ {
				return true, false
			}
			body.CreateElement("tptz:GetServiceCapabilitiesResponse").CreateElement("tptz:Capabilities")
			return true, true
		case wire.Recording, wire.Search:
			if !e.settings.AllowRecordings {
				return true, false
			}
			prefix := "trc:"
			if op.NamespaceURI() == wire.Search {
				prefix = "tse:"
			}
			body.CreateElement(prefix + "GetServiceCapabilitiesResponse").CreateElement(prefix + "Capabilities")
			return true, true
		}
	}
	switch op.Tag {
	case "ContinuousMove", "Stop", "GotoPreset":
		if !e.settings.AllowPTZ {
			return true, false
		}
		id := wire.DirectText(op.SelectElement("ProfileToken"))
		input, ok := ptzInput(op)
		if id == "" || !ok {
			return true, false
		}
		ch, err := e.provider.ipc.GetChannel(ctx, id)
		if err != nil || ch.ID != id || (!ch.IsGB28181() && !ch.IsOnvif()) {
			return true, false
		}
		if e.provider.ipc.PTZControl(ctx, id, input) != nil {
			return true, false
		}
		body.CreateElement("tptz:" + op.Tag + "Response")
		return true, true
	case "GetRecordings", "GetRecordingInformation", "FindRecordings", "GetRecordingSearchResults", "EndSearch":
		return true, e.settings.AllowRecordings && e.recordings(ctx, op, body)
	case "GetEventProperties", "CreatePullPointSubscription", "PullMessages", "Renew", "Unsubscribe":
		return true, e.settings.AllowEvents && e.events(ctx, r.URL.Query().Get("subscription"), op, body, host)
	}
	return false, false
}
func ptzInput(op *etree.Element) (*ipc.PTZControlInput, bool) {
	input := &ipc.PTZControlInput{Action: "stop", Timeout: 2}
	if op.Tag == "Stop" {
		return input, true
	}
	if op.Tag == "GotoPreset" {
		n, err := strconv.Atoi(wire.DirectText(op.SelectElement("PresetToken")))
		input.Action = "goto_preset"
		input.Preset = n
		return input, err == nil && n >= 1 && n <= 255
	}
	axis := func(path, key string) (float64, bool) {
		el := op.FindElement("Velocity/" + path)
		if el == nil {
			return 0, true
		}
		v, err := strconv.ParseFloat(el.SelectAttrValue(key, "0"), 64)
		return v, err == nil && math.Abs(v) <= 1
	}
	x, a := axis("PanTilt", "x")
	y, b := axis("PanTilt", "y")
	z, c := axis("Zoom", "x")
	if !a || !b || !c || z != 0 && (x != 0 || y != 0) || op.SelectElement("Velocity") == nil {
		return nil, false
	}
	var dirs []string
	if x < 0 {
		dirs = append(dirs, "left")
	} else if x > 0 {
		dirs = append(dirs, "right")
	}
	if y < 0 {
		dirs = append(dirs, "down")
	} else if y > 0 {
		dirs = append(dirs, "up")
	}
	if z < 0 {
		dirs = append(dirs, "zoom_out")
	} else if z > 0 {
		dirs = append(dirs, "zoom_in")
	}
	if len(dirs) > 0 {
		input.Action = strings.Join(dirs, "_")
		input.Speed = uint8(max(1, math.Round(max(math.Abs(x), math.Abs(y), math.Abs(z))*255)))
	}
	return input, true
}
func (e *extensions) cameras(ctx context.Context) (*cam.Adapter, []string, bool) {
	a, ok := e.provider.ipc.GetProtocol(ipc.TypeOnvif).(*cam.Adapter)
	if !ok {
		return nil, nil, false
	}
	devices, err := e.provider.ipc.ListONVIFDevices(ctx)
	if err != nil {
		return nil, nil, false
	}
	var ids []string
	for _, d := range devices {
		if d.IsOnvif() && d.IsOnline {
			ids = append(ids, d.ID)
		}
	}
	return a, ids, true
}
func (e *extensions) recordings(ctx context.Context, op, body *etree.Element) bool {
	if op.Tag == "GetRecordingSearchResults" || op.Tag == "EndSearch" {
		return e.searchResults(op, body)
	}
	a, ids, ok := e.cameras(ctx)
	if !ok {
		return false
	}
	var list []cam.Recording
	for _, id := range ids {
		f, err := a.Features(ctx, id)
		if err != nil || !f.Recording {
			continue
		}
		rows, err := a.Recordings(ctx, id)
		if err != nil {
			return false
		}
		for _, row := range rows {
			row.Token = base64.RawURLEncoding.EncodeToString([]byte(id + "\x00" + row.Token))
			row.Source = id + "/" + row.Source
			list = append(list, row)
		}
	}
	switch op.Tag {
	case "FindRecordings":
		if op.FindElement("Scope/IncludedSources") != nil || op.FindElement("Scope/RecordingInformationFilter") != nil {
			return false
		}
		return e.startSearch(body, list)
	case "GetRecordingInformation":
		for _, row := range list {
			if row.Token == wire.DirectText(op.SelectElement("RecordingToken")) {
				writeRecord(body.CreateElement("tse:GetRecordingInformationResponse").CreateElement("tse:RecordingInformation"), row)
				return true
			}
		}
		return false
	}
	out := body.CreateElement("trc:GetRecordingsResponse")
	for _, row := range list {
		item := out.CreateElement("trc:RecordingItem")
		wire.Field(item, "trc:RecordingToken", row.Token)
		cfg := item.CreateElement("trc:Configuration")
		fields(cfg.CreateElement("tt:Source"), "tt", "SourceId", row.Source, "Name", row.Name, "Location", "", "Description", "", "Address", "")
		fields(cfg, "tt", "Content", row.Name, "MaximumRetentionTime", "PT0S")
		item.CreateElement("trc:Tracks")
	}
	return true
}
func writeRecord(el *etree.Element, row cam.Recording) {
	wire.Field(el, "tt:RecordingToken", row.Token)
	fields(el.CreateElement("tt:Source"), "tt", "SourceId", row.Source, "Name", row.Name, "Location", "", "Description", "", "Address", "")
	if row.Start != "" {
		wire.Field(el, "tt:EarliestRecording", row.Start)
	}
	if row.End != "" {
		wire.Field(el, "tt:LatestRecording", row.End)
	}
	fields(el, "tt", "Content", row.Name, "RecordingStatus", "Unknown")
}

type subscription struct {
	points  []*cam.PullPoint
	records []cam.Recording
	search  bool
	expires time.Time
	next    int
	mu      sync.Mutex
}

func (e *extensions) store(s *subscription) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.subscriptions) >= 32 {
		return ""
	}
	key := uuid.NewString()
	s.expires = time.Now().Add(time.Minute)
	e.subscriptions[key] = s
	var expire func()
	expire = func() {
		e.mu.Lock()
		if e.subscriptions[key] != s {
			e.mu.Unlock()
			return
		}
		if left := time.Until(s.expires); left > 0 {
			time.AfterFunc(left, expire)
			e.mu.Unlock()
			return
		}
		delete(e.subscriptions, key)
		e.mu.Unlock()
		s.close()
	}
	time.AfterFunc(time.Minute, expire)
	return key
}
func (s *subscription) close() {
	for _, p := range s.points {
		p.Close()
	}
}
func (e *extensions) get(key string, search, remove, renew bool) *subscription {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.subscriptions[key]
	if s == nil || s.search != search || time.Now().After(s.expires) {
		return nil
	}
	if remove {
		delete(e.subscriptions, key)
	} else if renew {
		s.expires = time.Now().Add(time.Minute)
	}
	return s
}
func (e *extensions) startSearch(body *etree.Element, rows []cam.Recording) bool {
	key := e.store(&subscription{search: true, records: rows})
	if key == "" {
		return false
	}
	wire.Field(body.CreateElement("tse:FindRecordingsResponse"), "tse:SearchToken", key)
	return true
}
func (e *extensions) searchResults(op, body *etree.Element) bool {
	end := op.Tag == "EndSearch"
	s := e.get(wire.DirectText(op.SelectElement("SearchToken")), true, end, false)
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := body.CreateElement("tse:" + op.Tag + "Response")
	if end {
		wire.Field(out, "tse:Endpoint", time.Now().UTC().Format(time.RFC3339))
		return true
	}
	limit, _ := strconv.Atoi(wire.Text(op, "MaxResults"))
	if limit <= 0 {
		limit = 100
	}
	n := min(limit, len(s.records))
	state := "Searching"
	if n == len(s.records) {
		state = "Completed"
	}
	l := out.CreateElement("tse:ResultList")
	wire.Field(l, "tt:SearchState", state)
	for _, r := range s.records[:n] {
		writeRecord(l.CreateElement("tt:RecordingInformation"), r)
	}
	s.records = s.records[n:]
	return true
}
func (e *extensions) events(ctx context.Context, key string, op, body *etree.Element, host string) bool {
	prefix := "tev"
	if op.Tag == "Renew" || op.Tag == "Unsubscribe" {
		prefix = "wsnt"
	}
	out := body.CreateElement(prefix + ":" + op.Tag + "Response")
	if op.Tag == "GetEventProperties" {
		fields(out, "tev", "TopicNamespaceLocation", "http://www.onvif.org/onvif/ver10/topics/topicns.xml")
		wire.Field(out, "wsnt:FixedTopicSet", "false")
		out.CreateElement("wsnt:TopicSet")
		wire.Field(out, "wsnt:TopicExpressionDialect", "http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet")
		return true
	}
	a, ok := e.provider.ipc.GetProtocol(ipc.TypeOnvif).(*cam.Adapter)
	if !ok {
		return false
	}
	var s *subscription
	if op.Tag == "CreatePullPointSubscription" {
		if op.SelectElement("Filter") != nil {
			return false
		}
		_, ids, ok := e.cameras(ctx)
		if !ok {
			return false
		}
		s = &subscription{}
		for _, id := range ids {
			f, err := a.Features(ctx, id)
			if err != nil || !f.Events {
				continue
			}
			p, err := a.Subscribe(ctx, id)
			if err != nil {
				s.close()
				return false
			}
			s.points = append(s.points, p)
		}
		if len(s.points) == 0 {
			return false
		}
		key = e.store(s)
		if key == "" {
			s.close()
			return false
		}
		wire.Field(out.CreateElement("tev:SubscriptionReference"), "wsa:Address", "http://"+host+"/onvif/events_service?subscription="+key)
	} else {
		s = e.get(key, false, op.Tag == "Unsubscribe", op.Tag == "Renew")
		if s == nil {
			return false
		}
		if op.Tag == "Unsubscribe" {
			s.close()
			return true
		}
	}
	e.mu.Lock()
	expiry := s.expires
	e.mu.Unlock()
	stamp := time.Now().UTC().Format(time.RFC3339)
	end := expiry.UTC().Format(time.RFC3339)
	if op.Tag == "Renew" {
		fields(out, "wsnt", "TerminationTime", end, "CurrentTime", stamp)
		return true
	}
	if op.Tag == "CreatePullPointSubscription" {
		prefix = "wsnt"
	}
	fields(out, prefix, "CurrentTime", stamp, "TerminationTime", end)
	if op.Tag != "PullMessages" {
		return true
	}
	limit, _ := strconv.Atoi(wire.Text(op, "MessageLimit"))
	if limit < 1 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	point := s.points[s.next]
	s.next = (s.next + 1) % len(s.points)
	events, err := a.Pull(ctx, point, limit)
	if err != nil {
		return false
	}
	for _, ev := range events {
		n := out.CreateElement("wsnt:NotificationMessage")
		topic := wire.Field(n, "wsnt:Topic", ev.Topic)
		topic.CreateAttr("Dialect", "http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet")
		m := attributes(n.CreateElement("wsnt:Message").CreateElement("tt:Message"), "UtcTime", ev.UTC, "PropertyOperation", ev.Operation)
		ev.Source["VisionNexusDevice"] = ev.Device
		for _, part := range []string{"Source", "Data"} {
			items := ev.Source
			if part == "Data" {
				items = ev.Data
			}
			section := m.CreateElement("tt:" + part)
			for k, v := range items {
				attributes(section.CreateElement("tt:SimpleItem"), "Name", k, "Value", v)
			}
		}
	}
	return true
}
