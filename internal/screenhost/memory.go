package screenhost

import (
	"bufio"
	"context"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DefaultMemoryLimit is the memory over which a session is killed, all its
// processes together (see scanUID).
const DefaultMemoryLimit = 768 << 20

// DefaultMemoryEvery is the interval of the memory watch.
const DefaultMemoryEvery = 2 * time.Second

// scanUID returns the processes whose real uid is uid, and their memory in
// bytes, from <procRoot>/<pid>/status. A session's uid is its own: this is
// the whole session, whatever process groups or namespaces the browser
// makes. The memory is the resident anonymous and shared pages (RssAnon +
// RssShmem): the file-backed ones, Chromium's binary first, are mapped by
// every process of the browser and would be counted once per process
// (VmRSS, used only by a kernel without the detail).
func scanUID(procRoot string, uid int) ([]int, int64, error) {
	dir, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, 0, err
	}
	var pids []int
	var rss int64
	for _, e := range dir {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		owner, kb, ok := readStatus(filepath.Join(procRoot, e.Name(), "status"))
		if !ok || owner != uid {
			continue // gone in the meantime, or another uid
		}
		pids = append(pids, pid)
		rss += kb << 10
	}
	return pids, rss, nil
}

// readStatus reads the real uid and the memory counted by scanUID (kB, 0
// for a zombie or a kernel thread) of a status file.
func readStatus(path string) (uid int, rssKB int64, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	var vmRSS, anon, shmem int64
	var detail bool
	s := bufio.NewScanner(f)
	for s.Scan() {
		k, v, _ := strings.Cut(s.Text(), ":")
		fields := strings.Fields(v)
		if len(fields) == 0 {
			continue
		}
		switch k {
		case "Uid":
			if uid, err = strconv.Atoi(fields[0]); err != nil {
				return 0, 0, false
			}
			ok = true
		case "VmRSS":
			vmRSS, _ = strconv.ParseInt(fields[0], 10, 64)
		case "RssAnon":
			anon, _ = strconv.ParseInt(fields[0], 10, 64)
			detail = true
		case "RssShmem":
			shmem, _ = strconv.ParseInt(fields[0], 10, 64)
		}
	}
	if !detail {
		return uid, vmRSS, ok
	}
	return uid, anon + shmem, ok
}

// watchMemory calls kill once when uid's processes go over limit, until
// the end of ctx.
func watchMemory(ctx context.Context, procRoot string, uid int, limit int64, every time.Duration, kill func()) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, rss, err := scanUID(procRoot, uid); err == nil && rss > limit {
				log.Printf("screen: uid %d uses %d MiB, over %d MiB: session killed", uid, rss>>20, limit>>20)
				kill()
				return
			}
		}
	}
}
