package queue

import (
	"container/heap"
	"context"
	"fmt"
	"testing"
	"time"

	"flowpilot/internal/models"
	"flowpilot/internal/proxy"
)

func addTestHealthyProxy(t *testing.T, db interface {
	CreateProxy(context.Context, models.Proxy) error
	UpdateProxyHealth(context.Context, string, models.ProxyStatus, int) error
}, id, server, geo string) {
	t.Helper()
	ctx := context.Background()
	p := models.Proxy{
		ID:        id,
		Server:    server,
		Protocol:  models.ProxyHTTP,
		Geo:       geo,
		Status:    models.ProxyStatusHealthy,
		CreatedAt: time.Now(),
	}
	if err := db.CreateProxy(ctx, p); err != nil {
		t.Fatalf("CreateProxy %s: %v", id, err)
	}
	if err := db.UpdateProxyHealth(ctx, id, models.ProxyStatusHealthy, 15); err != nil {
		t.Fatalf("UpdateProxyHealth %s: %v", id, err)
	}
}

func TestQueueDequeue20ConcurrentTasksUniqueProxies(t *testing.T) {
	q, db := setupTestQueueNoWorkers(t, nil, nil)
	pm := proxy.NewManager(db, models.ProxyPoolConfig{Strategy: models.RotationRoundRobin})
	defer pm.Stop()
	q.SetProxyManager(pm)
	q.SetProxyConcurrencyLimit(20)
	q.SetUniqueProxyPerProcess(true)

	for i := 0; i < 20; i++ {
		addTestHealthyProxy(t, db, fmt.Sprintf("qproxy-%d", i), fmt.Sprintf("10.20.0.%d:8080", i+1), "US")
	}

	q.mu.Lock()
	for i := 0; i < 20; i++ {
		task := makeTestTask(fmt.Sprintf("qtask-%d", i))
		task.Proxy.Unique = true
		item := &heapItem{task: task, ctx: context.Background(), cancel: func() {}, addedAt: time.Now().Add(time.Duration(i) * time.Millisecond)}
		heap.Push(&q.pq, item)
		q.heapSet[task.ID] = item
	}

	leases := make([]*proxy.Reservation, 0, 20)
	seenServers := make(map[string]struct{}, 20)
	for i := 0; i < 20; i++ {
		item, countsProxy, autoProxy := q.dequeueRunnableLocked()
		if item == nil || !countsProxy || !autoProxy {
			q.mu.Unlock()
			t.Fatalf("dequeue %d: got item=%v countsProxy=%v autoProxy=%v", i, item, countsProxy, autoProxy)
		}
		pre, ok := q.preReserved[item.task.ID]
		if !ok || pre.lease == nil {
			q.mu.Unlock()
			t.Fatalf("dequeue %d: expected pre-reserved lease for %s", i, item.task.ID)
		}
		delete(q.preReserved, item.task.ID)
		leases = append(leases, pre.lease)
		srv := pre.lease.Proxy().Server
		if _, dup := seenServers[srv]; dup {
			q.mu.Unlock()
			t.Fatalf("duplicate proxy server %s assigned across concurrent tasks", srv)
		}
		seenServers[srv] = struct{}{}
	}
	q.mu.Unlock()

	if len(seenServers) != 20 {
		t.Fatalf("distinct assigned proxies = %d, want 20", len(seenServers))
	}
	for _, l := range leases {
		_ = l.Release()
	}
}

func TestQueueDequeueDefersWhenUniqueProxiesBusy(t *testing.T) {
	q, db := setupTestQueueNoWorkers(t, nil, nil)
	pm := proxy.NewManager(db, models.ProxyPoolConfig{Strategy: models.RotationRoundRobin})
	defer pm.Stop()
	q.SetProxyManager(pm)
	q.SetProxyConcurrencyLimit(20)
	q.SetUniqueProxyPerProcess(true)

	for i := 0; i < 10; i++ {
		addTestHealthyProxy(t, db, fmt.Sprintf("qp10-%d", i), fmt.Sprintf("10.30.0.%d:8080", i+1), "US")
	}

	q.mu.Lock()
	for i := 0; i < 12; i++ {
		task := makeTestTask(fmt.Sprintf("qt12-%d", i))
		task.Proxy.Unique = true
		item := &heapItem{task: task, ctx: context.Background(), cancel: func() {}, addedAt: time.Now().Add(time.Duration(i) * time.Millisecond)}
		heap.Push(&q.pq, item)
		q.heapSet[task.ID] = item
	}

	leases := make([]*proxy.Reservation, 0, 10)
	for i := 0; i < 10; i++ {
		item, _, _ := q.dequeueRunnableLocked()
		if item == nil {
			q.mu.Unlock()
			t.Fatalf("expected item %d to dequeue", i)
		}
		pre := q.preReserved[item.task.ID]
		delete(q.preReserved, item.task.ID)
		leases = append(leases, pre.lease)
	}

	// 11th task must defer rather than duplicate any of the 10 active proxies.
	deferredItem, _, _ := q.dequeueRunnableLocked()
	if deferredItem != nil {
		q.mu.Unlock()
		t.Fatalf("expected 11th task to defer when all 10 unique proxies are leased, got %s", deferredItem.task.ID)
	}
	if q.pq.Len() != 2 {
		q.mu.Unlock()
		t.Fatalf("expected 2 remaining tasks in heap, got %d", q.pq.Len())
	}
	q.mu.Unlock()

	if err := leases[0].Release(); err != nil {
		t.Fatalf("release lease 0: %v", err)
	}

	q.mu.Lock()
	resumed, _, _ := q.dequeueRunnableLocked()
	if resumed == nil {
		q.mu.Unlock()
		t.Fatal("expected deferred task to become runnable once a proxy lease finished")
	}
	pre := q.preReserved[resumed.task.ID]
	delete(q.preReserved, resumed.task.ID)
	q.mu.Unlock()

	if pre.lease.ProxyID() != leases[0].ProxyID() {
		t.Fatalf("expected newly released proxy %s, got %s", leases[0].ProxyID(), pre.lease.ProxyID())
	}
	_ = pre.lease.Release()
	for _, l := range leases[1:] {
		_ = l.Release()
	}
}

func TestQueueSetMaxConcurrencyResizesWorkers(t *testing.T) {
	q, _ := setupTestQueue(t, 2, nil, nil)
	q.SetMaxConcurrency(10)
	if metrics := q.Metrics(); metrics.Running < 0 {
		t.Fatalf("invalid metrics after resize: %+v", metrics)
	}
	q.SetMaxConcurrency(4)
}
