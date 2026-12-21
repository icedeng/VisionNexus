package onvifadapter

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/beevik/etree"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

type soapCamera struct {
	config    deviceConfig
	http      *http.Client
	endpoints map[string]string
}

func openCamera(ctx context.Context, cfg deviceConfig, client *http.Client) (camera, error) {
	if client == nil {
		client = http.DefaultClient
	}
	c := &soapCamera{config: cfg, http: client, endpoints: map[string]string{"tds": "http://" + cfg.address + "/onvif/device_service"}}
	res, err := c.call(ctx, "tds:GetCapabilities", func(op *etree.Element) { wire.Field(op, "tds:Category", "All") })
	if err != nil {
		return nil, fmt.Errorf("camera is not available at %s or it does not support ONVIF services: %w", cfg.address, err)
	}
	caps := res.SelectElement("Capabilities")
	if caps == nil {
		return nil, fmt.Errorf("missing camera capabilities")
	}
	services := caps.ChildElements()
	if ext := caps.SelectElement("Extension"); ext != nil {
		services = append(services, ext.ChildElements()...)
	}
	servicesByName := [...]struct{ name, prefix string }{
		{"events", "tev"}, {"recording", "trc"}, {"search", "tse"}, {"replay", "trp"}, {"media", "trt"}, {"ptz", "tptz"}, {"imaging", "timg"},
	}
	for _, service := range services {
		addr, err := url.Parse(strings.TrimSpace(wire.Text(service, "XAddr")))
		if err != nil || addr.Scheme != "http" && addr.Scheme != "https" {
			continue
		}
		// 摄像机可能宣告 NAT 内网地址，始终保留管理员配置的连接目标。
		addr.Host, addr.User = cfg.address, nil
		// 优先采用标准服务名。只有设备未提供标准项时才使用别名，按报文顺序选择。
		name := strings.ToLower(service.Tag)
		if name == "device" {
			c.endpoints["tds"] = addr.String()
			continue
		}
		for _, target := range servicesByName {
			if name == target.name || (c.endpoints[target.prefix] == "" && strings.Contains(name, target.name)) {
				c.endpoints[target.prefix] = addr.String()
			}
		}
	}
	return c, nil
}

func (c *soapCamera) call(ctx context.Context, action string, fill func(*etree.Element)) (*etree.Element, error) {
	service, method, _ := strings.Cut(action, ":")
	endpoint := c.endpoints[service]
	if endpoint == "" {
		return nil, fmt.Errorf("target endpoint service not found")
	}
	return c.request(ctx, endpoint, action, method, fill, nil)
}
func (c *soapCamera) request(ctx context.Context, endpoint, action, method string, fill func(*etree.Element), headers func(*etree.Element)) (*etree.Element, error) {
	env := wire.New()
	if headers != nil {
		headers(env.Header)
	}
	env.Sign(c.config.username, c.config.password)
	op := env.Body.CreateElement(action)
	if fill != nil {
		fill(op)
	}
	raw, err := env.Doc.WriteToBytes()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", wire.ContentType)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		if fault, e := wire.Parse(data); e == nil && fault.Operation() != nil && fault.Operation().Tag == "Fault" {
			return nil, fmt.Errorf("ONVIF %s: HTTP %d (%.100s)", method, resp.StatusCode, wire.Text(fault.Operation(), "Code/Subcode/Value"))
		}
		return nil, fmt.Errorf("ONVIF %s: HTTP %d", method, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	reply, err := wire.Parse(data)
	if err != nil {
		return nil, err
	}
	result := reply.Operation()
	if result == nil || result.Tag != method+"Response" {
		return nil, fmt.Errorf("ONVIF %s: invalid response or SOAP fault", method)
	}
	return result, nil
}

func (c *soapCamera) information(ctx context.Context) (cameraInfo, error) {
	response, err := c.call(ctx, "tds:GetDeviceInformation", nil)
	if err != nil {
		return cameraInfo{}, err
	}
	return cameraInfo{
		Model:           wire.DirectText(response.SelectElement("Model")),
		Manufacturer:    wire.DirectText(response.SelectElement("Manufacturer")),
		FirmwareVersion: wire.DirectText(response.SelectElement("FirmwareVersion")),
	}, nil
}
func (c *soapCamera) profiles(ctx context.Context) ([]profile, error) {
	response, err := c.call(ctx, "trt:GetProfiles", nil)
	if err != nil {
		return nil, err
	}
	var result []profile
	for _, item := range response.SelectElements("Profiles") {
		result = append(result, readProfile(item))
	}
	c.enrichMedia2(ctx, result)
	classifyProfiles(result)
	return result, nil
}
func (c *soapCamera) stream(ctx context.Context, id string) (string, error) {
	response, err := c.call(ctx, "trt:GetStreamUri", func(op *etree.Element) {
		setup := op.CreateElement("trt:StreamSetup")
		wire.Field(setup, "tt:Stream", "RTP-Unicast")
		wire.Field(setup.CreateElement("tt:Transport"), "tt:Protocol", "RTSP")
		wire.Field(op, "trt:ProfileToken", id)
	})
	if err != nil {
		return "", err
	}
	return wire.DirectText(response.FindElement("MediaUri/Uri")), nil
}
func (c *soapCamera) preset(ctx context.Context, id, action string, index int) error {
	name := map[string]string{"set": "SetPreset", "goto": "GotoPreset", "remove": "RemovePreset"}[action]
	if name == "" {
		return fmt.Errorf("unknown preset action")
	}
	token := strconv.Itoa(index)
	_, err := c.call(ctx, "tptz:"+name, func(op *etree.Element) {
		wire.Field(op, "tptz:ProfileToken", id)
		if action == "set" {
			wire.Field(op, "tptz:PresetName", "Preset-"+token)
		}
		wire.Field(op, "tptz:PresetToken", token)
	})
	return err
}
func decimal(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
func (c *soapCamera) move(ctx context.Context, id string, v motion) error {
	_, err := c.call(ctx, "tptz:ContinuousMove", func(op *etree.Element) {
		wire.Field(op, "tptz:ProfileToken", id)
		speed := op.CreateElement("tptz:Velocity")
		pan := speed.CreateElement("tt:PanTilt")
		pan.CreateAttr("x", decimal(v.pan))
		pan.CreateAttr("y", decimal(v.tilt))
		speed.CreateElement("tt:Zoom").CreateAttr("x", decimal(v.zoom))
		wire.Field(op, "tptz:Timeout", "PT1S")
	})
	return err
}
func (c *soapCamera) stop(ctx context.Context, id string) error {
	_, err := c.call(ctx, "tptz:Stop", func(op *etree.Element) {
		wire.Field(op, "tptz:ProfileToken", id)
		wire.Field(op, "tptz:PanTilt", "true")
		wire.Field(op, "tptz:Zoom", "true")
	})
	return err
}
func (c *soapCamera) source(ctx context.Context, id string) (string, error) {
	reply, err := c.call(ctx, "trt:GetProfile", func(op *etree.Element) { wire.Field(op, "trt:ProfileToken", id) })
	if err != nil {
		return "", err
	}
	token := wire.DirectText(reply.FindElement("Profile/VideoSourceConfiguration/SourceToken"))
	if token == "" {
		return "", fmt.Errorf("video source token is empty")
	}
	return token, nil
}
func (c *soapCamera) focus(ctx context.Context, id string, speed float64) error {
	source, err := c.source(ctx, id)
	if err != nil {
		return err
	}
	_, err = c.call(ctx, "timg:Move", func(op *etree.Element) {
		wire.Field(op, "timg:VideoSourceToken", source)
		wire.Field(op.CreateElement("timg:Focus").CreateElement("tt:Continuous"), "tt:Speed", decimal(speed))
	})
	return err
}
func (c *soapCamera) iris(ctx context.Context, id string, delta float64) error {
	source, err := c.source(ctx, id)
	if err != nil {
		return err
	}
	bind := func(op *etree.Element) { wire.Field(op, "timg:VideoSourceToken", source) }
	reply, err := c.call(ctx, "timg:GetImagingSettings", bind)
	if err != nil {
		return err
	}
	settings := reply.SelectElement("ImagingSettings")
	if settings == nil {
		return fmt.Errorf("missing imaging settings")
	}
	if err := adjustIris(settings, delta); err != nil {
		return err
	}
	_, err = c.call(ctx, "timg:SetImagingSettings", func(op *etree.Element) {
		bind(op)
		op.AddChild(settings)
		wire.Field(op, "timg:ForcePersistence", "true")
	})
	return err
}

const (
	imagingSchema  = "http://www.onvif.org/ver10/schema"
	imagingService = "http://www.onvif.org/ver20/imaging/wsdl"
)

// etree.SetText 只替换开头连续的文本，需同时清除注释之后遗留的旧值。
func setImagingText(field *etree.Element, value string) {
	for _, child := range field.Child {
		if text, ok := child.(*etree.CharData); ok {
			text.Data = ""
		}
	}
	field.SetText(value)
}

func adjustIris(settings *etree.Element, delta float64) error {
	prepareImagingSettings(settings)
	exposure := imagingField(settings, "Exposure")
	if exposure == nil {
		// ImagingSettings20 中曝光位于对比度之后、聚焦及锐度之前。
		index := len(settings.Child)
		for _, child := range settings.ChildElements() {
			switch child.Tag {
			case "BacklightCompensation", "Brightness", "ColorSaturation", "Contrast":
				continue
			}
			index = child.Index()
			break
		}
		exposure = newImagingField("Exposure")
		settings.InsertChildAt(index, exposure)
	}
	mode := imagingField(exposure, "Mode")
	if mode == nil {
		mode = newImagingField("Mode")
		exposure.InsertChildAt(0, mode)
	}
	setImagingText(mode, "MANUAL")
	iris := imagingField(exposure, "Iris")
	var previous float64
	if iris == nil {
		iris = newImagingField("Iris")
		exposure.AddChild(iris)
	} else {
		var err error
		previous, err = strconv.ParseFloat(strings.TrimSpace(wire.DirectText(iris)), 64)
		if err != nil || math.IsNaN(previous) || math.IsInf(previous, 0) {
			return fmt.Errorf("invalid iris value")
		}
	}
	step := math.Copysign(min(0.3, max(0.02, math.Abs(delta))), delta)
	setImagingText(iris, decimal(min(1, max(0, previous+step))))
	return nil
}

// 成像配置从响应移到新请求时，保留原来从祖先继承的声明，以最近一层为准。
func prepareImagingSettings(settings *etree.Element) {
	for ancestor := settings.Parent(); ancestor != nil; ancestor = ancestor.Parent() {
		for _, attr := range ancestor.Attr {
			if attr.Space != "xmlns" && attr.FullKey() != "xmlns" {
				continue
			}
			if settings.SelectAttr(attr.FullKey()) == nil {
				settings.CreateAttr(attr.FullKey(), attr.Value)
			}
		}
	}
	// 已使用正确命名空间的设备可自选前缀，不覆盖厂商绑定的 timg。
	if settings.NamespaceURI() != imagingService {
		prefix := "timg"
		for settings.SelectAttr("xmlns:"+prefix) != nil {
			prefix += "_"
		}
		settings.Space = prefix
		settings.CreateAttr("xmlns:"+prefix, imagingService)
	}
}

func imagingField(parent *etree.Element, name string) *etree.Element {
	for _, child := range parent.SelectElements(name) {
		if ns := child.NamespaceURI(); ns == imagingSchema || ns == "" || ns == imagingService {
			return child
		}
	}
	return nil
}

// 新字段单独声明命名空间，避免沿用设备为 tt 指定的厂商扩展。
func newImagingField(name string) *etree.Element {
	field := etree.NewElement("tt:" + name)
	field.CreateAttr("xmlns:tt", imagingSchema)
	return field
}
