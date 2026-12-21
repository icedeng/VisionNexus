package stat

import "testing"

func TestQueueWindowAndSnapshot(t *testing.T) {
	for _, size := range []uint8{1, 3, 30, 255} {
		q := NewCircleQueue(size)
		if q.Last() != nil || q.Range() != nil {
			t.Fatal("初始值变化")
		}
		for i := 1; i <= int(size)*3+1; i++ {
			q.Push(PercentData{Used: float64(i)})
			view := q.Range()
			if len(view) != min(i, int(size)) || q.Last().Used != float64(i) {
				t.Fatal(size, i)
			}
			for j, row := range view {
				if row.Used != float64(i-len(view)+1+j) {
					t.Fatal(size, i, j)
				}
			}
			view[len(view)-1].Used = -1
			q.Last().Used = -2
			if q.Last().Used != float64(i) {
				t.Fatal("返回的快照共享内存")
			}
		}
	}
}
