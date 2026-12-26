package process

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// SZOMB from macOS <sys/proc.h>.
	statZombie = 5
	// Regular scan interval alongside NOTE_FORK on the child (~1.2 ms/scan on macOS).
	scanPeriod = 100 * time.Millisecond
)

type procID struct {
	pid       int32
	startSec  int64
	startUsec int32
}

func (a procID) notBefore(b procID) bool {
	if a.startSec != b.startSec {
		return a.startSec > b.startSec
	}
	return a.startUsec >= b.startUsec
}

type procEntry struct {
	id     procID
	ppid   int32
	pgid   int32
	zombie bool
}

// Overridden only in tests to exercise PID reuse and process-table read failures.
var readProcTable = sysctlProcTable

func sysctlProcTable() ([]procEntry, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	out := make([]procEntry, 0, len(kps))
	for i := range kps {
		kp := &kps[i]
		out = append(out, procEntry{
			id: procID{
				pid:       kp.Proc.P_pid,
				startSec:  kp.Proc.P_starttime.Sec,
				startUsec: kp.Proc.P_starttime.Usec,
			},
			ppid:   kp.Eproc.Ppid,
			pgid:   kp.Eproc.Pgid,
			zombie: kp.Proc.P_stat == statZombie,
		})
	}
	return out, nil
}

// descendantTracker records descendants of one child process across process
// groups, keyed by PID and start time so reused PIDs are ignored.
//
// Limitation: this cannot observe a process that both leaves its parent and
// leaves its process group between two scans.
type descendantTracker struct {
	rootPID     int32
	root        procID
	hasRoot     bool
	descendants map[procID]struct{}
	// ledGroups maps a PGID led by a recorded descendant to that leader's start
	// time, so members of that group are still recognized even if the leader exits.
	ledGroups map[int32]procID
	readErr   error
	last      time.Time
}

func newDescendantTracker(rootPID int) *descendantTracker {
	t := &descendantTracker{
		rootPID:     int32(rootPID),
		descendants: make(map[procID]struct{}),
		ledGroups:   make(map[int32]procID),
	}
	t.scan()
	return t
}

// look scans when the last scan is at least scanPeriod old. A nil tracker does
// nothing.
func (t *descendantTracker) look() {
	if t != nil && time.Since(t.last) >= scanPeriod {
		t.scan()
	}
}

func (t *descendantTracker) scan() {
	t.last = time.Now()
	procs, err := readProcTable()
	if err != nil {
		if t.readErr == nil {
			t.readErr = err
		}
		return
	}
	// Map currently present processes by PID so parent checks verify start times.
	present := make(map[int32]procEntry, len(procs))
	for _, p := range procs {
		present[p.id.pid] = p
		if !t.hasRoot && p.id.pid == t.rootPID {
			t.root = p.id
			t.hasRoot = true
		}
	}
	// A PID is free again only once its process and its group are gone, so
	// forget groups that emptied or whose ID now belongs to another process.
	groups := make(map[int32]bool, len(procs))
	for _, p := range procs {
		groups[p.pgid] = true
	}
	for pgid, leader := range t.ledGroups {
		if p, ok := present[pgid]; ok && p.id != leader || !ok && !groups[pgid] {
			delete(t.ledGroups, pgid)
		}
	}
	for {
		added := false
		for _, p := range procs {
			if p.id.pid == t.rootPID {
				continue
			}
			if _, ok := t.descendants[p.id]; ok {
				continue
			}
			isDesc := false
			if t.hasRoot && p.ppid == t.rootPID && p.id.notBefore(t.root) {
				isDesc = true
			}
			if !isDesc {
				if parent, ok := present[p.ppid]; ok && !parent.zombie {
					if _, knownParent := t.descendants[parent.id]; knownParent && p.id.notBefore(parent.id) {
						isDesc = true
					}
				}
			}
			if !isDesc {
				if leader, ok := t.ledGroups[p.pgid]; ok && p.id.pid != p.pgid && p.id.notBefore(leader) {
					isDesc = true
				}
			}
			if isDesc {
				t.descendants[p.id] = struct{}{}
				// A descendant observed on NOTE_FORK may call setpgid(0, 0) just
				// after this scan, so record its PID as a potential led group at once.
				t.ledGroups[p.id.pid] = p.id
				added = true
			}
		}
		if !added {
			break
		}
	}
}

// waitGone waits up to limit for all recorded descendants to exit. Zombies
// count as gone. Recorded processes are never signalled.
func (t *descendantTracker) waitGone(limit time.Duration) error {
	if t.readErr != nil {
		return fmt.Errorf("read process table: %w", t.readErr)
	}
	if len(t.descendants) == 0 {
		return nil
	}
	deadline := time.Now().Add(limit)
	for {
		procs, err := readProcTable()
		if err != nil {
			return fmt.Errorf("read process table: %w", err)
		}
		alive := false
		for _, p := range procs {
			if p.zombie {
				continue
			}
			if _, ok := t.descendants[p.id]; ok {
				alive = true
				break
			}
		}
		if !alive {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("tracked descendant still exists")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
