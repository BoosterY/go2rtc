package streams

import (
	"context"
	"time"
)

// MaxMove caps one continuous move without a stop: a dropped stop request (an
// ONVIF Stop, a released button whose request got lost) must not leave the
// camera turning.
const MaxMove = 10 * time.Second

// move is one running continuous move. The pointer identifies the owner: its
// goroutine only removes its own entry, never a replacement's (see endMove).
type move struct {
	cancel context.CancelFunc
}

// StartMove sends ops (motor operations, see Motorer) on every tick of interval
// until StopMove, a newer StartMove, or MaxMove. The interval counts from the
// last step: the first one may wait for the camera to connect.
func (s *Stream) StartMove(ops []int, interval time.Duration) {
	s.StopMove()
	if len(ops) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), MaxMove)
	m := s.setMove(cancel)

	go func() {
		defer s.endMove(m)
		for {
			for _, op := range ops {
				if ctx.Err() != nil {
					return
				}
				if err := s.step(op); err != nil {
					log.Warn().Err(err).Msg("[streams] move")
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(interval):
			}
		}
	}()
}

// StopMove cancels whatever move is running (nothing running is fine).
func (s *Stream) StopMove() {
	s.motor.moveMu.Lock()
	if m := s.motor.move; m != nil {
		m.cancel()
		s.motor.move = nil
	}
	s.motor.moveMu.Unlock()
}

func (s *Stream) IsMoving() bool {
	s.motor.moveMu.Lock()
	defer s.motor.moveMu.Unlock()
	return s.motor.move != nil
}

func (s *Stream) setMove(cancel context.CancelFunc) *move {
	m := &move{cancel: cancel}
	s.motor.moveMu.Lock()
	if old := s.motor.move; old != nil {
		old.cancel()
	}
	s.motor.move = m
	s.motor.moveMu.Unlock()
	return m
}

// endMove is the move goroutine's own cleanup. By the time it runs, a newer
// move may own the entry, so it is removed only if it is still ours.
func (s *Stream) endMove(m *move) {
	s.motor.moveMu.Lock()
	if s.motor.move == m {
		s.motor.move = nil
	}
	s.motor.moveMu.Unlock()
	m.cancel()
}

func (s *Stream) step(op int) error {
	if s.motorStep != nil {
		return s.motorStep(op)
	}
	return s.Motor(op, MotorHold)
}
