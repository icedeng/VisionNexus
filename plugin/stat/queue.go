package stat

import (
	"sync"

	"github.com/ixugo/goddd/pkg/orm"
)

// PercentData 时间百分比
type PercentData struct {
	Time orm.Time `json:"time"`
	Used float64  `json:"used"`

	Up   float64 `json:"up"`
	Down float64 `json:"down"`
}

// CircleQueue 按采样时间保留最近一段数据。
type CircleQueue struct {
	mu      sync.RWMutex
	samples []PercentData
	start   int
}

func NewCircleQueue(size uint8) *CircleQueue {
	return &CircleQueue{samples: make([]PercentData, 0, size)}
}

func (q *CircleQueue) Push(sample PercentData) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.samples) < cap(q.samples) {
		q.samples = append(q.samples, sample)
		return
	}
	q.samples[q.start] = sample
	q.start++
	if q.start == len(q.samples) {
		q.start = 0
	}
}

func (q *CircleQueue) Last() *PercentData {
	q.mu.RLock()
	defer q.mu.RUnlock()
	if len(q.samples) == 0 {
		return nil
	}
	end := q.start
	if end == 0 {
		end = len(q.samples)
	}
	last := q.samples[end-1]
	return &last
}

func (q *CircleQueue) Range() []PercentData {
	q.mu.RLock()
	defer q.mu.RUnlock()
	if len(q.samples) == 0 {
		return nil
	}
	result := make([]PercentData, len(q.samples))
	n := copy(result, q.samples[q.start:])
	copy(result[n:], q.samples[:q.start])
	return result
}
