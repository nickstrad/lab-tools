package main

import (
	"fmt"
	"sync"
	"time"
)

const (
	requests = 12
	capacity = 2
	service  = 100 * time.Millisecond
)

type sample struct {
	wait, latency time.Duration
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// A closed-loop client sends its next request only after the previous one completes.
func run(clients int) {
	leases := make(chan struct{}, capacity)
	start := make(chan struct{})
	var workers sync.WaitGroup
	var samples [requests]sample
	for client := 0; client < clients; client++ {
		workers.Add(1)
		go func(id int) {
			defer workers.Done()
			<-start
			for i := id; i < requests; i += clients {
				arrival := time.Now()
				leases <- struct{}{}
				acquired := time.Now()
				time.Sleep(service)
				<-leases
				// Each worker owns distinct sample indices; read only after Wait.
				samples[i] = sample{acquired.Sub(arrival), time.Since(arrival)}
			}
		}(client)
	}
	begin := time.Now()
	close(start)
	workers.Wait()
	elapsed := time.Since(begin)
	var wait, latency, maxWait time.Duration
	for _, s := range samples {
		if s.latency < service || s.wait < 0 || s.wait > s.latency {
			panic("invalid or missing sample")
		}
		wait += s.wait
		latency += s.latency
		if s.wait > maxWait {
			maxWait = s.wait
		}
	}
	fmt.Printf("%7d %9d %10.1f %10.2f %12.2f %12.2f %12.2f\n", clients, requests, ms(elapsed), float64(requests)/elapsed.Seconds(), ms(wait)/requests, ms(maxWait), ms(latency)/requests)
}

func main() {
	fmt.Printf("Synthetic pool: leases=%d service_ms=%.0f requests_per_trial=%d\n", capacity, ms(service), requests)
	fmt.Println("clients completed elapsed_ms     req/s mean_wait_ms  max_wait_ms mean_lat_ms")
	for _, clients := range []int{1, 2, 4} {
		run(clients)
	}
}
