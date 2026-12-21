package onvifserver

import (
	"github.com/beevik/etree"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

func (s service) media(req, out *etree.Element, profiles []streamProfile, host string) bool {
	token := wire.DirectText(req.SelectElement("ProfileToken"))
	switch req.Tag {
	case "GetProfiles":
		for _, item := range profiles {
			writeProfile(out, "trt:Profiles", item)
		}
	case "GetProfile":
		selected := streamProfile{Token: token, Name: token}
		for _, item := range profiles {
			if item.Token == token {
				selected = item
				break
			}
		}
		writeProfile(out, "trt:Profile", selected)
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
				uri = "http://" + host + "/"
			}
		}
		wire.Field(out.CreateElement("trt:MediaUri"), "tt:Uri", uri)
	case "GetVideoSources":
		for _, item := range profiles {
			src := attributes(out.CreateElement("trt:VideoSources"), "token", item.Token)
			wire.Field(src, "tt:Framerate", "30.000000")
			resolution(src, "tt:Resolution")
		}
	case "GetVideoSourceConfigurations":
		for _, item := range profiles {
			writeSource(out, "Configurations", item.Token)
		}
	case "GetVideoSourceConfiguration":
		writeSource(out, "Configuration", wire.DirectText(req.SelectElement("ConfigurationToken")))
	case "GetVideoEncoderConfigurations", "GetVideoEncoderConfiguration":
		writeEncoder(out, req.Tag[3:])
	case "GetVideoEncoderConfigurationOptions":
		options := out.CreateElement("trt:Options")
		limits := func(parent *etree.Element, kind, min, max string) {
			fields(parent.CreateElement("tt:"+kind+"Range"), "tt", "Min", min, "Max", max)
		}
		limits(options, "Quality", "1", "6")
		codec := options.CreateElement("tt:H264")
		resolution(codec, "tt:ResolutionsAvailable")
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
func resolution(parent *etree.Element, tag string) {
	fields(parent.CreateElement(tag), "tt", "Width", "1920", "Height", "1080")
}
func writeProfile(parent *etree.Element, tag string, item streamProfile) {
	row := attributes(parent.CreateElement(tag), "fixed", "true", "token", item.Token)
	wire.Field(row, "tt:Name", item.Name)
	writeSource(row, "VideoSourceConfiguration", item.Token)
	writeEncoder(row, "VideoEncoderConfiguration")
}
func writeSource(parent *etree.Element, kind, token string) {
	src := attributes(parent.CreateElement("tt:"+kind), "fixed", "true", "token", token)
	fields(src, "tt", "Name", "VSC", "SourceToken", token)
	attributes(src.CreateElement("tt:Bounds"), "width", "1920", "height", "1080", "x", "0", "y", "0")
}
func writeEncoder(parent *etree.Element, kind string) {
	encoder := attributes(parent.CreateElement("tt:"+kind), "token", "vec")
	fields(encoder, "tt", "Name", "VEC", "UseCount", "1", "Encoding", "H264")
	resolution(encoder, "tt:Resolution")
	wire.Field(encoder, "tt:Quality", "0")
	fields(encoder.CreateElement("tt:RateControl"), "tt", "FrameRateLimit", "30", "EncodingInterval", "1", "BitrateLimit", "8192")
	fields(encoder.CreateElement("tt:H264"), "tt", "GovLength", "10", "H264Profile", "Main")
	wire.Field(encoder, "tt:SessionTimeout", "PT10S")
}
