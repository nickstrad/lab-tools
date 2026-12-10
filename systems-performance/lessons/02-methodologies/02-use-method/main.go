package main

import (
	"fmt"
	"time"
)

const (
	service = 150 * time.Millisecond
	window  = 1500 * time.Millisecond
)

type stats struct {
	offered, completed, rejected, peakQueue, waited int
	busy, queueWait                                 time.Duration
}

// Admit one batch before servicing it: one active lease and one waiting slot.
// No goroutines or sockets are needed to demonstrate the resource accounting.
func (s *stats) batch(n int) {
	var admitted []time.Time
	for i := 0; i < n; i++ {
		s.offered++
		if len(admitted) == 2 {
			s.rejected++
			continue
		}
		admitted = append(admitted, time.Now())
		if depth := len(admitted) - 1; depth > s.peakQueue {
			s.peakQueue = depth
		}
	}
	for i, arrival := range admitted {
		start := time.Now()
		if i > 0 {
			s.waited++
			s.queueWait += start.Sub(arrival)
		}
		time.Sleep(service)
		s.busy += time.Since(start)
		s.completed++
	}
}

func run(name string, batches []int) stats {
	var s stats
	start := time.Now()
	for i, n := range batches {
		if i > 0 {
			time.Sleep(service) // idle gap between spaced batches
		}
		s.batch(n)
	}
	if remaining := window - time.Since(start); remaining > 0 {
		time.Sleep(remaining)
	}
	elapsed := time.Since(start)
	fmt.Printf("%s window_ms=%.1f busy_ms=%.1f utilization_pct=%.1f peak_queue=%d waited=%d queue_wait_total_ms=%.1f rejected=%d completed=%d offered=%d\n",
		name, ms(elapsed), ms(s.busy), 100*float64(s.busy)/float64(elapsed), s.peakQueue, s.waited, ms(s.queueWait), s.rejected, s.completed, s.offered)
	if elapsed > window+100*time.Millisecond {
		fmt.Println("Note: window overran by >100ms; compare actual intervals and rerun if needed.")
	}
	return s
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func main() {
	fmt.Println("Synthetic pool: capacity=1 queue_capacity=1 service_ms=150 target_window_ms=1500")
	a := run("spaced", []int{1, 1, 1, 1})
	b := run("burst", []int{4})
	if a.offered != 4 || a.completed != 4 || a.rejected != 0 || a.peakQueue != 0 || a.waited != 0 || b.offered != 4 || b.completed != 2 || b.rejected != 2 || b.peakQueue != 1 || b.waited != 1 {
		panic("unexpected admission accounting")
	}
}
