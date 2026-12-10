package screenhost

import (
	"context"
	"slices"
	"testing"
	"time"
)

// TestScanUID: a session's memory is its anonymous and shared pages; the
// file-backed ones (Chromium's binary, mapped by each of its processes) are
// not counted, nor counted again per process.
func TestScanUID(t *testing.T) {
	pids, rss, err := scanUID("testdata/proc", 20001)
	slices.Sort(pids)
	if err != nil || !slices.Equal(pids, []int{101, 102, 104}) || rss != 800000*1024 {
		t.Fatalf("%v %d %v", pids, rss, err)
	}
	pids, rss, err = scanUID("testdata/proc", 20002)
	if err != nil || !slices.Equal(pids, []int{103}) || rss != 60000*1024 {
		t.Fatalf("%v %d %v", pids, rss, err)
	}
	if pids, rss, _ := scanUID("testdata/proc", 30000); len(pids) != 0 || rss != 0 {
		t.Fatalf("%v %d", pids, rss)
	}
}

func TestWatchMemoryKillsOverLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	killed := make(chan struct{})
	go watchMemory(ctx, "testdata/proc", 20001, DefaultMemoryLimit, time.Millisecond, func() { close(killed) })
	select {
	case <-killed:
	case <-time.After(5 * time.Second):
		t.Fatal("800 MB session not killed")
	}

	spared := make(chan struct{}, 1)
	ctx2, cancel2 := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		watchMemory(ctx2, "testdata/proc", 20002, DefaultMemoryLimit, time.Millisecond, func() { spared <- struct{}{} })
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel2()
	<-done
	if len(spared) != 0 {
		t.Fatal("100 MB session killed")
	}
}
