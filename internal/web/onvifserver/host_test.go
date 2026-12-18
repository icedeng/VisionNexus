package onvifserver

import (
	"testing"

	"github.com/icedeng/VisionNexus/internal/conf"
)

func TestAdvertiseHostPrefersSDPIP(t *testing.T) {
	cfg := &conf.Bootstrap{
		Media: conf.Media{IP: "127.0.0.1", SDPIP: "192.0.2.44"},
		Sip:   conf.SIP{Host: "192.0.2.41"},
	}
	if got := advertiseHost(cfg); got != "192.0.2.44" {
		t.Fatalf("got %q want 192.0.2.44", got)
	}
}
