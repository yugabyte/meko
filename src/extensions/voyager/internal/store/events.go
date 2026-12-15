package store

import (
	"context"
	"sync"
	"time"
)

// Event is one thing that happened in the factory: the UI shows them live (SSE) and the
// orchestrator wakes on them instead of waiting for its next 30 s cycle.
type Event struct {
	ID          int64     `json:"id"`
	At          time.Time `json:"at"`
	Kind        string    `json:"kind"` // stage, status, task, review, rule, policy, gap
	MigrationID string    `json:"migration_id,omitempty"`
	Message     string    `json:"message"`
}

type bus struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

var events = &bus{subs: map[chan Event]struct{}{}}

// Emit records an event and hands it to every subscriber (dropping it for one that's behind).
func (s *Store) Emit(ctx context.Context, kind, migrationID, message string) {
	ev := Event{At: time.Now().UTC(), Kind: kind, MigrationID: migrationID, Message: message}
	_ = s.DB.QueryRow(ctx, `insert into events(kind, migration_id, message) values($1, nullif($2,''), $3) returning id`,
		kind, migrationID, message).Scan(&ev.ID)
	events.mu.Lock()
	defer events.mu.Unlock()
	for ch := range events.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// Subscribe returns a channel of events and a function that ends the subscription and closes the
// channel (once; Emit sends only under the same lock, so never to a closed channel).
func (s *Store) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	events.mu.Lock()
	events.subs[ch] = struct{}{}
	events.mu.Unlock()
	return ch, func() {
		events.mu.Lock()
		defer events.mu.Unlock()
		if _, ok := events.subs[ch]; ok {
			delete(events.subs, ch)
			close(ch)
		}
	}
}

// RecentEvents lists the newest events, newest first.
// project keeps the events of that project's migrations (a migration's id starts with its fleet's
// name); "" keeps every event.
func (s *Store) RecentEvents(ctx context.Context, limit int, migrationID, project string) ([]Event, error) {
	rows, err := s.DB.Query(ctx, `select id, at, kind, coalesce(migration_id,''), message from events
		where ($1='' or migration_id=$1) and ($3='' or substr(migration_id, 1, instr(migration_id, '/')-1) in (select name from fleets where project=$3))
		order by id desc limit $2`, migrationID, limit, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.At, &e.Kind, &e.MigrationID, &e.Message); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
