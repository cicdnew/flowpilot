package proxy

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"flowpilot/internal/models"
)

func TestReserveUniqueProxyConcurrency20UniqueProxies(t *testing.T) {
	m, db := setupTestManager(t, models.RotationRoundRobin)
	for i := 0; i < 20; i++ {
		addHealthyProxy(t, db, fmt.Sprintf("uproxy-%d", i), fmt.Sprintf("10.0.0.%d:8080", i+1), "US", 20+i, 0)
	}

	const workers = 20
	var wg sync.WaitGroup
	leases := make([]*Reservation, workers)
	errs := make([]error, workers)

	startGate := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			lease, _, _, err := m.ReserveUniqueProxyWithFallback(context.Background(), "", models.ProxyFallbackStrict)
			leases[idx] = lease
			errs[idx] = err
		}(i)
	}
	close(startGate)
	wg.Wait()

	seen := make(map[string]struct{}, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed to reserve unique proxy: %v", i, errs[i])
		}
		if leases[i] == nil {
			t.Fatalf("worker %d returned nil reservation", i)
		}
		id := leases[i].ProxyID()
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate proxy %s assigned across concurrent unique reservations", id)
		}
		seen[id] = struct{}{}
		if got := m.ActiveReservations(id); got != 1 {
			t.Fatalf("proxy %s active reservations = %d, want 1", id, got)
		}
	}
	if len(seen) != 20 {
		t.Fatalf("distinct proxies = %d, want 20", len(seen))
	}

	for _, lease := range leases {
		if err := lease.Release(); err != nil {
			t.Fatalf("release lease %s: %v", lease.ProxyID(), err)
		}
		if got := m.ActiveReservations(lease.ProxyID()); got != 0 {
			t.Fatalf("proxy %s active reservations after release = %d, want 0", lease.ProxyID(), got)
		}
	}
}

func TestReserveUniqueProxyRejectsDuplicateWhenExhausted(t *testing.T) {
	m, db := setupTestManager(t, models.RotationRoundRobin)
	for i := 0; i < 10; i++ {
		addHealthyProxy(t, db, fmt.Sprintf("pool10-%d", i), fmt.Sprintf("10.1.0.%d:8080", i+1), "US", 10, 0)
	}

	leases := make([]*Reservation, 0, 10)
	for i := 0; i < 10; i++ {
		lease, _, _, err := m.ReserveUniqueProxyWithFallback(context.Background(), "", models.ProxyFallbackStrict)
		if err != nil {
			t.Fatalf("reserve %d: %v", i, err)
		}
		leases = append(leases, lease)
	}

	ok, _, err := m.HasAvailableProxyWithOptions(context.Background(), "", models.ProxyFallbackStrict, true)
	if err != nil {
		t.Fatalf("HasAvailableProxyWithOptions: %v", err)
	}
	if ok {
		t.Fatal("expected no available unique proxy while all 10 are leased")
	}

	_, _, _, err = m.ReserveUniqueProxyWithFallback(context.Background(), "", models.ProxyFallbackStrict)
	if !errors.Is(err, ErrProxyInUse) {
		t.Fatalf("expected ErrProxyInUse when all proxies are leased, got: %v", err)
	}

	if err := leases[0].Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	nextLease, _, _, err := m.ReserveUniqueProxyWithFallback(context.Background(), "", models.ProxyFallbackStrict)
	if err != nil {
		t.Fatalf("expected re-acquire after release, got: %v", err)
	}
	if nextLease.ProxyID() != leases[0].ProxyID() {
		t.Fatalf("expected freed proxy %s, got %s", leases[0].ProxyID(), nextLease.ProxyID())
	}
	for _, l := range leases[1:] {
		_ = l.Release()
	}
	_ = nextLease.Release()
}
