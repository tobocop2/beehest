package pool_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/pool"
)

func TestHolding_NamesTheLoginThatGetsRoomFirstAndItsWindowThatResetsLast(t *testing.T) {
	t.Parallel()

	wait := func(login, window string, percent, limit float64) model.UsageWait {
		reset := t1
		if window == "seven_day" {
			reset = t2
		}

		return model.UsageWait{Login: login, Window: window, Use: percent, Limit: limit, ResetsAt: reset}
	}

	for name, tc := range map[string]struct {
		readings map[string]model.Reading
		want     model.UsageWait
		known    bool
	}{
		"one_window":                {map[string]model.Reading{"a": use(95, 10), "b": use(10, 99)}, wait("a", "five_hour", 95, 90), true},
		"the_second_login":          {map[string]model.Reading{"a": use(10, 99), "b": use(95, 10)}, wait("b", "five_hour", 95, 90), true},
		"two_windows_the_last":      {map[string]model.Reading{"a": use(95, 99)}, wait("a", "seven_day", 99, 95), true},
		"two_at_one_time_the_first": {map[string]model.Reading{"a": use(95, 10), "b": use(96, 10)}, wait("a", "five_hour", 95, 90), true},
		"no_reset_time":             {map[string]model.Reading{"a": useReset(95, 10, time.Time{}, t2)}, model.UsageWait{}, false},
		"unread_and_under":          {map[string]model.Reading{"a": model.Unknown("x"), "b": use(1, 1)}, model.UsageWait{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, known := pool.Holding(runners("a", "b"), tc.readings, caps)
			if known != tc.known || got != tc.want {
				t.Fatalf("Holding = %+v, %v, want %+v, %v", got, known, tc.want, tc.known)
			}
		})
	}
}

func TestSelect_TheRefusalNamesWhatTheWaitDependsOn(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		reading model.Reading
		login   string
		known   bool
	}{
		"over":   {use(95, 10), "a", true},
		"unread": {model.Unknown("x"), "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := pool.Select(context.Background(), runners("a"), caps, "claude", readerOf(map[string]model.Reading{"a": tc.reading}))

			var refusal *pool.NoneQualifiesError
			if !errors.As(err, &refusal) {
				t.Fatalf("err = %v", err)
			}

			if wait, known := refusal.UsageWait(); known != tc.known || wait.Login != tc.login {
				t.Fatalf("UsageWait = %+v, %v", wait, known)
			}
		})
	}
}
