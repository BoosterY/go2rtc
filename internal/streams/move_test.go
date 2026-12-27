package streams

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestMoveStepsUntilStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, steps := newMotorTestStream("movetest-stop", 0)

		s.StartMove([]int{2}, 400*time.Millisecond)
		time.Sleep(time.Second)
		synctest.Wait()
		if n := steps.Load(); n < 2 {
			t.Fatalf("steps after 1 s = %d, want >= 2", n)
		}
		if !s.IsMoving() {
			t.Fatal("not moving before Stop")
		}

		s.StopMove()
		synctest.Wait()
		n := steps.Load()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if steps.Load() != n {
			t.Fatalf("steps after Stop: %d -> %d", n, steps.Load())
		}
		if s.IsMoving() {
			t.Fatal("still moving after Stop")
		}
		time.Sleep(MotorHold)
	})
}

func TestMoveEndsByItself(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, steps := newMotorTestStream("movetest-cap", 0)

		s.StartMove([]int{1}, 400*time.Millisecond)
		time.Sleep(MaxMove + time.Second)
		synctest.Wait()
		n := steps.Load()
		if s.IsMoving() {
			t.Fatal("still moving after MaxMove")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if steps.Load() != n {
			t.Fatalf("steps after MaxMove: %d -> %d", n, steps.Load())
		}
		time.Sleep(MotorHold)
	})
}

func TestMoveReplacesRunningMove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := newMotorTestStream("movetest-replace", 0)
		var ops []int
		s.motorStep = func(op int) error { ops = append(ops, op); return nil }

		s.StartMove([]int{1}, 400*time.Millisecond)
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		s.StartMove([]int{2}, 400*time.Millisecond)
		time.Sleep(time.Second)
		synctest.Wait()
		s.StopMove()
		synctest.Wait()

		// left until the replacement, then only right: the first goroutine is gone
		seen2 := false
		for _, op := range ops {
			if op == 2 {
				seen2 = true
			} else if seen2 {
				t.Fatalf("left step after the replacing move: %v", ops)
			}
		}
		if !seen2 || ops[0] != 1 {
			t.Fatalf("ops = %v, want left steps then right steps", ops)
		}
	})
}

func TestMoveStaleEndKeepsReplacement(t *testing.T) {
	s := NewStream("movetest-stale:camera")
	old := s.setMove(func() {})
	current := s.setMove(func() {}) // a second move replaces the first one

	s.endMove(old) // the first goroutine finishes late
	if !s.IsMoving() {
		t.Fatal("stale endMove removed the replacement move")
	}
	s.endMove(current)
	if s.IsMoving() {
		t.Fatal("endMove did not remove its own move")
	}
}

func TestMoveNothing(t *testing.T) {
	s := NewStream("movetest-none:camera")
	s.StartMove(nil, 400*time.Millisecond)
	if s.IsMoving() {
		t.Fatal("moving without operations")
	}
	s.StopMove() // nothing running: no panic
}
