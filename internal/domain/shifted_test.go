package domain_test

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// timesIn returns every time in v, which can be set, by where it is. It fails the
// test on a kind of field that could hold a time out of its sight.
func timesIn(t *testing.T, v reflect.Value, path string) map[string]*time.Time {
	t.Helper()
	times := make(map[string]*time.Time)
	if v.Type() == reflect.TypeFor[time.Time]() {
		// The pointer reaches unexported fields as well.
		times[path], _ = reflect.NewAt(v.Type(), v.Addr().UnsafePointer()).Interface().(*time.Time)
		return times
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			maps.Copy(times, timesIn(t, v.Field(i), path+"."+v.Type().Field(i).Name))
		}
	case reflect.Array:
		for i := range v.Len() {
			maps.Copy(times, timesIn(t, v.Index(i), fmt.Sprintf("%s[%d]", path, i)))
		}
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Interface, reflect.Func, reflect.Chan:
		t.Fatalf("%s is a %s, which can hold a time that this test does not find", path, v.Type())
	default:
	}
	return times
}

func TestSession_ShiftedMovesEveryTimeItHolds(t *testing.T) {
	s := fresh()
	times := timesIn(t, reflect.ValueOf(&s).Elem(), "Session")
	for i, path := range slices.Sorted(maps.Keys(times)) {
		*times[path] = at(i)
	}

	got := s.Shifted(-time.Hour)

	for path, moved := range timesIn(t, reflect.ValueOf(&got).Elem(), "Session") {
		if want := times[path].Add(-time.Hour); !moved.Equal(want) {
			t.Errorf("%s = %s, want %s", path, sinceT0(*moved), sinceT0(want))
		}
	}
	if again := got.Shifted(time.Hour); again != s {
		t.Errorf("shifted back and forth:\n%+v\nwant\n%+v", again, s)
	}
}

func TestSession_ShiftedLeavesUnsetTimesUnset(t *testing.T) {
	if got := (domain.Session{}).Shifted(-time.Hour); got != (domain.Session{}) {
		t.Errorf("a session without a time became %+v", got)
	}
}

// What a clock an hour fast stamped, moved back by the hour, is older than
// what the corrected clock stamps next.
func TestSession_ShiftedTakesTheEventsAfterAClockStep(t *testing.T) {
	s := applyAll(fresh(), hook(3600, "PermissionRequest"))

	s = domain.Apply(s.Shifted(-3595*time.Second), poll(10, "busy"))

	if got, want := outcomeOf(s), wantIn(domain.StateWorking, 10); !got.equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
