package classmesh

import (
	"context"
	"fmt"
	"runtime"
	"testing"
)

func BenchmarkGatedBatch(b *testing.B) {
	c := newWalk(b, []Stage{
		WithGate(decides("first", "weak", 0.8), mustGate(b, 0.9)),
		decides("second", "hit", 0.9),
	}, 0.9, nil)
	ctx := context.Background()
	for _, n := range []int{16, 64, 65} {
		b.Run(fmt.Sprintf("records=%d", n), func(b *testing.B) {
			records := make([]Record, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				got := c.ClassifyBatchConcurrent(ctx, records, 4)
				if got[n-1].Classification.Stage != "second" {
					b.Fatalf("last result = %+v", got[n-1])
				}
			}
		})
	}
}

func BenchmarkClassifyBatchConcurrent(b *testing.B) {
	c, err := New(newStatic("rules", map[string]string{"ping": "noise"}))
	if err != nil {
		b.Fatalf("New() error = %v", err)
	}
	records := make([]Record, 100_000)
	for i := range records {
		records[i] = Record{ID: fmt.Sprintf("r%d", i), Data: []byte("ping")}
	}
	workers := runtime.GOMAXPROCS(0)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.ClassifyBatchConcurrent(ctx, records, workers)
	}
}
