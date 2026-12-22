package stat

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ixugo/goddd/pkg/orm"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
)

type UsageStat struct {
	Name      string `json:"name"`       // 路径
	Unit      string `json:"unit"`       // 单位
	Size      string `json:"size"`       // 大小
	FreeSpace string `json:"free_space"` // 可用空间
	Used      string `json:"used"`       // 已使用
	Percent   string `json:"percent"`    // 比率
	Threshold string `json:"threshold"`  // 阈值
}

const TopQueneCap = 30

var (
	memData   = NewCircleQueue(TopQueneCap)
	cpuData   = NewCircleQueue(TopQueneCap)
	netData   = NewCircleQueue(TopQueneCap)
	currentMu sync.RWMutex
	latest    usage
)

type usage struct {
	memory, cpu, kernel      float64
	used, total, kernelTotal uint64
}

func snapshot() usage {
	currentMu.RLock()
	defer currentMu.RUnlock()
	return latest
}
func GetCurrentMem() float64        { return snapshot().memory }
func GetCurrentCPU() float64        { return snapshot().cpu }
func GetCurrentMainDisk() uint64    { return snapshot().used }
func GetTotalMainDisk() uint64      { return snapshot().total }
func GetCurrentKernelDisk() float64 { return snapshot().kernel }
func GetTotalKernelDisk() uint64    { return snapshot().kernelTotal }

// MainDisk 在同一采样周期内读取已用空间和总量。
func MainDisk() (uint64, uint64) { s := snapshot(); return s.used, s.total }
func GetMemData() []PercentData  { return memData.Range() }
func GetCPUData() []PercentData  { return cpuData.Range() }
func GetNetData() []PercentData  { return netData.Range() }

func LoadTop(path string) {
	LoadTopContext(context.Background(), path)
}

func LoadTopContext(ctx context.Context, path string) {
	var sampler networkSampler
	clock := time.NewTicker(time.Second)
	defer clock.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-clock.C:
			collectTop(path, &sampler)
		}
	}
}

// 采集器可能同时返回读数和错误。保留有效的零值，缺测时沿用上一次快照。
func recordPercent(at orm.Time, queue *CircleQueue, label string, value *float64, err error) {
	if err != nil && err.Error() != "not implemented yet" {
		slog.Error(label, "err", err)
	}
	if value != nil {
		queue.Push(PercentData{Time: at, Used: *value})
	}
}

func collectTop(path string, network *networkSampler) {
	at := orm.Now()
	var processor, ram *float64
	values, cpuErr := cpu.Percent(0, false)
	if len(values) != 0 {
		processor = &values[0]
	}
	recordPercent(at, cpuData, "LoadTop cpu", processor, cpuErr)
	memory, memErr := mem.VirtualMemory()
	if memory != nil {
		ram = &memory.UsedPercent
	}
	recordPercent(at, memData, "LoadTop VirtualMemory", ram, memErr)
	if counters, err := readNetworkCounters(net.IOCounters); err == nil {
		sampledAt := time.Now()
		if up, down, ready := network.sample(counters, sampledAt); ready {
			netData.Push(PercentData{Time: orm.Time{Time: sampledAt}, Up: up, Down: down})
		}
	}
	diskUsage, diskErr := disk.Usage(path)
	currentMu.Lock()
	defer currentMu.Unlock()
	if ram != nil {
		latest.memory = *ram
	}
	if processor != nil {
		latest.cpu = *processor
	}
	if diskErr == nil {
		latest.used, latest.total = diskUsage.Used, diskUsage.Total
	}
}

// 第三方 netstat 解析在部分 macOS 环境会 panic；指标不可用不能终止整个服务。
func readNetworkCounters(read func(bool) ([]net.IOCountersStat, error)) (counters []net.IOCountersStat, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			counters = nil
			err = fmt.Errorf("read network counters: %v", failure)
		}
	}()
	return read(true)
}

type networkSampler struct {
	previous map[string]net.IOCountersStat
	at       time.Time
}

// 逐网卡检查回退和集合变化；重置基线时不生成伪造的零速率或下溢尖峰。
func (s *networkSampler) sample(counters []net.IOCountersStat, now time.Time) (up, down float64, ready bool) {
	current := make(map[string]net.IOCountersStat, len(counters))
	for _, counter := range counters {
		current[counter.Name] = counter
	}
	defer func() { s.previous, s.at = current, now }()
	elapsed := now.Sub(s.at).Seconds()
	if s.at.IsZero() || elapsed <= 0 || len(current) == 0 || len(current) != len(s.previous) {
		return 0, 0, false
	}
	for name, counter := range current {
		previous, exists := s.previous[name]
		if !exists || counter.BytesSent < previous.BytesSent || counter.BytesRecv < previous.BytesRecv {
			return 0, 0, false
		}
		up += float64(counter.BytesSent-previous.BytesSent) * 8 / elapsed
		down += float64(counter.BytesRecv-previous.BytesRecv) * 8 / elapsed
	}
	return up, down, true
}
