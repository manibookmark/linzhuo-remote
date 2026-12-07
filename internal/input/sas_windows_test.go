package input

import (
	"syscall"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestServiceSASPolicy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		value     uint64
		valueType uint32
		readErr   error
		allowed   bool
	}{
		{"unconfigured", 0, 0, registry.ErrNotExist, false},
		{"unreadable", 0, 0, syscall.ERROR_ACCESS_DENIED, false},
		{"none", 0, registry.DWORD, nil, false},
		{"services", 1, registry.DWORD, nil, true},
		{"ease of access", 2, registry.DWORD, nil, false},
		{"both", 3, registry.DWORD, nil, true},
		{"unknown", 5, registry.DWORD, nil, false},
		{"incorrect type", 1, registry.QWORD, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkServiceSASPolicy(tc.value, tc.valueType, tc.readErr)
			if (err == nil) != tc.allowed {
				t.Fatalf("allowed = %v, want %v (error %v)", err == nil, tc.allowed, err)
			}
		})
	}
}
