package control

import (
	"sort"
	"sync"
)

const recentLimit = 200

// ledger holds the requests in flight and the latest finished ones, and
// counts finished and failed requests.
type ledger struct {
	mu            sync.Mutex
	running       map[uint64]Request
	recent        [recentLimit]Request
	head, count   int
	total, failed uint64
}

// record files q and names the event it makes.
func (l *ledger) record(q Request) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running == nil {
		l.running = map[uint64]Request{}
	}
	if !q.Done {
		_, seen := l.running[q.ID]
		l.running[q.ID] = q
		if seen {
			return "request.head"
		}
		return "request.start"
	}
	delete(l.running, q.ID)
	l.total++
	if q.Status >= 500 || q.Status == 0 && q.ErrorCode != "client_closed" {
		l.failed++
	}
	if l.count < recentLimit {
		l.recent[(l.head+l.count)%recentLimit] = q
		l.count++
	} else {
		l.recent[l.head] = q
		l.head = (l.head + 1) % recentLimit
	}
	return "request.end"
}

// requests lists the requests in flight and the recent ones, newest first.
func (l *ledger) requests() []Request {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Request, 0, len(l.running)+l.count)
	for _, v := range l.running {
		out = append(out, v)
	}
	for i := range l.count {
		out = append(out, l.recent[(l.head+i)%recentLimit])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func (l *ledger) counts() (total, failed uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total, l.failed
}
