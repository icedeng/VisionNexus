package onvifwire

import (
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

const DiscoveryGroup = "239.255.255.250:3702"
const DeviceType = "dn:NetworkVideoTransmitter"
const Scopes = "onvif://www.onvif.org/name/VisionNexus onvif://www.onvif.org/Profile/Streaming onvif://www.onvif.org/type/Network_Video_Transmitter"

func discovery(action, to string) Envelope {
	e := New()
	Field(e.Header, "a:MessageID", "uuid:"+uuid.NewString())
	Field(e.Header, "a:To", to)
	Field(e.Header, "a:Action", Discovery+"/"+action)
	return e
}
func Probe() ([]byte, error) {
	e := discovery("Probe", "urn:schemas-xmlsoap-org:ws:2005:04:discovery")
	Field(e.Body.CreateElement("d:Probe"), "d:Types", DeviceType)
	return e.Doc.WriteToBytes()
}
func Addresses(packet []byte) []string {
	env, err := Parse(packet)
	if err != nil {
		return nil
	}
	op := env.Operation()
	if op == nil || op.Tag != "ProbeMatches" {
		return nil
	}
	var hosts []string
	for _, match := range op.SelectElements("ProbeMatch") {
		fields := strings.Fields(Text(match, "XAddrs"))
		if len(fields) == 0 {
			continue
		}
		u, err := url.Parse(fields[0])
		if err == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https") {
			hosts = append(hosts, u.Host)
		}
	}
	return hosts
}
func ProbeResponse(packet []byte, host string, port int, serial string) []byte {
	probe, err := Parse(packet)
	if err != nil {
		return nil
	}
	op := probe.Operation()
	if op == nil || op.Tag != "Probe" {
		return nil
	}
	response := discovery("ProbeMatches", Addressing+"/role/anonymous")
	if id := strings.TrimSpace(Text(probe.Header, "MessageID")); id != "" {
		Field(response.Header, "a:RelatesTo", "uuid:"+strings.TrimPrefix(id, "uuid:"))
	}
	match := response.Body.CreateElement("d:ProbeMatches").CreateElement("d:ProbeMatch")
	Field(match.CreateElement("a:EndpointReference"), "a:Address", "uuid:"+serial)
	Field(match, "d:Types", DeviceType)
	Field(match, "d:Scopes", Scopes)
	Field(match, "d:XAddrs", "http://"+net.JoinHostPort(host, strconv.Itoa(port))+"/onvif/device_service")
	Field(match, "d:MetadataVersion", "1")
	raw, _ := response.Doc.WriteToBytes()
	return raw
}
