package browser

import (
	"os"
	"testing"
	"time"
)

func TestLeaseConflictAndRelease(t *testing.T) {
	t.Setenv("EDGEAI_STATE_DIR", t.TempDir())
	var a, b leaseBook
	if h, err := a.acquire("tab-1", "alice", "x"); err != nil || h != nil {
		t.Fatalf("first acquire: %v %v", h, err)
	}
	if h, err := a.acquire("tab-1", "alice", "x"); err != nil || h != nil {
		t.Fatalf("same owner must refresh: %v %v", h, err)
	}
	h, err := b.acquire("tab-1", "bob", "y")
	if err != nil || h == nil || h.Owner != "alice" {
		t.Fatalf("conflict not reported: %v %v", h, err)
	}
	if _, ok := ActiveLeases()["tab-1"]; !ok {
		t.Error("lease not listed")
	}
	a.release("tab-1", "alice")
	if h, err := b.acquire("tab-1", "bob", "y"); err != nil || h != nil {
		t.Fatalf("after release: %v %v", h, err)
	}
	b.releaseAll()
	if len(ActiveLeases()) != 0 {
		t.Error("releaseAll left leases")
	}
}

func TestLeaseStale(t *testing.T) {
	t.Setenv("EDGEAI_STATE_DIR", t.TempDir())
	var a, b leaseBook
	if _, err := a.acquire("tab-2", "ghost", ""); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * leaseStale)
	if err := os.Chtimes(leaseFile("tab-2"), old, old); err != nil {
		t.Fatal(err)
	}
	li := readLease(leaseFile("tab-2"))
	li.Beat = old
	_ = writeLease(leaseFile("tab-2"), *li)
	if h, err := b.acquire("tab-2", "bob", ""); err != nil || h != nil {
		t.Fatalf("a stale lease must be taken over: %v %v", h, err)
	}
}

func TestTrySlot(t *testing.T) {
	t.Setenv("EDGEAI_STATE_DIR", t.TempDir())
	r1, ok1, _ := TrySlot(2, "o1", "")
	r2, ok2, _ := TrySlot(2, "o2", "")
	if !ok1 || !ok2 {
		t.Fatal("two slots must be free")
	}
	if _, ok, busy := TrySlot(2, "o3", ""); ok || busy != 2 {
		t.Fatalf("third must be refused: ok=%v busy=%d", ok, busy)
	}
	r1()
	r3, ok, _ := TrySlot(2, "o3", "")
	if !ok {
		t.Fatal("a released slot must be reusable")
	}
	r2()
	r3()
}
