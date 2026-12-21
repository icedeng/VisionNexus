package onvifserver

import (
	"cmp"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

func Register(g gin.IRouter, ipcCore ipc.Core, smsCore sms.Core, cfg *conf.Bootstrap, image Snapshot) {
	provider := NewStreamProvider(ipcCore, smsCore, cfg)
	provider.image = image
	g.GET("/onvif/snapshot", gin.WrapF(provider.snapshot))
	serial := cmp.Or(cfg.BuildVersion, "visionnexus")
	advHost := advertiseHost(cfg)
	endpoint := gin.WrapH(soapHandler(provider, cfg, serial, advHost))
	for _, path := range []string{"/onvif/device_service", "/onvif/media_service", "/onvif/events_service", "/onvif/ptz_service", "/onvif/recording_service", "/onvif/search_service"} {
		g.Any(path, endpoint)
	}
	g.GET("/onvif/profiles", func(c *gin.Context) {
		rows := provider.ProfileSnapshot()
		c.JSON(http.StatusOK, gin.H{"profiles": rows, "count": len(rows)})
	})
	startDiscovery(cfg, serial, advHost)
}

type service struct {
	catalog
	extra                      *extensions
	version, serial, advertise string
}

func (s service) host(request string) string {
	if s.extra != nil {
		if addr := s.extra.settings.HTTPAddress; addr != "" {
			if _, _, ok := endpoint(addr); ok {
				return addr
			}
		}
	}
	if s.advertise == "" {
		return request
	}
	name, port, err := net.SplitHostPort(request)
	if err != nil {
		name = request
	}
	switch strings.Trim(name, "[]") {
	case "::1", "localhost", "127.0.0.1":
		if port != "" {
			return net.JoinHostPort(s.advertise, port)
		}
		return s.advertise
	}
	return request
}
func soapHandler(provider catalog, cfg *conf.Bootstrap, serial, advHost string) http.Handler {
	s := service{catalog: provider, version: cfg.BuildVersion, serial: serial, advertise: advHost}
	credentials := cfg.Server.ONVIF
	if p, ok := provider.(*StreamProvider); ok {
		s.extra = &extensions{provider: p, settings: credentials, subscriptions: make(map[string]*subscription)}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if credentials.Username == "" || credentials.Password == "" {
			http.Error(w, "ONVIF credentials required", 401)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			http.Error(w, "invalid SOAP request", 400)
			return
		}
		req, err := wire.Parse(raw)
		if err != nil || !req.Authenticated(credentials.Username, credentials.Password) {
			http.Error(w, "unauthorized", 401)
			return
		}
		op := req.Operation()
		if op == nil {
			http.Error(w, "malformed request body", 400)
			return
		}
		response := wire.New()
		handled, ok := false, false
		if s.extra != nil {
			handled, ok = s.extra.respond(r, op, response.Body, s.host(r.Host))
		}
		if (handled && !ok) || (!handled && !s.respond(op, response.Body, s.host(r.Host))) {
			http.Error(w, "unsupported operation", 400)
			return
		}
		w.Header().Set("Content-Type", wire.ContentType)
		if _, err = response.Doc.WriteTo(w); err != nil {
			slog.Warn("ONVIF response failed", "err", err)
		}
	})
}

// 发现服务只应答入站 Probe，不对外发送主动探测。
func startDiscovery(cfg *conf.Bootstrap, serial, host string) {
	addr, err := net.ResolveUDPAddr("udp4", wire.DiscoveryGroup)
	if err != nil {
		slog.Warn("ONVIF discovery address", "err", err)
		return
	}
	socket, err := net.ListenMulticastUDP("udp4", nil, addr)
	if err != nil {
		slog.Warn("ONVIF discovery listen", "err", err)
		return
	}
	port := cfg.Server.HTTP.Port
	if override, n, ok := endpoint(cfg.Server.ONVIF.HTTPAddress); ok {
		host, port = override, n
	}
	go func() {
		defer socket.Close()
		data := make([]byte, 65535)
		for {
			n, peer, err := socket.ReadFromUDP(data)
			if err != nil {
				return
			}
			local := host
			if local == "" {
				local = "127.0.0.1"
				if route, err := net.DialUDP("udp4", nil, peer); err == nil {
					local = route.LocalAddr().(*net.UDPAddr).IP.String()
					route.Close()
				}
			}
			if reply := wire.ProbeResponse(data[:n], local, port, serial); len(reply) > 0 {
				_, _ = socket.WriteToUDP(reply, peer)
			}
		}
	}()
}
