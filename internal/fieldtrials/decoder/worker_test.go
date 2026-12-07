package decoder

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLimitResultWhileEncoding(t *testing.T) {
	var out ResultBuffer
	if !out.Append(strings.Repeat("a", MaxResult-2)) || out.Append("湖") || out.Remaining() != 2 {
		t.Fatal("UTF-8 fragment crossing the remaining byte limit was accepted or partially written")
	}
	if !out.Append("ab") || out.Append("c") || len(out.Bytes()) != MaxResult {
		t.Fatal("encoded result exceeded its limit")
	}
}

func TestGuestMemoryCeiling(t *testing.T) {
	ctx := context.Background()
	rt := guestRuntime(ctx, nil)
	defer rt.Close(ctx)
	// A one-page module, with no maximum declared by the guest.
	module := []byte{0, 97, 115, 109, 1, 0, 0, 0, 5, 3, 1, 0, 1, 7, 10, 1, 6, 'm', 'e', 'm', 'o', 'r', 'y', 2, 0}
	instance, err := rt.Instantiate(ctx, module)
	if err != nil {
		t.Fatal(err)
	}
	mem := instance.ExportedMemory("memory")
	if _, ok := mem.Grow(1); !ok {
		t.Fatal("small allocation rejected")
	}
	// This growth is rejected before allocation by the host runtime.
	if _, ok := mem.Grow(memoryPages); ok {
		t.Fatal("guest could exceed its configured ceiling")
	}
}

func TestWorkerAdmissionBound(t *testing.T) {
	p := NewPool(func() (string, error) { return "", errors.New("test worker offline") })
	a, b := p.acquire(), p.acquire()
	if a == b || len(p.workers) != 2 {
		t.Fatal("expected two slots")
	}
	var wait sync.WaitGroup
	for i := 0; i < cap(p.admitted); i++ {
		wait.Add(1)
		go func() { defer wait.Done(); _, _ = p.Call("test", "function decode(){}", nil, true) }()
	}
	defer func() { a.release(); b.release(); wait.Wait() }()
	deadline := time.Now().Add(time.Second)
	for len(p.admitted) != cap(p.admitted) {
		if time.Now().After(deadline) {
			t.Fatal("queue never filled")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := p.Call("test", "function decode(){}", nil, true); err == nil || err.Error() != "解码队列已满，请稍后重试" {
		t.Fatal(err)
	}
}
