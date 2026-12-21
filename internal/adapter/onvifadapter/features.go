package onvifadapter

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/beevik/etree"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

type Profile struct {
	Token  string `json:"token"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Codec  string `json:"codec"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Role   string `json:"role"`
}

func readProfile(item *etree.Element) Profile {
	w, _ := strconv.Atoi(wire.Text(item, "VideoEncoderConfiguration/Resolution/Width"))
	h, _ := strconv.Atoi(wire.Text(item, "VideoEncoderConfiguration/Resolution/Height"))
	return Profile{Token: item.SelectAttrValue("token", ""), Name: wire.DirectText(item.SelectElement("Name")), Source: wire.Text(item, "VideoSourceConfiguration/SourceToken"), Codec: wire.Text(item, "VideoEncoderConfiguration/Encoding"), Width: w, Height: h}
}

// 仅比较同一视频源的码流，不把 NVR 的不同摄像机归为主子流。
func classifyProfiles(rows []Profile) {
	maxPixels := map[string]int{}
	counts := map[string]int{}
	for _, p := range rows {
		if p.Source != "" {
			maxPixels[p.Source] = max(maxPixels[p.Source], p.Width*p.Height)
			counts[p.Source]++
		}
	}
	for i, p := range rows {
		name := strings.ToLower(p.Name)
		switch {
		case strings.Contains(name, "主码流") || strings.Contains(name, "main"):
			rows[i].Role = "main"
		case strings.Contains(name, "子码流") || strings.Contains(name, "sub"):
			rows[i].Role = "sub"
		case counts[p.Source] > 1 && p.Width*p.Height > 0:
			if p.Width*p.Height == maxPixels[p.Source] {
				rows[i].Role = "main"
			} else {
				rows[i].Role = "sub"
			}
		}
	}
}

type Features struct {
	Profiles  []Profile `json:"profiles"`
	Events    bool      `json:"events"`
	Recording bool      `json:"recording"`
	Replay    bool      `json:"replay"`
	PTZ       bool      `json:"ptz"`
}

var ErrUnsupported = errors.New("设备未提供所需的 ONVIF 服务")

// 只在锁内获取当前连接快照，录像查询与 PullMessages 不占用心跳锁。
func (a *Adapter) session(ctx context.Context, id string) (*soapCamera, Features, error) {
	defer a.lockDevice(id)()
	_, runtime, err := a.loadDeviceLocked(ctx, id)
	if err != nil {
		return nil, Features{}, err
	}
	c, ok := runtime.Device.(*soapCamera)
	if !ok || c == nil {
		return nil, Features{}, errors.New("ONVIF 设备连接尚未就绪")
	}
	ep := c.endpoints
	return c, Features{Profiles: runtime.profiles, Events: ep["tev"] != "", Recording: ep["trc"] != "" || ep["tse"] != "", Replay: ep["trp"] != "", PTZ: ep["tptz"] != ""}, nil
}
func (a *Adapter) Features(ctx context.Context, id string) (Features, error) {
	_, f, err := a.session(ctx, id)
	return f, err
}
func (c *soapCamera) mediaURL(raw string) (string, error) {
	host, _, err := net.SplitHostPort(c.config.address)
	u, e := url.Parse(raw)
	if err != nil || e != nil || u.Hostname() == "" || (u.Scheme != "rtsp" && u.Scheme != "rtsps") {
		return "", errors.New("设备返回无效的 RTSP 地址")
	}
	port := u.Port()
	if port == "" {
		port = "554"
	}
	u.Host = net.JoinHostPort(host, port)
	u.User = url.UserPassword(c.config.username, c.config.password)
	return u.String(), nil
}

type Recording struct {
	Token  string `json:"token"`
	Source string `json:"source"`
	Name   string `json:"name"`
	Start  string `json:"start"`
	End    string `json:"end"`
}

func (c *soapCamera) recordings(ctx context.Context) ([]Recording, error) {
	var rows []Recording
	if c.endpoints["trc"] != "" {
		op, err := c.call(ctx, "trc:GetRecordings", nil)
		if err != nil {
			return nil, err
		}
		for _, r := range op.SelectElements("RecordingItem") {
			tok := wire.Text(r, "RecordingToken")
			if tok == "" {
				continue
			}
			rows = append(rows, Recording{Token: tok, Source: wire.Text(r, "Configuration/Source/SourceId"), Name: wire.Text(r, "Configuration/Source/Name")})
		}
		if c.endpoints["tse"] != "" {
			for i, row := range rows {
				res, err := c.call(ctx, "tse:GetRecordingInformation", func(op *etree.Element) { wire.Field(op, "tse:RecordingToken", row.Token) })
				if err != nil {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					continue
				}
				rows[i].Start = wire.Text(res, "RecordingInformation/EarliestRecording")
				rows[i].End = wire.Text(res, "RecordingInformation/LatestRecording")
			}
		}
		return rows, nil
	}
	if c.endpoints["tse"] == "" {
		return nil, ErrUnsupported
	}
	find, err := c.call(ctx, "tse:FindRecordings", func(op *etree.Element) { op.CreateElement("tse:Scope"); wire.Field(op, "tse:KeepAliveTime", "PT30S") })
	if err != nil {
		return nil, err
	}
	key := wire.Text(find, "SearchToken")
	if key == "" {
		return nil, errors.New("设备没有返回录像检索标识")
	}
	token := func(op *etree.Element) { wire.Field(op, "tse:SearchToken", key) }
	defer func() {
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_, _ = c.call(end, "tse:EndSearch", token)
	}()
	for page := 0; page < 100; page++ {
		op, err := c.call(ctx, "tse:GetRecordingSearchResults", func(op *etree.Element) {
			token(op)
			wire.Field(op, "tse:MaxResults", "100")
			wire.Field(op, "tse:WaitTime", "PT1S")
		})
		if err != nil {
			return nil, err
		}
		list := op.SelectElement("ResultList")
		if list == nil {
			return nil, errors.New("无效的录像搜索结果")
		}
		for _, r := range list.SelectElements("RecordingInformation") {
			rows = append(rows, Recording{wire.Text(r, "RecordingToken"), wire.Text(r, "Source/SourceId"), wire.Text(r, "Source/Name"), wire.Text(r, "EarliestRecording"), wire.Text(r, "LatestRecording")})
		}
		if wire.Text(list, "SearchState") == "Completed" {
			return rows, nil
		}
	}
	return nil, errors.New("录像检索超出限制")
}
func (a *Adapter) Recordings(ctx context.Context, id string) ([]Recording, error) {
	c, _, err := a.session(ctx, id)
	if err != nil {
		return nil, err
	}
	return c.recordings(ctx)
}
func (c *soapCamera) replayURL(ctx context.Context, token string) (string, error) {
	if c.endpoints["trp"] == "" {
		return "", ErrUnsupported
	}
	rows, err := c.recordings(ctx)
	if err != nil {
		return "", err
	}
	for _, row := range rows {
		if row.Token == token && token != "" {
			res, err := c.call(ctx, "trp:GetReplayUri", func(op *etree.Element) {
				s := op.CreateElement("trp:StreamSetup")
				wire.Field(s, "tt:Stream", "RTP-Unicast")
				wire.Field(s.CreateElement("tt:Transport"), "tt:Protocol", "RTSP")
				wire.Field(op, "trp:RecordingToken", token)
			})
			if err != nil {
				return "", err
			}
			return c.mediaURL(wire.Text(res, "Uri"))
		}
	}
	return "", errors.New("录像标识不属于该设备")
}

// CachedProfiles 只返回已完成目录同步的不可变快照，不为第三方目录请求额外访问设备。
func (a *Adapter) CachedProfiles(id string) ([]Profile, bool) {
	defer a.lockDevice(id)()
	d, ok := a.devices.Load(id)
	if !ok || d.Device == nil {
		return nil, false
	}
	c, ok := d.Device.(*soapCamera)
	return d.profiles, ok && c.endpoints["tptz"] != ""
}
