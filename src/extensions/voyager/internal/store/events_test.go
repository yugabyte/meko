package store

import "testing"

// Ending a subscription closes its channel, once.
func TestSubscribeStopCloses(t *testing.T) {
	s := &Store{}
	ch, stop := s.Subscribe()
	stop()
	stop()
	if _, open := <-ch; open {
		t.Fatal("the channel is still open")
	}
}
