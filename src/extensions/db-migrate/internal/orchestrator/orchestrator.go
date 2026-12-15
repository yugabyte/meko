// Package orchestrator runs the queue (see run.go); this file holds the pure ordering and admission rules.
package orchestrator

import (
	"sort"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
)

// Candidate is a migration waiting to translate.
type Candidate struct {
	ID          string
	Fleet       string
	Class       string
	Priority    int
	EstDuration float64
	Pods        int
	WaitedMin   float64
}

var classRank = map[string]int{"easy": 0, "medium": 1, "hard": 2}

// Order sorts candidates simple_first: class, then priority (desc), then
// estimated duration (asc). Hard migrations past hard_max_wait are treated as
// medium (aging).
func Order(c []Candidate, o runctx.Ordering) {
	rank := func(x Candidate) int {
		r := classRank[x.Class]
		if o.Strategy == "fifo" {
			return 0
		}
		if x.Class == "hard" && o.HardMaxWaitMinutes > 0 && x.WaitedMin > float64(o.HardMaxWaitMinutes) {
			r = 1
		}
		return r
	}
	sort.SliceStable(c, func(i, j int) bool {
		ri, rj := rank(c[i]), rank(c[j])
		if ri != rj {
			return ri < rj
		}
		if c[i].Priority != c[j].Priority {
			return c[i].Priority > c[j].Priority
		}
		return c[i].EstDuration < c[j].EstDuration
	})
}

// Admit picks which candidates start now. used is pods in use by running
// migrations (usedHard of them by hard ones), running is their count.
func Admit(cands []Candidate, cc runctx.Concurrency, o runctx.Ordering, used, usedHard, running int) []Candidate {
	Order(cands, o)
	slots := cc.Slots()
	reserve := int(float64(slots)*cc.ReserveForHard + 0.5)
	hardWaiting := false
	nonHardWaiting := false
	for _, c := range cands {
		if c.Class == "hard" {
			hardWaiting = true
		} else if min(cc.Pods(c.Class), slots) <= slots-reserve {
			// One that can never fit beside the reserve doesn't hold hard ones back.
			nonHardWaiting = true
		}
	}
	var out []Candidate
	for _, c := range cands {
		if cc.MaxParallel > 0 && running >= cc.MaxParallel {
			break
		}
		pods := cc.Pods(c.Class)
		if pods > slots {
			pods = slots // a class bigger than the whole budget still runs alone
		}
		if c.Class == "hard" {
			aged := o.HardMaxWaitMinutes > 0 && c.WaitedMin > float64(o.HardMaxWaitMinutes)
			if nonHardWaiting && !aged && o.Strategy != "fifo" {
				continue // hard_start_when: easy/medium queue empty or aged
			}
		} else if hardWaiting && used-usedHard+pods > slots-reserve {
			continue // keep reserve_for_hard free
		}
		if used+pods > slots {
			if o.Strategy == "fifo" {
				break
			}
			continue
		}
		used += pods
		if c.Class == "hard" {
			usedHard += pods
		}
		running++
		out = append(out, c)
	}
	return out
}
