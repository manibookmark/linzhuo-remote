package netinfo

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"golang.org/x/sys/windows"
)

func TestQueryIfEntry2Fallback(t *testing.T) {
	t.Run("uses GetIfEntry2Ex when available", func(t *testing.T) {
		row := windows.MibIfRow2{InterfaceLuid: 42}
		basicCalled := false
		err := queryIfEntry2With(&row, func(r *windows.MibIfRow2) error {
			r.InterfaceIndex = 7
			r.Type = ifTypeEthernet
			r.OperStatus = ifOperStatusUp
			r.PhysicalMediumType = 14
			r.InterfaceAndOperStatusFlags = 5
			return nil
		}, func(*windows.MibIfRow2) error {
			basicCalled = true
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if basicCalled {
			t.Fatal("GetIfEntry2 should not be called when GetIfEntry2Ex succeeds")
		}
		if row.InterfaceIndex != 7 || row.PhysicalMediumType != 14 {
			t.Fatalf("unexpected row: %+v", row)
		}
	})

	for _, tc := range []struct {
		name string
		err  error
	}{
		{"missing procedure", errIfEntry2ExMissing},
		{"ERROR_PROC_NOT_FOUND", windows.ERROR_PROC_NOT_FOUND},
		{"ERROR_CALL_NOT_IMPLEMENTED", windows.ERROR_CALL_NOT_IMPLEMENTED},
		{"ERROR_NOT_SUPPORTED", windows.ERROR_NOT_SUPPORTED},
		{"ERROR_INVALID_PARAMETER", windows.ERROR_INVALID_PARAMETER},
	} {
		t.Run("falls back to GetIfEntry2 on "+tc.name, func(t *testing.T) {
			row := windows.MibIfRow2{InterfaceLuid: 99, InterfaceIndex: 3}
			basicCalled := false
			err := queryIfEntry2With(&row, func(r *windows.MibIfRow2) error {
				// Simulate partial dirty state before error.
				r.PhysicalMediumType = 123
				return tc.err
			}, func(r *windows.MibIfRow2) error {
				basicCalled = true
				if r.InterfaceLuid != 99 || r.InterfaceIndex != 3 {
					t.Fatalf("fallback lost key fields: luid=%d index=%d", r.InterfaceLuid, r.InterfaceIndex)
				}
				if r.PhysicalMediumType != 0 {
					t.Fatalf("fallback saw dirty field PhysicalMediumType=%d", r.PhysicalMediumType)
				}
				r.Type = ifTypeEthernet
				r.OperStatus = ifOperStatusUp
				r.PhysicalMediumType = 14
				r.InterfaceAndOperStatusFlags = 5
				return nil
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !basicCalled {
				t.Fatal("expected fallback to GetIfEntry2")
			}
			if row.Type != ifTypeEthernet || row.PhysicalMediumType != 14 || row.InterfaceAndOperStatusFlags != 5 {
				t.Fatalf("unexpected row after fallback: %+v", row)
			}
		})
	}

	t.Run("propagates non-compatibility errors without fallback", func(t *testing.T) {
		row := windows.MibIfRow2{InterfaceLuid: 77}
		basicCalled := false
		err := queryIfEntry2With(&row, func(*windows.MibIfRow2) error {
			return windows.ERROR_FILE_NOT_FOUND
		}, func(*windows.MibIfRow2) error {
			basicCalled = true
			return nil
		})
		if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			t.Fatalf("err = %v, want ERROR_FILE_NOT_FOUND", err)
		}
		if basicCalled {
			t.Fatal("unexpected fallback on ERROR_FILE_NOT_FOUND")
		}
	})

	t.Run("returns error when both procedures unavailable", func(t *testing.T) {
		row := windows.MibIfRow2{InterfaceLuid: 88}
		err := queryIfEntry2With(&row, func(*windows.MibIfRow2) error {
			return errIfEntry2ExMissing
		}, func(*windows.MibIfRow2) error {
			return windows.ERROR_PROC_NOT_FOUND
		})
		if !errors.Is(err, windows.ERROR_PROC_NOT_FOUND) {
			t.Fatalf("err = %v, want ERROR_PROC_NOT_FOUND", err)
		}
	})

	t.Run("rejects nil row", func(t *testing.T) {
		if err := queryIfEntry2With(nil, callGetIfEntry2Ex, callGetIfEntry2); !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			t.Fatalf("err = %v, want ERROR_INVALID_PARAMETER", err)
		}
	})
}

func TestGetIfEntry2MatchesGetIfEntry2ExLive(t *testing.T) {
	ifaces := windowsInterfaces()
	seen := make(map[uint64]bool)
	tested := 0
	for _, nic := range ifaces {
		if nic.luid == 0 || seen[nic.luid] {
			continue
		}
		seen[nic.luid] = true

		basic := windows.MibIfRow2{InterfaceLuid: nic.luid}
		if err := callGetIfEntry2(&basic); err != nil {
			t.Fatalf("GetIfEntry2(luid=%d, name=%q) failed: %v", nic.luid, nic.Name, err)
		}
		if basic.InterfaceLuid != nic.luid || basic.InterfaceIndex == 0 {
			t.Fatalf("GetIfEntry2 returned incomplete row for %q: luid=%d index=%d", nic.Name, basic.InterfaceLuid, basic.InterfaceIndex)
		}
		tested++

		ex := windows.MibIfRow2{InterfaceLuid: nic.luid}
		if err := callGetIfEntry2Ex(&ex); err == nil {
			if basic.InterfaceLuid != ex.InterfaceLuid ||
				basic.InterfaceIndex != ex.InterfaceIndex ||
				basic.Type != ex.Type ||
				basic.OperStatus != ex.OperStatus ||
				basic.PhysicalMediumType != ex.PhysicalMediumType ||
				basic.InterfaceAndOperStatusFlags != ex.InterfaceAndOperStatusFlags {
				t.Fatalf("GetIfEntry2 != GetIfEntry2Ex for %q:\nbasic: luid=%d idx=%d type=%d oper=%d medium=%d flags=%d\nex:    luid=%d idx=%d type=%d oper=%d medium=%d flags=%d",
					nic.Name,
					basic.InterfaceLuid, basic.InterfaceIndex, basic.Type, basic.OperStatus, basic.PhysicalMediumType, basic.InterfaceAndOperStatusFlags,
					ex.InterfaceLuid, ex.InterfaceIndex, ex.Type, ex.OperStatus, ex.PhysicalMediumType, ex.InterfaceAndOperStatusFlags)
			}
		}
	}
	if tested == 0 {
		t.Skip("no active non-loopback Windows interface with LUID to probe")
	}
}

func TestWindowsInterfacesWithGetIfEntry2FallbackLive(t *testing.T) {
	want := Interfaces()
	prev := ifEntry2Query
	ifEntry2Query = func(row *windows.MibIfRow2) error {
		return queryIfEntry2With(row, func(*windows.MibIfRow2) error {
			return errIfEntry2ExMissing
		}, callGetIfEntry2)
	}
	t.Cleanup(func() { ifEntry2Query = prev })

	got := Interfaces()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Interfaces() via GetIfEntry2 fallback mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
	choice, ok := Preferred(context.Background())
	if len(want) > 0 && !choice.Addr.IsValid() {
		t.Fatalf("Preferred() returned invalid addr via GetIfEntry2 fallback (ok=%v, ifaces=%+v)", ok, got)
	}
}
