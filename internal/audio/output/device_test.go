package output

import (
	"slices"
	"testing"
)

// received takes what s holds for the listener without waiting.
func received(s *eventSender) []Event {
	var got []Event
	for {
		select {
		case e := <-s.ch:
			got = append(got, e)
		default:
			return got
		}
	}
}

func TestEventsLossIsFinalAndStronger(t *testing.T) {
	for _, tt := range []struct {
		name string
		sent []Event
		want []Event
	}{
		{"changed then lost", []Event{Changed, Lost}, []Event{Lost}},
		{"lost then changed", []Event{Lost, Changed}, []Event{Lost}},
		{"changed twice", []Event{Changed, Changed}, []Event{Changed}},
	} {
		s := newEventSender()
		for _, e := range tt.sent {
			s.send(e)
		}
		if got := received(s); !slices.Equal(got, tt.want) {
			t.Errorf("%s: received %v, want %v", tt.name, got, tt.want)
		}
	}
	s := newEventSender()
	s.send(Lost)
	<-s.ch
	s.send(Changed)
	s.send(Lost)
	if got := received(s); len(got) != 0 {
		t.Errorf("received %v after a loss was received, want nothing", got)
	}
}

func TestEventsOnlyFromTheRegistrationListenedTo(t *testing.T) {
	s := newEventSender()
	s.listen(1)
	s.sendFrom(1, Changed)
	s.listen(2) // a Reopen: the change was about the queue before
	s.sendFrom(1, Changed)
	if got := received(s); len(got) != 0 {
		t.Errorf("received %v from the registration before, want nothing", got)
	}
	s.sendFrom(2, Changed)
	if got := received(s); !slices.Equal(got, []Event{Changed}) {
		t.Errorf("received %v, want the change", got)
	}
	s.sendFrom(2, Lost)
	s.listen(3)
	if got := received(s); !slices.Equal(got, []Event{Lost}) {
		t.Errorf("received %v, want the loss to outlast a new registration", got)
	}
}
