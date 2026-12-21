package onvifadapter

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
	"golang.org/x/net/ipv4"
)

// 每个支持组播的接口只用首个 IPv4 地址探测，单个接口失败不影响其余接口。
func discoveryIP(iface *net.Interface) net.IP {
	if iface.Flags&net.FlagMulticast == 0 {
		return nil
	}
	addresses, err := iface.Addrs()
	if err != nil {
		return nil
	}
	for _, address := range addresses {
		if local, ok := address.(*net.IPNet); ok && local.IP.To4() != nil {
			return local.IP
		}
	}
	return nil
}

func discoverAddresses(ctx context.Context) (<-chan string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	found := make(chan string, 8)
	go func() {
		defer close(found)
		var readers sync.WaitGroup
		for i := range interfaces {
			iface := &interfaces[i]
			if ip := discoveryIP(iface); ip != nil {
				readers.Go(func() { probeInterface(ctx, iface, ip, found) })
			}
		}
		readers.Wait()
	}()
	return found, nil
}
func probeInterface(ctx context.Context, iface *net.Interface, ip net.IP, found chan<- string) {
	packet, err := wire.Probe()
	if err != nil {
		return
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
	if err != nil {
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	multicast := ipv4.NewPacketConn(conn)
	if err = multicast.SetMulticastInterface(iface); err != nil {
		return
	}
	// 保留原发现范围。部分系统不支持设置 TTL 时仍按系统默认值发送。
	_ = multicast.SetMulticastTTL(2)
	peer, err := net.ResolveUDPAddr("udp4", wire.DiscoveryGroup)
	if err != nil {
		return
	}
	if _, err = conn.WriteToUDP(packet, peer); err != nil {
		return
	}
	if err = conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return
	}
	buf := make([]byte, 65535)
	seen := map[string]bool{}
	client := &http.Client{Timeout: 3 * time.Second}
	for ctx.Err() == nil {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		for _, host := range wire.Addresses(buf[:n]) {
			if seen[host] {
				continue
			}
			if _, err := openCamera(ctx, deviceConfig{address: host}, client); err != nil {
				continue
			}
			seen[host] = true
			select {
			case found <- host:
			case <-ctx.Done():
				return
			}
		}
	}
}

// DiscoverList 供管理端使用。桥接网络收不到组播时，只探测管理员明确配置的地址。
func (a *Adapter) DiscoverList(ctx context.Context, targets []string) []DiscoverResponse {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	found, _ := discoverAddresses(ctx)
	direct := make(chan string, 16)
	go func() {
		defer close(direct)
		var wg sync.WaitGroup
		for _, target := range targets[:min(len(targets), 16)] {
			target = strings.TrimSpace(target)
			host, port, err := net.SplitHostPort(target)
			if err != nil || net.ParseIP(host) == nil || port == "" {
				continue
			}
			wg.Go(func() {
				if _, err := openCamera(ctx, deviceConfig{address: target}, a.client); err == nil {
					direct <- target
				}
			})
		}
		wg.Wait()
	}()
	seen := map[string]bool{}
	list := []DiscoverResponse{}
	for found != nil || direct != nil {
		var addr string
		var ok bool
		select {
		case <-ctx.Done():
			return list
		case addr, ok = <-found:
			if !ok {
				found = nil
				continue
			}
		case addr, ok = <-direct:
			if !ok {
				direct = nil
				continue
			}
		}
		row := toDiscoverResponse(addr)
		if !seen[row.Addr] && !a.knownAddress(row.Addr) {
			list = append(list, row)
			seen[row.Addr] = true
		}
	}
	return list
}
