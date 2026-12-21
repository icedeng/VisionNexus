package onvifserver

import (
	"strconv"

	"github.com/beevik/etree"
	cam "github.com/icedeng/VisionNexus/internal/adapter/onvifadapter"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

func (s service) media(req, out *etree.Element, profiles []streamProfile, host string) bool {
	token := wire.DirectText(req.SelectElement("ProfileToken"))
	var metadata map[string]videoInfo
	if req.Tag != "GetSnapshotUri" && req.Tag != "GetStreamUri" {
		metadata = s.metadata()
	}
	switch req.Tag {
	case "GetProfiles":
		for _, item := range profiles {
			writeProfile(out, "trt:Profiles", item, metadata[item.Token])
		}
	case "GetProfile":
		var selected streamProfile
		for _, item := range profiles {
			if item.Token == token {
				selected = item
				break
			}
		}
		if selected.Token == "" {
			return false
		}
		writeProfile(out, "trt:Profile", selected, metadata[token])
	case "GetStreamUri", "GetSnapshotUri":
		var uri string
		if req.Tag == "GetStreamUri" {
			uri = s.GetStreamURI(token, host)
			if uri == "" {
				return false
			}
		} else {
			uri = s.GetSnapshotURI(token, host)
			if uri == "" {
				return false
			}
		}
		u := out.CreateElement("trt:MediaUri")
		ttl := "PT0S"
		if req.Tag == "GetSnapshotUri" {
			ttl = "PT60S"
		}
		fields(u, "tt", "Uri", uri, "InvalidAfterConnect", "false", "InvalidAfterReboot", "true", "Timeout", ttl)
	case "GetVideoSources":
		for _, item := range profiles {
			src := attributes(out.CreateElement("trt:VideoSources"), "token", item.Token)
			wire.Field(src, "tt:Framerate", "30.000000")
			resolution(src, "tt:Resolution", metadata[item.Token])
		}
	case "GetVideoSourceConfigurations":
		for _, item := range profiles {
			writeSource(out, "Configurations", item.Token, metadata[item.Token])
		}
	case "GetVideoSourceConfiguration":
		id := wire.DirectText(req.SelectElement("ConfigurationToken"))
		writeSource(out, "Configuration", id, metadata[id])
	case "GetVideoEncoderConfigurations":
		for _, item := range profiles {
			writeEncoder(out, "Configurations", item.Token, metadata[item.Token])
		}
	case "GetVideoEncoderConfiguration":
		id := wire.DirectText(req.SelectElement("ConfigurationToken"))
		writeEncoder(out, "Configuration", id, metadata[id])
	case "GetVideoEncoderConfigurationOptions":
		options := out.CreateElement("trt:Options")
		limits := func(parent *etree.Element, kind, min, max string) {
			fields(parent.CreateElement("tt:"+kind+"Range"), "tt", "Min", min, "Max", max)
		}
		limits(options, "Quality", "1", "6")
		codec := options.CreateElement("tt:H264")
		resolution(codec, "tt:ResolutionsAvailable", metadata[token])
		limits(codec, "GovLength", "0", "100")
		limits(codec, "FrameRate", "1", "30")
		limits(codec, "EncodingInterval", "1", "100")
		wire.Field(codec, "tt:H264ProfilesSupported", "Main")
	case "GetServiceCapabilities":
		caps := attributes(out.CreateElement("trt:Capabilities"), "SnapshotUri", "true", "Rotation", "false", "VideoSourceMode", "false", "OSD", "false", "TemporaryOSDText", "false", "EXICompression", "false")
		attributes(caps.CreateElement("trt:StreamingCapabilities"), "RTPMulticast", "false", "RTP_TCP", "false", "RTP_RTSP_TCP", "true", "NonAggregateControl", "false", "NoRTSPStreaming", "false")
	case "GetAudioEncoderConfigurations", "GetAudioSources", "GetAudioSourceConfigurations":
	default:
		return false
	}
	return true
}

type videoInfo struct {
	width, height int
	codec         string
	ptz           bool
}

func (s service) metadata() map[string]videoInfo {
	result := map[string]videoInfo{}
	if s.extra == nil {
		return result
	}
	p := s.extra.provider
	a, _ := p.ipc.GetProtocol(ipc.TypeOnvif).(*cam.Adapter)
	p.mu.RLock()
	rows := p.soap.channels
	p.mu.RUnlock()
	cache := map[string]map[string]videoInfo{}
	for _, ch := range rows {
		if ch.IsGB28181() {
			result[ch.ID] = videoInfo{ptz: s.extra.settings.AllowPTZ}
			continue
		}
		if !ch.IsOnvif() || a == nil {
			continue
		}
		if cache[ch.DID] == nil {
			list, ptz := a.CachedProfiles(ch.DID)
			cache[ch.DID] = map[string]videoInfo{}
			for _, f := range list {
				cache[ch.DID][f.Token] = videoInfo{f.Width, f.Height, f.Codec, ptz && s.extra.settings.AllowPTZ}
			}
		}
		result[ch.ID] = cache[ch.DID][ch.ChannelID]
	}
	return result
}
func (v videoInfo) size() (string, string) {
	if v.width <= 0 || v.height <= 0 {
		return "1920", "1080"
	}
	return strconv.Itoa(v.width), strconv.Itoa(v.height)
}
func resolution(parent *etree.Element, tag string, v videoInfo) {
	w, h := v.size()
	fields(parent.CreateElement(tag), "tt", "Width", w, "Height", h)
}
func writeProfile(parent *etree.Element, tag string, item streamProfile, v videoInfo) {
	row := attributes(parent.CreateElement(tag), "fixed", "true", "token", item.Token)
	wire.Field(row, "tt:Name", item.Name)
	writeSource(row, "VideoSourceConfiguration", item.Token, v)
	writeEncoder(row, "VideoEncoderConfiguration", item.Token, v)
	if v.ptz {
		ptz := attributes(row.CreateElement("tt:PTZConfiguration"), "token", item.Token)
		fields(ptz, "tt", "Name", "PTZ", "UseCount", "1", "NodeToken", item.Token, "DefaultPTZTimeout", "PT2S")
	}
}
func writeSource(parent *etree.Element, kind, token string, v videoInfo) {
	prefix := "tt:"
	if parent.Space == "trt" && parent.Tag != "Profiles" && parent.Tag != "Profile" {
		prefix = "trt:"
	}
	src := attributes(parent.CreateElement(prefix+kind), "token", token)
	fields(src, "tt", "Name", "VSC", "UseCount", "1", "SourceToken", token)
	w, h := v.size()
	attributes(src.CreateElement("tt:Bounds"), "width", w, "height", h, "x", "0", "y", "0")
}
func writeEncoder(parent *etree.Element, kind, id string, v videoInfo) {
	prefix := "tt:"
	if kind != "VideoEncoderConfiguration" {
		prefix = "trt:"
	}
	encoder := attributes(parent.CreateElement(prefix+kind), "token", id)
	if v.codec == "" {
		v.codec = "H264"
	}
	fields(encoder, "tt", "Name", "VEC", "UseCount", "1", "Encoding", v.codec)
	resolution(encoder, "tt:Resolution", v)
	wire.Field(encoder, "tt:Quality", "0")
	fields(encoder.CreateElement("tt:RateControl"), "tt", "FrameRateLimit", "30", "EncodingInterval", "1", "BitrateLimit", "8192")
	if v.codec == "H264" {
		fields(encoder.CreateElement("tt:H264"), "tt", "GovLength", "10", "H264Profile", "Main")
	}
	wire.Field(encoder, "tt:SessionTimeout", "PT10S")
}
